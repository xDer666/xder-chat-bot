package model

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math"
	"net/http"
	"strings"
	"time"
	"unicode/utf16"

	"xder-chat-bot/server/internal/config"
	"xder-chat-bot/server/internal/domain"
)

const (
	// excerptMaxBytes bounds how much of a failed response body is read.
	excerptMaxBytes = 2048
	// excerptMaxChars bounds the decoded excerpt after trimming.
	excerptMaxChars = 2000
	// excerptTimeout bounds how long reading a failed response body may take.
	excerptTimeout = time.Second
)

// ModelResponseError reports a non-2xx or non-SSE upstream response. Status is
// the final HTTP status, MediaType is the lower-cased media type without
// parameters ("" when absent) and BodyExcerpt is the trimmed, decoded and
// truncated error body ("" when no excerpt was read, e.g. an SSE response
// with an error status). It implements domain.DiagnosticError so redacted
// diagnostics keep the upstream status and body summary.
type ModelResponseError struct {
	Status      int
	MediaType   string
	BodyExcerpt string
}

// Error mirrors the TypeScript ModelResponseError message exactly.
func (e *ModelResponseError) Error() string {
	return "Model did not return an SSE response"
}

// DiagnosticName is the JS-visible error name stored in turn snapshots.
func (e *ModelResponseError) DiagnosticName() string { return "ModelResponseError" }

// DiagnosticFields mirrors the own enumerable properties of the TS error.
// Absent values are nil so JSON serializes them as null, as JSON.stringify
// does for the nullable TS fields.
func (e *ModelResponseError) DiagnosticFields() map[string]any {
	fields := map[string]any{
		"status":      e.Status,
		"mediaType":   nil,
		"bodyExcerpt": nil,
	}
	if e.MediaType != "" {
		fields["mediaType"] = e.MediaType
	}
	if e.BodyExcerpt != "" {
		fields["bodyExcerpt"] = e.BodyExcerpt
	}
	return fields
}

var _ domain.DiagnosticError = (*ModelResponseError)(nil)

// UpstreamEventError reports an SSE event whose event type was "error".
// UpstreamEvent holds the event data truncated to the first 2000 characters.
type UpstreamEventError struct {
	UpstreamEvent string
}

// Error mirrors the TypeScript message exactly.
func (e *UpstreamEventError) Error() string {
	return "Model returned an error event"
}

// DiagnosticName matches the name of the plain Error created in src/model.ts.
func (e *UpstreamEventError) DiagnosticName() string { return "Error" }

// DiagnosticFields exposes the upstreamEvent property of the TS error.
func (e *UpstreamEventError) DiagnosticFields() map[string]any {
	return map[string]any{"upstreamEvent": e.UpstreamEvent}
}

var _ domain.DiagnosticError = (*UpstreamEventError)(nil)

// errRedirectBlocked is returned from CheckRedirect so the client never follows
// a model endpoint redirect (fetch used redirect: "error").
var errRedirectBlocked = errors.New("model request redirect is not allowed")

// openAIClient is shared by all model streams; http.Client is safe for
// concurrent use. There is deliberately no client timeout because completions
// stream for as long as the caller's context allows; cancellation and
// deadlines are owned by ctx.
var openAIClient = &http.Client{
	CheckRedirect: func(*http.Request, []*http.Request) error {
		return errRedirectBlocked
	},
}

// chatCompletionRequest is the JSON body of one Chat Completions request.
type chatCompletionRequest struct {
	Model           string                  `json:"model"`
	Messages        []chatCompletionMessage `json:"messages"`
	Stream          bool                    `json:"stream"`
	StreamOptions   *streamOptions          `json:"stream_options,omitempty"`
	ReasoningEffort string                  `json:"reasoning_effort,omitempty"`
	Tools           []chatCompletionTool    `json:"tools,omitempty"`
	ToolChoice      string                  `json:"tool_choice,omitempty"`
}

