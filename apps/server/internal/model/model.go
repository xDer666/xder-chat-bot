// Package model implements the chat completion streams used by the server:
// the deterministic local mock and an OpenAI-compatible Chat Completions SSE
// client with per-attempt observation.
package model

import (
	"context"
	"errors"
	"strings"
	"time"

	"xder-chat-bot/server/internal/config"
	"xder-chat-bot/server/internal/domain"
)

const (
	// defaultMockDelay is applied before every mock output stage when New
	// receives a non-positive mockDelay.
	defaultMockDelay = 800 * time.Millisecond
	// companionReasoningEffort is requested for real chat turns; providers that
	// reject the field get one retry without it (see streamOpenAI).
	companionReasoningEffort = "low"
)

// stream implements domain.ModelStream. Observe returns a shallow copy with a
// different observer so one base stream can be shared by concurrent turns.
type stream struct {
	config    config.ModelConfig
	mockDelay time.Duration
	observer  domain.ModelObserver
}

var _ domain.ModelStream = (*stream)(nil)

// New builds a model stream for cfg. Only the OpenAI mode performs network
// I/O; every other mode uses the deterministic mock. mockDelay is waited
// before each mock output stage; non-positive values select the default 800ms.
func New(cfg config.ModelConfig, mockDelay time.Duration) domain.ModelStream {
	if mockDelay <= 0 {
		mockDelay = defaultMockDelay
	}
	return &stream{config: cfg, mockDelay: mockDelay}
}

// Observe returns a copy of the stream that reports every upstream HTTP
// attempt to observer. The receiver and other copies are left untouched.
func (s *stream) Observe(observer domain.ModelObserver) domain.ModelStream {
	clone := *s
	clone.observer = observer
	return &clone
}

// Stream runs one completion, forwarding text deltas to emit. A non-nil emit
// error aborts the stream and is returned to the caller.
func (s *stream) Stream(ctx context.Context, messages []domain.ModelMessage, emit func(delta string) error) error {
	if ctx == nil {
		ctx = context.Background()
	}
	if emit == nil {
		emit = func(string) error { return nil }
	}
	if s.config.Mode == domain.ModelModeOpenAI {
		return streamOpenAI(ctx, s.config, messages, emit, companionReasoningEffort, s.observer)
	}
	return streamMock(ctx, s.mockDelay, messages, emit)
}

// streamMock mirrors the TypeScript generator: cancellable delays, a fixed
// prefix, "/disconnect" failing after the prefix and a rune-based two-part
// echo of the last non-system message. Mock streams never report upstream attempts,
// matching createModel in src/model.ts.
func streamMock(ctx context.Context, delay time.Duration, messages []domain.ModelMessage, emit func(string) error) error {
	content := ""
	for index := len(messages) - 1; index >= 0; index-- {
		if messages[index].Role != "system" {
			content = messages[index].Content
			break
		}
	}
	if err := waitForDelay(ctx, delay); err != nil {
		return err
	}
	if err := emit("Mock response: "); err != nil {
		return err
	}
	if err := waitForDelay(ctx, delay); err != nil {
		return err
	}
	if lastMeaningfulLine(content) == "/disconnect" {
		return errors.New("Mock model disconnected")
	}
	characters := []rune(content)
	midpoint := (len(characters) + 1) / 2
	if err := emit(string(characters[:midpoint])); err != nil {
		return err
	}
	if midpoint < len(characters) {
		if err := waitForDelay(ctx, delay); err != nil {
			return err
		}
		if err := emit(string(characters[midpoint:])); err != nil {
			return err
		}
	}
	return nil
}

// lastMeaningfulLine returns the last non-blank line of text. The server prefixes
// every model-facing user message with its send time ([发送时间：…]), so mock
// triggers match the user's own text instead of the whole decorated message.
func lastMeaningfulLine(text string) string {
	lines := strings.Split(text, "\n")
	for index := len(lines) - 1; index >= 0; index-- {
		if line := trimJSSpace(lines[index]); line != "" {
			return line
		}
	}
	return ""
}

// waitForDelay waits for d or until ctx is cancelled, whichever comes first.
func waitForDelay(ctx context.Context, d time.Duration) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	timer := time.NewTimer(d)
	defer timer.Stop()
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-timer.C:
		return nil
	}
}

// isJSSpace reports whether character is ECMAScript WhiteSpace or
// LineTerminator, the set trimmed by String.prototype.trim(). It includes
// U+FEFF but deliberately excludes U+0085 (NEL) and U+180E, unlike Go's
// unicode.IsSpace.
func isJSSpace(character rune) bool {
	switch character {
	case '\t', '\n', '\v', '\f', '\r', ' ',
		'\u00A0', '\u1680',
		'\u2000', '\u2001', '\u2002', '\u2003', '\u2004',
		'\u2005', '\u2006', '\u2007', '\u2008', '\u2009', '\u200A',
		'\u2028', '\u2029', '\u202F', '\u205F', '\u3000', '\uFEFF':
		return true
	}
	return false
}

// trimJSSpace mirrors String.prototype.trim() so text checks match the TS
// client: a lone U+0085 (NEL) or U+180E is not whitespace and stays non-blank.
func trimJSSpace(value string) string {
	return strings.TrimFunc(value, isJSSpace)
}

// Probe checks that cfg can stream text. The mock always succeeds. OpenAI
// probes send a single prompt without reasoning_effort and require at least
// one non-blank delta.
func Probe(ctx context.Context, cfg config.ModelConfig) error {
	if ctx == nil {
		ctx = context.Background()
	}
	if cfg.Mode != domain.ModelModeOpenAI {
		return nil
	}
	receivedText := false
	err := streamOpenAI(
		ctx,
		cfg,
		[]domain.ModelMessage{{Role: "user", Content: "Reply with OK only."}},
		func(text string) error {
			if trimJSSpace(text) != "" {
				receivedText = true
			}
			return nil
		},
		"",
		nil,
	)
	if err != nil {
		return err
	}
	if !receivedText {
		return errors.New("Model did not stream text")
	}
	return nil
}
