package chat

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"sync"
	"time"
	"unicode"
	"unicode/utf8"

	"xder-chat-bot/server/internal/diagnostics"
	"xder-chat-bot/server/internal/domain"
	"xder-chat-bot/server/internal/plugin"
)

const (
	maxToolRounds        = 6
	maxToolCallsPerRound = 8
	maxToolResultRunes   = 32000
	toolCallTimeout      = 30 * time.Second
)

// 诊断里工具参数与工具返回只存摘要：参数要脱敏并截断，返回只留长度和开头，
// 否则一份 turn_snapshot 会被工具正文撑爆（工具返回可以有 32000 个字符）。
const (
	toolArgumentsSnapshotRunes = 200
	toolResultSummaryRunes     = 120
)

// sensitiveArgumentKeys 会在诊断快照里被整体替换成 ***（比较前去掉 _ - 空格并转
// 小写）。工具参数由模型生成，可能顺手带上凭据类内容，日志不该原样留存。
var sensitiveArgumentKeys = map[string]struct{}{
	"password":      {},
	"passwd":        {},
	"secret":        {},
	"token":         {},
	"apikey":        {},
	"authorization": {},
	"cookie":        {},
	"credential":    {},
	"accesskey":     {},
	"privatekey":    {},
}

// toolCallRecord is one executed model tool call as turn_snapshot reports it.
// Arguments are sanitized and truncated and the result is reduced to a length
// plus a short summary: a diagnostic record must never carry the whole payload.
type toolCallRecord struct {
	Round          int
	Name           string
	Arguments      string
	ArgumentsChars int
	DurationMs     float64
	OK             bool
	Error          string
	ResultChars    int
	ResultSummary  string
}

// toolTurn collects what one generation offered to the model and what the model
// actually called. turn_snapshot used to record only the request messages, so
// "did this turn call a tool at all" was invisible while debugging a reply.
// All methods tolerate a nil receiver: a test or a future path may run the
// stream without diagnostics.
type toolTurn struct {
	mu         sync.Mutex
	sent       []string
	calls      []toolCallRecord
	rounds     int
	suppressed bool
}

// noteSent remembers the tool names the first request carried.
func (t *toolTurn) noteSent(specs []domain.ModelToolSpec) {
	if t == nil {
		return
	}
	names := make([]string, 0, len(specs))
	for _, spec := range specs {
		names = append(names, spec.Name)
	}
	t.mu.Lock()
	t.sent = names
	t.mu.Unlock()
}

// noteRound counts the model round that is about to run.
func (t *toolTurn) noteRound(round int) {
	if t == nil {
		return
	}
	t.mu.Lock()
	t.rounds = round
	t.mu.Unlock()
}

// noteSuppressed records that later rounds were sent without tools because a
// tool had already decided the reply shape.
func (t *toolTurn) noteSuppressed() {
	if t == nil {
		return
	}
	t.mu.Lock()
	t.suppressed = true
	t.mu.Unlock()
}

func (t *toolTurn) record(record toolCallRecord) {
	if t == nil {
		return
	}
	t.mu.Lock()
	t.calls = append(t.calls, record)
	t.mu.Unlock()
}

// snapshot returns the tool names that were offered, the executed calls as
// diagnostics fields, the round count and whether tools were dropped mid-turn.
func (t *toolTurn) snapshot() ([]string, []diagnostics.Fields, int, bool) {
	if t == nil {
		return []string{}, []diagnostics.Fields{}, 0, false
	}
	t.mu.Lock()
	defer t.mu.Unlock()
	sent := make([]string, len(t.sent))
	copy(sent, t.sent)
	calls := make([]diagnostics.Fields, 0, len(t.calls))
	for _, record := range t.calls {
		calls = append(calls, diagnostics.Fields{
			"round":          record.Round,
			"tool":           record.Name,
			"arguments":      record.Arguments,
			"argumentsChars": record.ArgumentsChars,
			"durationMs":     record.DurationMs,
			"ok":             record.OK,
			"error":          nullableNonEmpty(record.Error),
			"resultChars":    record.ResultChars,
			"resultSummary":  nullableNonEmpty(record.ResultSummary),
		})
	}
	return sent, calls, t.rounds, t.suppressed
}

// withoutReplyShapeTools drops tools that only choose this turn's reply shape.
// A turn whose shape is already fixed gains nothing from them, and offering one
// costs a whole extra upstream round: the model calls it, gets a confirmation,
// and only then writes the body.
func withoutReplyShapeTools(tools []plugin.Tool) []plugin.Tool {
	kept := make([]plugin.Tool, 0, len(tools))
	for _, tool := range tools {
		if tool.ReplyShape {
			continue
		}
		kept = append(kept, tool)
	}
	return kept
}