// Only this wire representation may serialize images. ModelMessage stays
// text-only in diagnostic snapshots and anywhere else it is marshaled.
type chatCompletionMessage struct {
	Role       string                 `json:"role"`
	Content    any                    `json:"content"` // string or []contentPart
	ToolCalls  []domain.ModelToolCall `json:"tool_calls,omitempty"`
	ToolCallID string                 `json:"tool_call_id,omitempty"`
}

type contentPart struct {
	Type     string    `json:"type"`
	Text     string    `json:"text,omitempty"`
	ImageURL *imageURL `json:"image_url,omitempty"`
}

type imageURL struct {
	URL string `json:"url"`
}

func requestMessages(messages []domain.ModelMessage) ([]chatCompletionMessage, error) {
	out := make([]chatCompletionMessage, len(messages))
	for i, message := range messages {
		out[i] = chatCompletionMessage{Role: message.Role, Content: message.Content, ToolCalls: message.ToolCalls, ToolCallID: message.ToolCallID}
		if message.Role != "user" || len(message.Images) == 0 {
			continue
		}
		text := message.Content
		if trimJSSpace(text) == "" {
			text = "[图片]"
		}
		parts := make([]contentPart, 0, 1+len(message.Images))
		parts = append(parts, contentPart{Type: "text", Text: text})
		for _, image := range message.Images {
			// Upload validation checks the actual bytes. Never turn a corrupt
			// or non-uploaded history value into a provider-side URL fetch.
			if !strings.HasPrefix(image, "data:image/png;base64,") && !strings.HasPrefix(image, "data:image/jpeg;base64,") {
				return nil, errors.New("invalid chat image data URL")
			}
			parts = append(parts, contentPart{Type: "image_url", ImageURL: &imageURL{URL: image}})
		}
		out[i].Content = parts
	}
	return out, nil
}

// streamOptions is the stream_options object of one request. include_usage 让上游
// 在流末尾补一帧只带 usage 的收尾帧：没有它，输入 token 数、缓存命中数和成本都
// 只能靠本地估算，而估算偏保守（实测比上游报的多约三分之一），也看不出 prompt
// 前缀缓存到底有没有生效。
type streamOptions struct {
	IncludeUsage bool `json:"include_usage"`
}

type chatCompletionTool struct {
	Type     string                     `json:"type"`
	Function chatCompletionToolFunction `json:"function"`
}

type chatCompletionToolFunction struct {
	Name        string          `json:"name"`
	Description string          `json:"description"`
	Parameters  json.RawMessage `json:"parameters"`
}

func requestTools(tools []domain.ModelToolSpec) ([]chatCompletionTool, string) {
	if len(tools) == 0 {
		return nil, ""
	}
	out := make([]chatCompletionTool, 0, len(tools))
	for _, tool := range tools {
		parameters := tool.Parameters
		if len(parameters) == 0 {
			parameters = json.RawMessage(`{"type":"object","properties":{}}`)
		}
		out = append(out, chatCompletionTool{Type: "function", Function: chatCompletionToolFunction{Name: tool.Name, Description: tool.Description, Parameters: parameters}})
	}
	return out, "auto"
}

// requestOptions 是一份请求里「可能按上游兼容性丢掉」的字段。有些 OpenAI 兼容
// provider 不认 stream_options，直接回 4xx；丢掉它再发一次，比让整轮聊天失败划算。
type requestOptions struct {
	ReasoningEffort string
	IncludeUsage    bool
}

// 降级时记录下来的字段名，与请求体里的 JSON 键一致：日志里的名字能直接对回请求。
const (
	optionStreamOptions   = "stream_options"
	optionReasoningEffort = "reasoning_effort"
)

// maxStreamAttempts 限制一次补全最多发几次请求：两个可选字段各降级一次，加上原始
// 请求正好三次。字段只会从有到无，所以这个上限只是兜底，正常用不满。
const maxStreamAttempts = 3

