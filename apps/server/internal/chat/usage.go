package chat

import (
	"math"

	"xder-chat-bot/server/internal/diagnostics"
	"xder-chat-bot/server/internal/domain"
)

// usageSnapshotFields 把上游报回来的真实用量整理成 turn_snapshot 的
// upstream.usage。为什么把估算值也塞进来：本地估算只按 messages 计数（不含工具
// schema），而且刻意保守，实测比 provider 报的多约三分之一；两个数字并排放着，
// 才能一眼看出偏差有多大。cachedRatio 尤其重要——它是 prompt 前缀缓存有没有生效
// 唯一的线上证据，掉到 0 就说明每轮都变的内容又被塞到提示词前面去了。
//
// rounds 大于 1（工具循环）时 promptTokens 是各轮之和，所以估算只和第一轮的
// firstPromptTokens 对比，免得拿一次估算去比几次请求的和。
func usageSnapshotFields(report domain.ModelUsageReport, estimatedFirstPromptTokens int) diagnostics.Fields {
	fields := diagnostics.Fields{
		"reported":             report.Rounds > 0,
		"rounds":               report.Rounds,
		"promptTokens":         report.Usage.PromptTokens,
		"completionTokens":     report.Usage.CompletionTokens,
		"totalTokens":          report.Usage.TotalTokens,
		"cachedTokens":         report.Usage.CachedTokens,
		"cachedRatio":          ratioOf(report.Usage.CachedTokens, report.Usage.PromptTokens),
		"firstPromptTokens":    report.FirstPromptTokens,
		"streamOptionsDropped": report.StreamOptionsDropped,
	}
	if report.Rounds > 0 && report.FirstPromptTokens > 0 && estimatedFirstPromptTokens > 0 {
		fields["estimatedPromptTokens"] = estimatedFirstPromptTokens
		// 估算/真实：大于 1 就是高估，等于 1 说明估算刚好。
		fields["estimateOverReal"] = ratioOf(estimatedFirstPromptTokens, report.FirstPromptTokens)
	}
	return fields
}

// usageLogFields 是 model.usage 运行时日志的口径：同一组数字加上本轮身份，方便按
// 会话 grep 出命中率的历史。
func usageLogFields(generationID, sessionID string, report domain.ModelUsageReport, estimatedFirstPromptTokens int) diagnostics.Fields {
	fields := usageSnapshotFields(report, estimatedFirstPromptTokens)
	fields["generationId"] = generationID
	fields["sessionId"] = sessionID
	return fields
}

// logModelUsage 写一条 model.usage：拿到真实用量是 info；这一轮如果因为 provider
// 拒绝 stream_options 只剩估算值，就记 warning——那是兼容性问题，不该被悄悄咽下去。
// 既没有真实用量也没有降级时（mock 模型）同样落一条，这样「这个 provider 到底报不
// 报 usage」在日志里始终有答案。
func (g *Generations) logModelUsage(generationID, sessionID string, report domain.ModelUsageReport, estimatedFirstPromptTokens int) {
	fields := usageLogFields(generationID, sessionID, report, estimatedFirstPromptTokens)
	if report.StreamOptionsDropped {
		g.logWarn("model.usage", fields)
		return
	}
	g.logInfo("model.usage", fields)
}

// ratioOf 返回分子/分母，保留四位小数：缓存命中率和估算倍率都是 0.x 量级，四位够
// 看到 99.8%。分母非正时返回 0，调用方靠 reported/firstPromptTokens 判断这个 0 是
// 不是真的。
func ratioOf(numerator, denominator int) float64 {
	if denominator <= 0 {
		return 0
	}
	return math.Round(float64(numerator)/float64(denominator)*10000) / 10000
}