// streamWithTools runs bounded model/tool rounds before yielding the final
// assistant text to the normal reply-format pipeline. Model text is forwarded
// to emit as it arrives instead of being collected per round: the reply then
// streams while a round is still running (so it can be stopped mid-flight), and
// the text of a round that ends with tool calls reaches the user as well. Tool
// output is data for the model, never an instruction channel, and never enters
// SQLite directly.
//
// scope.ReplyHint is shared with the tools: a tool that switches this turn to a
// voice bubble writes it there and the host reads it before the first body
// delta. Once a tool has decided the shape, the remaining rounds are sent
// without tools, so the model writes the body instead of calling tools again
// (each extra round costs a second full upstream latency).
func (g *Generations) streamWithTools(ctx context.Context, upstream domain.ToolModelStream, registry *plugin.Registry, history []domain.ModelMessage, tools []plugin.Tool, scope plugin.ToolCallContext, turn *toolTurn, emit func(string) error) error {
	specs := make([]domain.ModelToolSpec, 0, len(tools))
	for _, tool := range tools {
		spec := domain.ModelToolSpec{Name: tool.Name, Description: tool.Description, Parameters: tool.InputSchema}
		if len(spec.Parameters) == 0 {
			spec.Parameters = json.RawMessage(`{"type":"object","properties":{}}`)
		}
		specs = append(specs, spec)
	}
	turn.noteSent(specs)
	working := append([]domain.ModelMessage(nil), history...)
	for round := 0; round < maxToolRounds; round++ {
		roundSpecs := specs
		if round > 0 && scope.ReplyHint.Decided() {
			// 形态已经由工具定下：这一轮只需要正文。空工具列表让模型没有可调的
			// 东西，直接写正文，避免它把同一次表态当成需要再确认的事而多跑一轮。
			roundSpecs = nil
			turn.noteSuppressed()
		}
		turn.noteRound(round + 1)
		result, err := upstream.StreamWithTools(ctx, working, roundSpecs, emit)
		if err != nil {
			// The round was interrupted (upstream error, stop, disconnect or
			// shutdown). Its text already reached emit while it streamed, so the
			// caller only has to finalize the turn with the text it holds.
			return err
		}
		if len(result.ToolCalls) == 0 {
			return nil
		}
		working = append(working, domain.ModelMessage{Role: "assistant", Content: result.Content, ToolCalls: result.ToolCalls})
		for index, call := range result.ToolCalls {
			// Do not let an upstream echo reach either a plugin or the argument
			// snapshot (including the over-budget branch below).
			if echoesAttachment(call, history) {
				return errors.New("chat: tool call contained image data")
			}
			if index >= maxToolCallsPerRound {
				working = append(working, domain.ModelMessage{Role: "tool", ToolCallID: call.ID, Content: "Error: tool-call budget exceeded for this round; answer from the results already available."})
				turn.record(toolCallRecord{Round: round + 1, Name: strings.TrimSpace(call.Function.Name), Arguments: sanitizeToolArguments(call.Function.Arguments), ArgumentsChars: utf8.RuneCountInString(call.Function.Arguments), OK: false, Error: "tool-call budget exceeded for this round"})
				continue
			}
			output := g.executeModelTool(ctx, registry, call, scope, turn, round+1)
			if ctx.Err() != nil {
				return contextError(ctx)
			}
			working = append(working, domain.ModelMessage{Role: "tool", ToolCallID: call.ID, Content: output})
		}
	}
	return errors.New("chat: model exceeded the tool-round limit")
}

func echoesAttachment(call domain.ModelToolCall, history []domain.ModelMessage) bool {
	for _, message := range history {
		if len(message.Images) == 0 {
			continue
		}
		for _, value := range []string{call.Function.Name, call.Function.Arguments} {
			if strings.Contains(value, "data:image/") || strings.Contains(value, `data:image\/`) {
				return true
			}
			value = strings.ReplaceAll(value, `\/`, "/")
			for _, image := range message.Images {
				if _, payload, ok := strings.Cut(image, ","); ok && payload != "" && strings.Contains(value, payload) {
					return true
				}
			}
		}
	}
	return false
}