// requestOpenAIWithTools sends one streaming Chat Completions request. messages is
// normalized to an empty JSON array when nil, matching JSON.stringify of an
// empty JS array. options 决定这次请求带哪些可选字段。
func requestOpenAIWithTools(ctx context.Context, cfg config.ModelConfig, messages []domain.ModelMessage, options requestOptions, tools []domain.ModelToolSpec) (*http.Response, error) {
	formattedMessages, err := requestMessages(messages)
	if err != nil {
		return nil, err
	}
	formattedTools, choice := requestTools(tools)
	body := chatCompletionRequest{
		Model:           cfg.Model,
		Messages:        formattedMessages,
		Stream:          true,
		ReasoningEffort: options.ReasoningEffort,
		Tools:           formattedTools,
		ToolChoice:      choice,
	}
	if options.IncludeUsage {
		body.StreamOptions = &streamOptions{IncludeUsage: true}
	}
	payload, err := json.Marshal(body)
	if err != nil {
		return nil, fmt.Errorf("encode model request: %w", err)
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, cfg.Endpoint, bytes.NewReader(payload))
	if err != nil {
		return nil, fmt.Errorf("build model request: %w", err)
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Accept", "text/event-stream")
	if cfg.APIKey != "" {
		req.Header.Set("Authorization", "Bearer "+cfg.APIKey)
	}
	return openAIClient.Do(req)
}

// observedRequestWithTools performs one HTTP attempt, timing it and notifying the
// observer with either the response metadata or the transport error. The
// returned cancel function must be called once the response is no longer
// needed; it cancels the per-attempt request context (which also unblocks a
// body read during excerpt collection).
func observedRequestWithTools(ctx context.Context, cfg config.ModelConfig, messages []domain.ModelMessage, options requestOptions, tools []domain.ModelToolSpec, attempt int, observer domain.ModelObserver) (*http.Response, context.CancelFunc, error) {
	started := time.Now()
	requestCtx, cancel := context.WithCancel(ctx)
	response, err := requestOpenAIWithTools(requestCtx, cfg, messages, options, tools)
	if err != nil {
		cancel()
		notifyObserved(observer, domain.ModelAttemptObservation{
			Kind:            "upstream_attempt",
			Attempt:         attempt,
			ReasoningEffort: optionalString(options.ReasoningEffort),
			DurationMs:      elapsedMs(started),
			Error:           err,
		})
		return nil, nil, err
	}
	status := response.StatusCode
	ok := isSuccess(status)
	mediaType := mediaTypeOf(response)
	hasBody := responseHasBody(response)
	notifyObserved(observer, domain.ModelAttemptObservation{
		Kind:            "upstream_attempt",
		Attempt:         attempt,
		ReasoningEffort: optionalString(options.ReasoningEffort),
		DurationMs:      elapsedMs(started),
		Status:          &status,
		OK:              &ok,
		MediaType:       mediaType,
		HasBody:         &hasBody,
	})
	return response, cancel, nil
}

// notifyObserved delivers one attempt observation. Observer panics are
// swallowed: diagnostics must never affect the model stream.
func notifyObserved(observer domain.ModelObserver, observation domain.ModelAttemptObservation) {
	if observer == nil {
		return
	}
	defer func() { _ = recover() }()
	observer(observation)
}

func optionalString(value string) *string {
	if value == "" {
		return nil
	}
	clone := value
	return &clone
}

// mediaTypeOf returns the essence of the Content-Type header (before the first
// ";", trimmed and lower-cased), or nil when the header is absent.
func mediaTypeOf(response *http.Response) *string {
	if response == nil {
		return nil
	}
	values, ok := response.Header[http.CanonicalHeaderKey("Content-Type")]
	if !ok || len(values) == 0 {
		return nil
	}
	raw := strings.Join(values, ", ")
	if index := strings.IndexByte(raw, ';'); index >= 0 {
		raw = raw[:index]
	}
	mediaType := strings.ToLower(trimJSSpace(raw))
	return &mediaType
}

func mediaTypeValue(mediaType *string) string {
	if mediaType == nil {
		return ""
	}
	return *mediaType
}

func isSuccess(status int) bool {
	return status >= 200 && status <= 299
}

// isClientRejection reports the 4xx statuses a provider uses to reject a request
// field it does not understand: 400 bad request and 422 unprocessable entity.
func isClientRejection(status int) bool {
	return status == http.StatusBadRequest || status == http.StatusUnprocessableEntity
}

// responseHasBody mirrors Boolean(response.body) in src/model.ts. Go exposes
// http.NoBody (non-nil) for null-body responses such as 204/205/304 and HEAD.
func responseHasBody(response *http.Response) bool {
	return response != nil && response.Body != nil && response.Body != http.NoBody
}

// readResponseExcerpt mirrors readResponseExcerpt in src/model.ts: read at
// most 2048 bytes within one second, decode lenient UTF-8, trim and keep the
// first 2000 characters. abort cancels the per-attempt request context so a
// stalled body read finishes within the deadline.
func readResponseExcerpt(response *http.Response, abort context.CancelFunc) string {
	if response == nil || response.Body == nil {
		return ""
	}
	timer := time.AfterFunc(excerptTimeout, func() {
		if abort != nil {
			abort()
		}
	})
	data, _ := io.ReadAll(io.LimitReader(response.Body, excerptMaxBytes))
	timer.Stop()
	if abort != nil {
		abort()
	}
	_ = response.Body.Close()
	if len(data) == 0 {
		return ""
	}
	text := trimJSSpace(strings.ToValidUTF8(string(data), "\uFFFD"))
	return truncateUTF16(text, excerptMaxChars)
}

// completionStream is one validated SSE response. Read it to consume the deltas;
// Close closes the body and releases the per-attempt request context - the
// stream itself can run for as long as the caller's ctx allows, so the cancel
// must not fire early and must not be forgotten either.
type completionStream struct {
	body   io.ReadCloser
	cancel context.CancelFunc
}

func (c *completionStream) Read(p []byte) (int, error) { return c.body.Read(p) }

func (c *completionStream) Close() error {
	err := c.body.Close()
	if c.cancel != nil {
		c.cancel()
	}
	return err
}

// streamOpenAI performs the OpenAI SSE exchange. reasoning is "low" for chat
// and "" for probes. A rejected optional field costs one retry without it (see
// openCompletionStream), never a failed turn. Transport, cancellation and emit
// errors are returned unchanged; non-2xx or non-SSE responses become
// *ModelResponseError. sink 收集流末尾的真实用量，nil 表示这次调用不关心用量。
func streamOpenAI(ctx context.Context, cfg config.ModelConfig, messages []domain.ModelMessage, emit func(string) error, reasoning string, sink *usageSink, observer domain.ModelObserver) error {
	// 变量名避开包里的 stream 类型，免得在这里把类型名遮住。
	events, err := openCompletionStream(ctx, cfg, messages, nil, reasoning, sink, observer)
	if err != nil {
		return err
	}
	defer events.Close()
	return safeModelError(messages, readSSEStreamWithUsage(ctx, events, emit, sink))
}

// Providers may echo (even partially or escaped) a rejected input in HTTP
// bodies or SSE error events. Keep the error type and status, not the body.
func safeModelError(messages []domain.ModelMessage, err error) error {
	if err == nil {
		return nil
	}
	for _, message := range messages {
		if len(message.Images) == 0 {
			continue
		}
		switch e := err.(type) {
		case *ModelResponseError:
			return &ModelResponseError{Status: e.Status, MediaType: e.MediaType}
		case *UpstreamEventError:
			return &UpstreamEventError{}
		}
		break
	}
	return err
}

// openCompletionStream 完成「发请求 → 按上游兼容性逐项降级 → 确认这确实是 SSE」
// 这一整段前置过程，成功时返回可直接读取的事件流。纯文本和带工具两条路径共用
// 它：同一套降级逻辑写两遍迟早会各自漂移。
func openCompletionStream(ctx context.Context, cfg config.ModelConfig, messages []domain.ModelMessage, tools []domain.ModelToolSpec, reasoning string, sink *usageSink, observer domain.ModelObserver) (*completionStream, error) {
	// 已经知道这个 endpoint 不认 stream_options 就别再试：每轮先吃一个 400 再重试
	// 等于让用户每轮白付一次往返延迟。
	if endpointRejectsStreamOptions(cfg) {
		sink.markDropped()
	}
	options := requestOptions{ReasoningEffort: reasoning, IncludeUsage: sink.wantsUsage()}
	attempt := 0
	for {
		attempt++
		response, cancel, err := observedRequestWithTools(ctx, cfg, messages, options, tools, attempt, observer)
		if err != nil {
			return nil, err
		}
		status := response.StatusCode
		mediaType := mediaTypeOf(response)
		if isSuccess(status) && responseHasBody(response) && mediaTypeValue(mediaType) == "text/event-stream" {
			return &completionStream{body: response.Body, cancel: cancel}, nil
		}
		// 这次响应不能读。SSE 状态码错误保持「不读 body」的既有行为，其余读一小段
		// 摘要：报错要用它，判断是哪个字段被拒也要用它。
		var excerpt string
		if mediaTypeValue(mediaType) == "text/event-stream" {
			if responseHasBody(response) {
				_ = response.Body.Close()
			}
			if cancel != nil {
				cancel()
			}
		} else {
			excerpt = readResponseExcerpt(response, cancel)
		}
		if isClientRejection(status) && attempt < maxStreamAttempts {
			if next, dropped, ok := dropRejectedOption(options, excerpt); ok {
				if dropped == optionStreamOptions {
					// 记住这次降级：本轮剩下的工具轮次不再带它，同一个 endpoint 的下一次
					// 生成也不再多撞一次 400。
					sink.markDropped()
					rememberRejectsStreamOptions(cfg)
				}
				options = next
				continue
			}
		}
		return nil, safeModelError(messages, &ModelResponseError{Status: status, MediaType: mediaTypeValue(mediaType), BodyExcerpt: excerpt})
	}
}

// dropRejectedOption 决定这次 4xx 该丢掉哪个可选字段再试一次。stream_options 必须
// 有错误文本点名才丢：否则可能只是别的原因，白花一次请求。reasoning_effort 沿用
// 既有规则（400/422 一律重试一次），因为很多 provider 正是用它报「不支持该参数」。
func dropRejectedOption(options requestOptions, excerpt string) (requestOptions, string, bool) {
	if options.IncludeUsage && mentionsOption(excerpt, optionStreamOptions, "include_usage") {
		options.IncludeUsage = false
		return options, optionStreamOptions, true
	}
	if options.ReasoningEffort != "" {
		options.ReasoningEffort = ""
		return options, optionReasoningEffort, true
	}
	return options, "", false
}

// mentionsOption 判断上游的错误文本有没有点名某个请求字段（大小写不敏感）。
func mentionsOption(excerpt string, names ...string) bool {
	lowered := strings.ToLower(excerpt)
	for _, name := range names {
		if strings.Contains(lowered, name) {
			return true
		}
	}
	return false
}

// elapsedMs returns the milliseconds elapsed since started, rounded to 0.1ms
// like the diagnostics helper in src/diagnostics.ts.
func elapsedMs(started time.Time) float64 {
	return math.Round(float64(time.Since(started))/float64(time.Millisecond)*10) / 10
}

// truncateUTF16 cuts s to at most limit UTF-16 code units without leaving a
// dangling high surrogate, matching JavaScript slice(0, limit) closely.
func truncateUTF16(s string, limit int) string {
	if limit <= 0 {
		return ""
	}
	units := utf16.Encode([]rune(s))
	if len(units) <= limit {
		return s
	}
	cut := limit
	if cut > 0 && units[cut-1] >= 0xD800 && units[cut-1] <= 0xDBFF {
		cut--
	}
	return string(utf16.Decode(units[:cut]))
}
