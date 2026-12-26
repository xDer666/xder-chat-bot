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
	Model           string                `json:"model"`
	Messages        []domain.ModelMessage `json:"messages"`
	Stream          bool                  `json:"stream"`
	ReasoningEffort string                `json:"reasoning_effort,omitempty"`
	Tools           []chatCompletionTool  `json:"tools,omitempty"`
	ToolChoice      string                `json:"tool_choice,omitempty"`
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

// requestOpenAI sends one streaming Chat Completions request. messages is
// normalized to an empty JSON array when nil, matching JSON.stringify of an
// empty JS array.
func requestOpenAI(ctx context.Context, cfg config.ModelConfig, messages []domain.ModelMessage, reasoning string) (*http.Response, error) {
	return requestOpenAIWithTools(ctx, cfg, messages, reasoning, nil)
}

func requestOpenAIWithTools(ctx context.Context, cfg config.ModelConfig, messages []domain.ModelMessage, reasoning string, tools []domain.ModelToolSpec) (*http.Response, error) {
	if messages == nil {
		messages = []domain.ModelMessage{}
	}
	formattedTools, choice := requestTools(tools)
	payload, err := json.Marshal(chatCompletionRequest{
		Model:           cfg.Model,
		Messages:        messages,
		Stream:          true,
		ReasoningEffort: reasoning,
		Tools:           formattedTools,
		ToolChoice:      choice,
	})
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

// observedRequest performs one HTTP attempt, timing it and notifying the
// observer with either the response metadata or the transport error. The
// returned cancel function must be called once the response is no longer
// needed; it cancels the per-attempt request context (which also unblocks a
// body read during excerpt collection).
func observedRequest(ctx context.Context, cfg config.ModelConfig, messages []domain.ModelMessage, reasoning string, attempt int, observer domain.ModelObserver) (*http.Response, context.CancelFunc, error) {
	return observedRequestWithTools(ctx, cfg, messages, reasoning, nil, attempt, observer)
}

func observedRequestWithTools(ctx context.Context, cfg config.ModelConfig, messages []domain.ModelMessage, reasoning string, tools []domain.ModelToolSpec, attempt int, observer domain.ModelObserver) (*http.Response, context.CancelFunc, error) {
	started := time.Now()
	requestCtx, cancel := context.WithCancel(ctx)
	response, err := requestOpenAIWithTools(requestCtx, cfg, messages, reasoning, tools)
	if err != nil {
		cancel()
		notifyObserved(observer, domain.ModelAttemptObservation{
			Kind:            "upstream_attempt",
			Attempt:         attempt,
			ReasoningEffort: optionalString(reasoning),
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
		ReasoningEffort: optionalString(reasoning),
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

// streamOpenAI performs the OpenAI SSE exchange. reasoning is "low" for chat
// and "" for probes; a 400/422 rejection of the reasoning field is retried
// exactly once without it. Transport, cancellation and emit errors are
// returned unchanged; non-2xx or non-SSE responses become *ModelResponseError.
func streamOpenAI(ctx context.Context, cfg config.ModelConfig, messages []domain.ModelMessage, emit func(string) error, reasoning string, observer domain.ModelObserver) error {
	attempt := 1
	response, cancel, err := observedRequest(ctx, cfg, messages, reasoning, attempt, observer)
	if err != nil {
		return err
	}
	// Providers that do not speak the OpenAI reasoning field still work with their default.
	if !isSuccess(response.StatusCode) && reasoning != "" &&
		(response.StatusCode == http.StatusBadRequest || response.StatusCode == http.StatusUnprocessableEntity) {
		if response.Body != nil {
			_ = response.Body.Close()
		}
		if cancel != nil {
			cancel()
		}
		attempt++
		response, cancel, err = observedRequest(ctx, cfg, messages, "", attempt, observer)
		if err != nil {
			return err
		}
	}
	if cancel != nil {
		defer cancel()
	}
	mediaType := mediaTypeOf(response)
	if !isSuccess(response.StatusCode) || !responseHasBody(response) || mediaTypeValue(mediaType) != "text/event-stream" {
		var excerpt string
		if mediaTypeValue(mediaType) == "text/event-stream" {
			// An error status with an SSE body: cancel it without reading, as the TS code does.
			if responseHasBody(response) {
				_ = response.Body.Close()
			}
		} else {
			excerpt = readResponseExcerpt(response, cancel)
		}
		return &ModelResponseError{
			Status:      response.StatusCode,
			MediaType:   mediaTypeValue(mediaType),
			BodyExcerpt: excerpt,
		}
	}
	defer response.Body.Close()
	return readSSEStream(ctx, response.Body, emit)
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
