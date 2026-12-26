package model

import (
	"encoding/json"
	"sync"

	"xder-chat-bot/server/internal/config"
	"xder-chat-bot/server/internal/domain"
)

var _ domain.UsageReporter = (*stream)(nil)

// parsedUsage 是一帧 SSE 里取到的用量。
type parsedUsage struct {
	Usage domain.ModelUsage
	// OnlyUsage 表示这一帧只带 usage、没有 choices 数组：OpenAI 把 usage 放在流末尾
	// 单独一帧，这种帧不能按 delta schema 校验，否则会被判成非法事件。
	OnlyUsage bool
}

// promptTokensDetails mirrors prompt_tokens_details of the OpenAI usage object.
type promptTokensDetails struct {
	CachedTokens *int `json:"cached_tokens"`
}

// usageObject mirrors the usage object of a streamed Chat Completions frame. 字段
// 全用指针：「上游给了 0」和「上游没给」必须分得开——缓存命中数真是 0 恰好是
// 最想看到的信号（说明前缀缓存没生效）。字段名各家也不统一：OpenAI 用
// prompt_tokens_details.cached_tokens，DeepSeek 一类的兼容实现直接给
// prompt_cache_hit_tokens，个别网关沿用 Anthropic 的 cache_read_input_tokens。
// 三个都读，谁给了值用谁，免得换一个兼容 provider 就看不到命中率。
type usageObject struct {
	PromptTokens         *int                 `json:"prompt_tokens"`
	CompletionTokens     *int                 `json:"completion_tokens"`
	TotalTokens          *int                 `json:"total_tokens"`
	PromptCacheHitTokens *int                 `json:"prompt_cache_hit_tokens"`
	CacheReadInputTokens *int                 `json:"cache_read_input_tokens"`
	PromptTokensDetails  *promptTokensDetails `json:"prompt_tokens_details"`
}

// usageFrame 是可能带用量的一帧。choices 只用来判断这帧是不是「只带 usage」的
// 收尾帧，所以按原始 JSON 留着，不再解析。
type usageFrame struct {
	Choices json.RawMessage `json:"choices"`
	Usage   *usageObject    `json:"usage"`
}

// parseUsageFrame 取出一帧里的 usage。ok == false 表示这帧没有可用用量：普通
// delta 帧、usage 为 null 的帧，或者只带了几个空对象的帧。
func parseUsageFrame(data string) (parsedUsage, bool) {
	var frame usageFrame
	if err := json.Unmarshal([]byte(data), &frame); err != nil || frame.Usage == nil {
		return parsedUsage{}, false
	}
	usage, ok := frame.Usage.modelUsage()
	if !ok {
		return parsedUsage{}, false
	}
	// choices 缺席（长度 0）而不是空数组，说明这是专门的 usage 帧。
	return parsedUsage{Usage: usage, OnlyUsage: len(frame.Choices) == 0}, true
}

// modelUsage 把上游的 usage 对象收敛成 domain.ModelUsage。三个整数一个都没给时
// 认为这帧没有用量：有些 provider 会先发一帧空的 usage 再发真正的。
func (u *usageObject) modelUsage() (domain.ModelUsage, bool) {
	if u == nil || (u.PromptTokens == nil && u.CompletionTokens == nil && u.TotalTokens == nil) {
		return domain.ModelUsage{}, false
	}
	usage := domain.ModelUsage{
		PromptTokens:     intOrZero(u.PromptTokens),
		CompletionTokens: intOrZero(u.CompletionTokens),
		TotalTokens:      intOrZero(u.TotalTokens),
		CachedTokens:     u.cachedTokens(),
	}
	if usage.TotalTokens == 0 {
		// 有的 provider 只给分项；总数为 0 时用分项补上，日志里不至于空一块。
		usage.TotalTokens = usage.PromptTokens + usage.CompletionTokens
	}
	return usage, true
}