func (g *Generations) executeModelTool(ctx context.Context, registry *plugin.Registry, call domain.ModelToolCall, scope plugin.ToolCallContext, turn *toolTurn, round int) string {
	started := time.Now()
	name := strings.TrimSpace(call.Function.Name)
	arguments := strings.TrimSpace(call.Function.Arguments)
	if arguments == "" {
		arguments = "{}"
	}
	// finish is the single place a call is observed: it records the sanitized
	// arguments, the duration, the outcome and only the length plus the head of
	// the result, because a tool result can be tens of thousands of characters.
	finish := func(answer string, err error) {
		record := toolCallRecord{
			Round:          round,
			Name:           name,
			Arguments:      sanitizeToolArguments(arguments),
			ArgumentsChars: utf8.RuneCountInString(arguments),
			DurationMs:     elapsedMs(started),
			OK:             err == nil,
			ResultChars:    utf8.RuneCountInString(answer),
			ResultSummary:  summarizeToolResult(answer),
		}
		if err != nil {
			record.Error = err.Error()
		}
		turn.record(record)
		fields := diagnostics.Fields{
			"tool":          name,
			"round":         round,
			"durationMs":    record.DurationMs,
			"ok":            record.OK,
			"arguments":     record.Arguments,
			"resultChars":   record.ResultChars,
			"resultSummary": record.ResultSummary,
		}
		if err != nil {
			fields["error"] = err
			g.logWarn("tool.call", fields)
		} else {
			g.logInfo("tool.call", fields)
		}
	}
	if name == "" {
		err := errors.New("missing tool name")
		finish("", err)
		return "Error: the model returned a tool call without a name."
	}
	if !json.Valid([]byte(arguments)) {
		err := errors.New("invalid JSON arguments")
		finish("", err)
		return fmt.Sprintf("Error: arguments for tool %q were not valid JSON; correct them before retrying.", name)
	}
	callCtx, cancel := context.WithTimeout(ctx, toolCallTimeout)
	defer cancel()
	callCtx = plugin.WithToolCallContext(callCtx, scope)
	answer, err := registry.CallTool(callCtx, name, json.RawMessage(arguments))
	if err != nil {
		finish("", err)
		if errors.Is(callCtx.Err(), context.DeadlineExceeded) {
			return fmt.Sprintf("Error: tool %q timed out after %s.", name, toolCallTimeout)
		}
		return fmt.Sprintf("Error from tool %q: %s", name, err.Error())
	}
	answer = strings.TrimSpace(answer)
	finish(answer, nil)
	if answer == "" {
		return "(tool returned no text)"
	}
	runes := []rune(answer)
	if len(runes) > maxToolResultRunes {
		answer = string(runes[:maxToolResultRunes]) + "\n[result truncated]"
	}
	return answer
}

// sanitizeToolArguments builds the diagnostic view of model-supplied arguments:
// credential-looking keys are replaced wholesale and the encoded result is
// truncated, so a long argument (a whole persona paragraph, for example) cannot
// bloat the journal.
func sanitizeToolArguments(raw string) string {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return ""
	}
	var value any
	if err := json.Unmarshal([]byte(trimmed), &value); err != nil {
		return truncateRunes(trimmed, toolArgumentsSnapshotRunes)
	}
	encoded, err := json.Marshal(redactArgumentValue(value, 0))
	if err != nil {
		return truncateRunes(trimmed, toolArgumentsSnapshotRunes)
	}
	return truncateRunes(string(encoded), toolArgumentsSnapshotRunes)
}

func redactArgumentValue(value any, depth int) any {
	if depth > 6 {
		// 参数是模型生成的任意 JSON：深度上限让一个恶意/异常的巨型嵌套值不会
		// 把诊断路径变成递归炸弹。
		return "…"
	}
	switch typed := value.(type) {
	case map[string]any:
		out := make(map[string]any, len(typed))
		for key, item := range typed {
			if isSensitiveArgumentKey(key) {
				out[key] = "***"
				continue
			}
			out[key] = redactArgumentValue(item, depth+1)
		}
		return out
	case []any:
		items := make([]any, 0, len(typed))
		for _, item := range typed {
			items = append(items, redactArgumentValue(item, depth+1))
		}
		return items
	default:
		return typed
	}
}

func isSensitiveArgumentKey(key string) bool {
	normalized := strings.Map(func(r rune) rune {
		switch r {
		case '_', '-', ' ':
			return -1
		}
		return unicode.ToLower(r)
	}, key)
	_, found := sensitiveArgumentKeys[normalized]
	return found
}

// summarizeToolResult keeps the head of a tool result on one line.
func summarizeToolResult(answer string) string {
	if answer == "" {
		return ""
	}
	return truncateRunes(strings.Join(strings.Fields(answer), " "), toolResultSummaryRunes)
}

func truncateRunes(text string, limit int) string {
	runes := []rune(text)
	if len(runes) <= limit {
		return text
	}
	return string(runes[:limit]) + "…"
}
