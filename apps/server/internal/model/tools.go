package model

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"sort"
	"strings"
	"unicode/utf8"

	"xder-chat-bot/server/internal/config"
	"xder-chat-bot/server/internal/domain"
)

var _ domain.ToolModelStream = (*stream)(nil)

// StreamWithTools is one OpenAI-compatible function-calling round. Without
// tools (or for the deterministic mock) it stays on the normal text path.
func (s *stream) StreamWithTools(ctx context.Context, messages []domain.ModelMessage, tools []domain.ModelToolSpec, emit func(string) error) (domain.ToolStreamResult, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	if emit == nil {
		emit = func(string) error { return nil }
	}
	if s.config.Mode != domain.ModelModeOpenAI || len(tools) == 0 {
		var answer strings.Builder
		err := s.Stream(ctx, messages, func(delta string) error { answer.WriteString(delta); return emit(delta) })
		return domain.ToolStreamResult{Content: answer.String()}, err
	}
	return streamOpenAITools(ctx, s.config, messages, tools, emit, companionReasoningEffort, s.observer)
}

func streamOpenAITools(ctx context.Context, cfg config.ModelConfig, messages []domain.ModelMessage, tools []domain.ModelToolSpec, emit func(string) error, reasoning string, observer domain.ModelObserver) (domain.ToolStreamResult, error) {
	attempt := 1
	response, cancel, err := observedRequestWithTools(ctx, cfg, messages, reasoning, tools, attempt, observer)
	if err != nil {
		return domain.ToolStreamResult{}, err
	}
	if !isSuccess(response.StatusCode) && reasoning != "" && (response.StatusCode == http.StatusBadRequest || response.StatusCode == http.StatusUnprocessableEntity) {
		if response.Body != nil {
			_ = response.Body.Close()
		}
		if cancel != nil {
			cancel()
		}
		attempt++
		response, cancel, err = observedRequestWithTools(ctx, cfg, messages, "", tools, attempt, observer)
		if err != nil {
			return domain.ToolStreamResult{}, err
		}
	}
	if cancel != nil {
		defer cancel()
	}
	mediaType := mediaTypeOf(response)
	if !isSuccess(response.StatusCode) || !responseHasBody(response) || mediaTypeValue(mediaType) != "text/event-stream" {
		var excerpt string
		if mediaTypeValue(mediaType) == "text/event-stream" {
			if responseHasBody(response) {
				_ = response.Body.Close()
			}
		} else {
			excerpt = readResponseExcerpt(response, cancel)
		}
		return domain.ToolStreamResult{}, &ModelResponseError{Status: response.StatusCode, MediaType: mediaTypeValue(mediaType), BodyExcerpt: excerpt}
	}
	defer response.Body.Close()
	pending := make(map[int]*domain.ModelToolCall)
	var answer strings.Builder
	err = readToolSSE(ctx, response.Body, func(delta string) error {
		answer.WriteString(delta)
		return emit(delta)
	}, pending)
	if err != nil {
		return domain.ToolStreamResult{}, err
	}
	indexes := make([]int, 0, len(pending))
	for index := range pending {
		indexes = append(indexes, index)
	}
	sort.Ints(indexes)
	calls := make([]domain.ModelToolCall, 0, len(indexes))
	for _, index := range indexes {
		call := *pending[index]
		if call.Type == "" {
			call.Type = "function"
		}
		if call.ID == "" {
			call.ID = fmt.Sprintf("call_%d", index)
		}
		calls = append(calls, call)
	}
	return domain.ToolStreamResult{Content: answer.String(), ToolCalls: calls}, nil
}

func readToolSSE(ctx context.Context, body io.Reader, emit func(string) error, pending map[int]*domain.ModelToolCall) error {
	if ctx == nil {
		ctx = context.Background()
	}
	reader := bufio.NewReaderSize(body, 16*1024)
	if prefix, _ := reader.Peek(3); len(prefix) == 3 && prefix[0] == 0xEF && prefix[1] == 0xBB && prefix[2] == 0xBF {
		_, _ = reader.Discard(3)
	}
	parser := newSSEParser(func(eventType, data string) error {
		if eventType == "error" {
			return &UpstreamEventError{UpstreamEvent: truncateUTF16(data, upstreamEventMaxChars)}
		}
		if data == "[DONE]" {
			return errSSEStreamDone
		}
		return emitToolSSEData(data, emit, pending)
	})
	buffer := make([]byte, 32*1024)
	for {
		if err := ctx.Err(); err != nil {
			return err
		}
		n, readErr := reader.Read(buffer)
		if n > 0 {
			if err := parser.feed(buffer[:n]); err != nil {
				if errors.Is(err, errSSEStreamDone) {
					return nil
				}
				return err
			}
		}
		if readErr != nil {
			if err := ctx.Err(); err != nil {
				return err
			}
			if errors.Is(readErr, io.EOF) {
				return errModelStreamIncomplete
			}
			return readErr
		}
	}
}

func emitToolSSEData(data string, emit func(string) error, pending map[int]*domain.ModelToolCall) error {
	if !utf8.ValidString(data) {
		return errModelSSEInvalidUTF8
	}
	var root struct {
		Choices []struct {
			Index int `json:"index"`
			Delta struct {
				Content   *string `json:"content"`
				ToolCalls []struct {
					Index    *int   `json:"index"`
					ID       string `json:"id"`
					Type     string `json:"type"`
					Function struct {
						Name      string `json:"name"`
						Arguments string `json:"arguments"`
					} `json:"function"`
				} `json:"tool_calls"`
			} `json:"delta"`
		} `json:"choices"`
	}
	if err := json.Unmarshal([]byte(data), &root); err != nil {
		return fmt.Errorf("Invalid model SSE event: %w", err)
	}
	if root.Choices == nil {
		return errInvalidModelSSEEvent
	}
	for _, choice := range root.Choices {
		if choice.Index != 0 {
			continue
		}
		if choice.Delta.Content != nil && *choice.Delta.Content != "" {
			if err := emit(*choice.Delta.Content); err != nil {
				return err
			}
		}
		for _, fragment := range choice.Delta.ToolCalls {
			index := 0
			if fragment.Index != nil {
				index = *fragment.Index
			}
			call := pending[index]
			if call == nil {
				call = &domain.ModelToolCall{}
				pending[index] = call
			}
			if call.ID == "" && fragment.ID != "" {
				call.ID = fragment.ID
			}
			if call.Type == "" && fragment.Type != "" {
				call.Type = fragment.Type
			}
			call.Function.Name += fragment.Function.Name
			call.Function.Arguments += fragment.Function.Arguments
		}
	}
	return nil
}