// cachedTokens 按 OpenAI → DeepSeek → Anthropic 的字段名顺序取第一个给了值的。
func (u *usageObject) cachedTokens() int {
	if u.PromptTokensDetails != nil && u.PromptTokensDetails.CachedTokens != nil {
		return *u.PromptTokensDetails.CachedTokens
	}
	if u.PromptCacheHitTokens != nil {
		return *u.PromptCacheHitTokens
	}
	if u.CacheReadInputTokens != nil {
		return *u.CacheReadInputTokens
	}
	return 0
}

func intOrZero(value *int) int {
	if value == nil {
		return 0
	}
	return *value
}

// usageSink 汇总一次生成的真实用量，并记住这一轮还能不能向上游要 usage：
//   - 缓存命中率和成本都要真数字，本地估算替代不了；
//   - 工具循环一次生成会连发几轮，每轮各有一帧 usage，所以按轮累加；
//   - 上游拒绝 stream_options 时不能每轮都再撞一次 400，标志位要跨轮保留。
//
// 零值可用（默认就是要 usage）。nil 表示这次调用不需要用量（例如 Probe），所有
// 方法都容忍 nil：探测请求不会多问一个字段，也就不会因此对老 provider 失败。
type usageSink struct {
	mu                sync.Mutex
	usage             domain.ModelUsage
	rounds            int
	firstPromptTokens int
	dropped           bool
}

// wantsUsage 报告本轮请求要不要带 stream_options.include_usage。
func (s *usageSink) wantsUsage() bool {
	if s == nil {
		return false
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	return !s.dropped
}

// markDropped 记住「不再向上游要 usage」：同一份流里的后续轮次因此不会重复撞
// 400，快照里也能说明这一轮的数字为什么只剩估算值。
func (s *usageSink) markDropped() {
	if s == nil {
		return
	}
	s.mu.Lock()
	s.dropped = true
	s.mu.Unlock()
}

// add 累加一轮的用量。
func (s *usageSink) add(usage domain.ModelUsage) {
	if s == nil {
		return
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.rounds == 0 {
		// 第一轮的输入就是「本轮请求」的输入：估算偏差只能和它比，后面几轮都多了
		// 工具调用和工具返回。
		s.firstPromptTokens = usage.PromptTokens
	}
	s.rounds++
	s.usage.PromptTokens += usage.PromptTokens
	s.usage.CompletionTokens += usage.CompletionTokens
	s.usage.TotalTokens += usage.TotalTokens
	s.usage.CachedTokens += usage.CachedTokens
}

func (s *usageSink) report() domain.ModelUsageReport {
	if s == nil {
		return domain.ModelUsageReport{}
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	return domain.ModelUsageReport{
		Usage:                s.usage,
		Rounds:               s.rounds,
		FirstPromptTokens:    s.firstPromptTokens,
		StreamOptionsDropped: s.dropped,
	}
}

// UsageReport implements domain.UsageReporter. 一次生成调用一次：它返回这份流副本
// 上累积的用量。Observe 出来的副本各自带一个空 sink，并发会话不会串号。
func (s *stream) UsageReport() domain.ModelUsageReport {
	if s == nil {
		return domain.ModelUsageReport{}
	}
	return s.usage.report()
}

// legacyUsageEndpoints 记住哪些 endpoint 拒绝过 stream_options。兼容 provider 若
// 每轮都先吃一个 400 再重试，用户每一轮都要白付一次往返延迟，所以第一次发现就
// 记下来，进程内不再试。键带上 model：同一个网关不同模型的支持情况可能不一样。
var legacyUsageEndpoints sync.Map

func usageEndpointKey(cfg config.ModelConfig) string {
	return cfg.Endpoint + "\x00" + cfg.Model
}

func endpointRejectsStreamOptions(cfg config.ModelConfig) bool {
	_, found := legacyUsageEndpoints.Load(usageEndpointKey(cfg))
	return found
}

func rememberRejectsStreamOptions(cfg config.ModelConfig) {
	legacyUsageEndpoints.Store(usageEndpointKey(cfg), struct{}{})
}
