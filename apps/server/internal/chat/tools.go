package chat

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"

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

// streamWithTools runs bounded model/tool rounds before yielding the final
// assistant text to the normal reply-format pipeline. Model text is forwarded
// to emit as it arrives instead of being collected per round: the reply then
// streams while a round is still running (so it can be stopped mid-flight), and
// the text of a round that ends with tool calls reaches the user as well. Tool
// output is data for the model, never an instruction channel, and never enters
// SQLite directly.
func (g *Generations) streamWithTools(ctx context.Context, upstream domain.ToolModelStream, registry *plugin.Registry, history []domain.ModelMessage, tools []plugin.Tool, scope plugin.ToolCallContext, emit func(string) error) error {
	specs := make([]domain.ModelToolSpec, 0, len(tools))
	for _, tool := range tools {
		spec := domain.ModelToolSpec{Name: tool.Name, Description: tool.Description, Parameters: tool.InputSchema}
		if len(spec.Parameters) == 0 {
			spec.Parameters = json.RawMessage(`{"type":"object","properties":{}}`)
		}
		specs = append(specs, spec)
	}
	working := append([]domain.ModelMessage(nil), history...)
	for round := 0; round < maxToolRounds; round++ {
		result, err := upstream.StreamWithTools(ctx, working, specs, emit)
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
			if index >= maxToolCallsPerRound {
				working = append(working, domain.ModelMessage{Role: "tool", ToolCallID: call.ID, Content: "Error: tool-call budget exceeded for this round; answer from the results already available."})
				continue
			}
			output := g.executeModelTool(ctx, registry, call, scope)
			if ctx.Err() != nil {
				return contextError(ctx)
			}
			working = append(working, domain.ModelMessage{Role: "tool", ToolCallID: call.ID, Content: output})
		}
	}
	return errors.New("chat: model exceeded the tool-round limit")
}

func (g *Generations) executeModelTool(ctx context.Context, registry *plugin.Registry, call domain.ModelToolCall, scope plugin.ToolCallContext) string {
	started := time.Now()
	name := strings.TrimSpace(call.Function.Name)
	finish := func(ok bool, err error) {
		fields := diagnostics.Fields{"tool": name, "durationMs": elapsedMs(started), "ok": ok}
		if err != nil {
			fields["error"] = err
			g.logWarn("tool.call", fields)
		} else {
			g.logInfo("tool.call", fields)
		}
	}
	if name == "" {
		err := errors.New("missing tool name")
		finish(false, err)
		return "Error: the model returned a tool call without a name."
	}
	arguments := strings.TrimSpace(call.Function.Arguments)
	if arguments == "" {
		arguments = "{}"
	}
	if !json.Valid([]byte(arguments)) {
		err := errors.New("invalid JSON arguments")
		finish(false, err)
		return fmt.Sprintf("Error: arguments for tool %q were not valid JSON; correct them before retrying.", name)
	}
	callCtx, cancel := context.WithTimeout(ctx, toolCallTimeout)
	defer cancel()
	callCtx = plugin.WithToolCallContext(callCtx, scope)
	answer, err := registry.CallTool(callCtx, name, json.RawMessage(arguments))
	if err != nil {
		finish(false, err)
		if errors.Is(callCtx.Err(), context.DeadlineExceeded) {
			return fmt.Sprintf("Error: tool %q timed out after %s.", name, toolCallTimeout)
		}
		return fmt.Sprintf("Error from tool %q: %s", name, err.Error())
	}
	finish(true, nil)
	answer = strings.TrimSpace(answer)
	if answer == "" {
		return "(tool returned no text)"
	}
	runes := []rune(answer)
	if len(runes) > maxToolResultRunes {
		answer = string(runes[:maxToolResultRunes]) + "\n[result truncated]"
	}
	return answer
}
