package model

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"reflect"
	"strings"
	"sync"
	"testing"
	"time"
	"unicode/utf8"

	"xder-chat-bot/server/internal/config"
	"xder-chat-bot/server/internal/domain"
)

func mockConfig() config.ModelConfig {
	return config.ModelConfig{Mode: domain.ModelModeMock}
}

func openAIConfig(server *httptest.Server) config.ModelConfig {
	port := server.URL[strings.LastIndexByte(server.URL, ':')+1:]
	return config.ModelConfig{
		Mode:     domain.ModelModeOpenAI,
		BaseURL:  server.URL,
		Endpoint: server.URL + "/v1/chat/completions",
		Model:    "test-model",
		APIKey:   "stub-" + port,
	}
}

func collectDeltas(t *testing.T, stream domain.ModelStream, ctx context.Context, messages []domain.ModelMessage) ([]string, error) {
	t.Helper()
	var deltas []string
	err := stream.Stream(ctx, messages, func(delta string) error {
		deltas = append(deltas, delta)
		return nil
	})
	return deltas, err
}

type capturedRequest struct {
	Method        string
	Path          string
	Authorization string
	Accept        string
	ContentType   string
	Body          map[string]any
}

type upstreamRecorder struct {
	mu       sync.Mutex
	requests []capturedRequest
}

func (r *upstreamRecorder) add(request capturedRequest) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.requests = append(r.requests, request)
}

func (r *upstreamRecorder) all() []capturedRequest {
	r.mu.Lock()
	defer r.mu.Unlock()
	result := make([]capturedRequest, len(r.requests))
	copy(result, r.requests)
	return result
}

// readCapturedRequest decodes one upstream request. It runs inside an HTTP
// handler goroutine, so it reports problems with Errorf instead of Fatalf.
func readCapturedRequest(t *testing.T, request *http.Request) capturedRequest {
	t.Helper()
	body := make(map[string]any)
	if err := json.NewDecoder(request.Body).Decode(&body); err != nil {
		t.Errorf("decode upstream request body: %v", err)
	}
	return capturedRequest{
		Method:        request.Method,
		Path:          request.URL.Path,
		Authorization: request.Header.Get("Authorization"),
		Accept:        request.Header.Get("Accept"),
		ContentType:   request.Header.Get("Content-Type"),
		Body:          body,
	}
}

func writeDeltaFrame(t *testing.T, w http.ResponseWriter, content string) {
	t.Helper()
	payload, err := json.Marshal(map[string]any{
		"choices": []any{map[string]any{
			"index": 0,
			"delta": map[string]any{"content": content},
		}},
	})
	if err != nil {
		t.Errorf("encode delta frame: %v", err)
		return
	}
	_, _ = w.Write([]byte("data: " + string(payload) + "\n\n"))
}

func writeDone(w http.ResponseWriter) {
	_, _ = w.Write([]byte("data: [DONE]\n\n"))
}

func TestMockStreamSequences(t *testing.T) {
	stream := New(mockConfig(), time.Millisecond)
	cases := []struct {
		content string
		want    []string
	}{
		{"", []string{"Mock response: ", ""}},
		{"a", []string{"Mock response: ", "a"}},
		{"Hello", []string{"Mock response: ", "Hel", "lo"}},
		{"🌍a", []string{"Mock response: ", "🌍", "a"}},
		{"🌍", []string{"Mock response: ", "🌍"}},
	}
	for _, testCase := range cases {
		deltas, err := collectDeltas(t, stream, context.Background(), []domain.ModelMessage{{Role: "user", Content: testCase.content}})
		if err != nil {
			t.Fatalf("content %q: unexpected error: %v", testCase.content, err)
		}
		if !reflect.DeepEqual(deltas, testCase.want) {
			t.Fatalf("content %q: deltas = %q, want %q", testCase.content, deltas, testCase.want)
		}
	}
}

func TestMockDisconnectAndCancellation(t *testing.T) {
	stream := New(mockConfig(), time.Millisecond)
	deltas, err := collectDeltas(t, stream, context.Background(), []domain.ModelMessage{{Role: "user", Content: "/disconnect"}})
	if err == nil || err.Error() != "Mock model disconnected" {
		t.Fatalf("want Mock model disconnected, got %v", err)
	}
	if !reflect.DeepEqual(deltas, []string{"Mock response: "}) {
		t.Fatalf("deltas before failure = %q", deltas)
	}

	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	called := 0
	err = stream.Stream(ctx, []domain.ModelMessage{{Role: "user", Content: "hello"}}, func(string) error {
		called++
		return nil
	})
	if !errors.Is(err, context.Canceled) {
		t.Fatalf("pre-cancelled context: want context.Canceled, got %v", err)
	}
	if called != 0 {
		t.Fatalf("pre-cancelled context emitted %d deltas", called)
	}

	ctx, cancel = context.WithCancel(context.Background())
	defer cancel()
	go func() {
		time.Sleep(15 * time.Millisecond)
		cancel()
	}()
	started := time.Now()
	_, err = collectDeltas(t, New(mockConfig(), time.Hour), ctx, []domain.ModelMessage{{Role: "user", Content: "hello"}})
	if !errors.Is(err, context.Canceled) {
		t.Fatalf("cancelled mid-delay: want context.Canceled, got %v", err)
	}
	if time.Since(started) > 3*time.Second {
		t.Fatalf("cancellation did not interrupt the mock delay")
	}
}

func TestMockEmitErrorStopsStream(t *testing.T) {
	stream := New(mockConfig(), time.Millisecond)
	boom := errors.New("emit boom")
	calls := 0
	err := stream.Stream(context.Background(), []domain.ModelMessage{{Role: "user", Content: "hello"}}, func(string) error {
		calls++
		if calls == 2 {
			return boom
		}
		return nil
	})
	if !errors.Is(err, boom) {
		t.Fatalf("want emit boom, got %v", err)
	}
	if calls != 2 {
		t.Fatalf("emit calls = %d, want 2", calls)
	}
}

func TestProbeMockSucceeds(t *testing.T) {
	if err := Probe(context.Background(), mockConfig()); err != nil {
		t.Fatalf("mock probe failed: %v", err)
	}
}

func TestOpenAIImagePartsSurviveRetryAndToolContinuation(t *testing.T) {
	recorder := &upstreamRecorder{}
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		recorder.add(readCapturedRequest(t, r))
		if len(recorder.all()) == 1 {
			http.Error(w, "unsupported reasoning_effort", http.StatusBadRequest)
			return
		}
		w.Header().Set("Content-Type", "text/event-stream")
		writeDeltaFrame(t, w, "ok")
		writeDone(w)
	}))
	defer server.Close()
	stream := New(openAIConfig(server), 0)
	images := []string{"data:image/png;base64,YQ==", "data:image/jpeg;base64,Yg=="}
	messages := []domain.ModelMessage{{Role: "user", Content: "说明", Images: images}}
	tools := []domain.ModelToolSpec{{Name: "example"}}
	if _, err := stream.(domain.ToolModelStream).StreamWithTools(t.Context(), messages, tools, nil); err != nil {
		t.Fatal(err)
	}
	call := domain.ModelToolCall{ID: "c1", Type: "function"}
	call.Function.Name, call.Function.Arguments = "example", "{}"
	continued := append(messages, domain.ModelMessage{Role: "assistant", ToolCalls: []domain.ModelToolCall{call}}, domain.ModelMessage{Role: "tool", Content: "result", ToolCallID: call.ID})
	if err := stream.Stream(t.Context(), continued, nil); err != nil {
		t.Fatal(err)
	}
	requests := recorder.all()
	if len(requests) != 3 {
		t.Fatalf("expected retry and continuation, got %d requests", len(requests))
	}
	want := map[string]any{"role": "user", "content": []any{
		map[string]any{"type": "text", "text": "说明"},
		map[string]any{"type": "image_url", "image_url": map[string]any{"url": images[0]}},
		map[string]any{"type": "image_url", "image_url": map[string]any{"url": images[1]}},
	}}
	for i, request := range requests {
		wire, ok := request.Body["messages"].([]any)
		if !ok || len(wire) == 0 || !reflect.DeepEqual(wire[0], want) {
			t.Fatalf("incorrect multimodal parts in attempt %d", i+1)
		}
		if i == 2 && (len(wire) != 3 || wire[1].(map[string]any)["tool_calls"] == nil || wire[2].(map[string]any)["tool_call_id"] != call.ID) {
			t.Fatal("continuation lost tool metadata")
		}
	}
	if snapshot, err := json.Marshal(messages); err != nil || strings.Contains(string(snapshot), "data:image") {
		t.Fatal("generic message serialization must not include image payloads")
	}
	if err := stream.Stream(t.Context(), []domain.ModelMessage{{Role: "user", Content: "next"}}, nil); err != nil {
		t.Fatal(err)
	}
	requests = recorder.all()
	plain := []any{map[string]any{"role": "user", "content": "next"}}
	if !reflect.DeepEqual(requests[len(requests)-1].Body["messages"], plain) {
		t.Fatal("a fresh text request must not inherit images from the previous request")
	}
}

func TestOpenAIImageErrorsOmitProviderEcho(t *testing.T) {
	image := "data:image/png;base64,YQ=="
	messages := []domain.ModelMessage{{Role: "user", Images: []string{image}}}
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if readCapturedRequest(t, r).Body["tools"] == nil {
			http.Error(w, image, http.StatusBadGateway)
			return
		}
		w.Header().Set("Content-Type", "text/event-stream")
		fmt.Fprintf(w, "event: error\ndata: %s\n\n", image)
	}))
	defer server.Close()
	stream := New(openAIConfig(server), 0)
	var responseErr *ModelResponseError
	if err := stream.Stream(t.Context(), messages, nil); !errors.As(err, &responseErr) || responseErr.Status != http.StatusBadGateway || responseErr.BodyExcerpt != "" {
		t.Fatal("image request HTTP errors must retain status but discard the echoed body")
	}
	_, err := stream.(domain.ToolModelStream).StreamWithTools(t.Context(), messages, []domain.ModelToolSpec{{Name: "example"}}, nil)
	var eventErr *UpstreamEventError
	if !errors.As(err, &eventErr) || eventErr.UpstreamEvent != "" {
		t.Fatal("image request SSE errors must discard the echoed event")
	}
}

func TestOpenAIStreamSendsRequestAndReportsAttempt(t *testing.T) {
	recorder := &upstreamRecorder{}
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		recorder.add(readCapturedRequest(t, r))
		w.Header().Set("Content-Type", "text/event-stream; charset=utf-8")
		writeDeltaFrame(t, w, "你")
		writeDeltaFrame(t, w, "好")
		writeDone(w)
	}))
	defer server.Close()

	var observations []domain.ModelAttemptObservation
	cfg := openAIConfig(server)
	stream := New(cfg, 0).Observe(func(observation domain.ModelAttemptObservation) {
		observations = append(observations, observation)
	})
	deltas, err := collectDeltas(t, stream, context.Background(), []domain.ModelMessage{
		{Role: "system", Content: "persona"},
		{Role: "user", Content: "hello"},
	})
	if err != nil {
		t.Fatalf("Stream returned error: %v", err)
	}
	if !reflect.DeepEqual(deltas, []string{"你", "好"}) {
		t.Fatalf("deltas = %q", deltas)
	}

	requests := recorder.all()
	if len(requests) != 1 {
		t.Fatalf("requests = %d, want 1", len(requests))
	}
	request := requests[0]
	if request.Method != http.MethodPost || request.Path != "/v1/chat/completions" {
		t.Errorf("request line = %s %s", request.Method, request.Path)
	}
	if request.Authorization != "Bearer "+cfg.APIKey {
		t.Error("request authorization does not match model configuration")
	}
	if request.Accept != "text/event-stream" {
		t.Errorf("Accept = %q", request.Accept)
	}
	if request.ContentType != "application/json" {
		t.Errorf("Content-Type = %q", request.ContentType)
	}
	if request.Body["model"] != "test-model" || request.Body["stream"] != true {
		t.Errorf("body model/stream = %v/%v", request.Body["model"], request.Body["stream"])
	}
	if request.Body["reasoning_effort"] != "low" {
		t.Errorf("reasoning_effort = %v", request.Body["reasoning_effort"])
	}
	if messages, ok := request.Body["messages"].([]any); !ok || len(messages) != 2 {
		t.Errorf("messages = %v", request.Body["messages"])
	} else if last, ok := messages[1].(map[string]any); !ok || last["role"] != "user" || last["content"] != "hello" {
		t.Errorf("last message = %v", messages[1])
	}

	if len(observations) != 1 {
		t.Fatalf("observations = %d, want 1", len(observations))
	}
	observation := observations[0]
	if observation.Kind != "upstream_attempt" || observation.Attempt != 1 {
		t.Errorf("kind/attempt = %q/%d", observation.Kind, observation.Attempt)
	}
	if observation.ReasoningEffort == nil || *observation.ReasoningEffort != "low" {
		t.Errorf("reasoningEffort = %v", observation.ReasoningEffort)
	}
	if observation.Status == nil || *observation.Status != http.StatusOK || observation.OK == nil || !*observation.OK {
		t.Errorf("status/ok = %v/%v", observation.Status, observation.OK)
	}
	if observation.MediaType == nil || *observation.MediaType != "text/event-stream" {
		t.Errorf("mediaType = %v", observation.MediaType)
	}
	if observation.HasBody == nil || !*observation.HasBody || observation.Error != nil {
		t.Errorf("hasBody/error = %v/%v", observation.HasBody, observation.Error)
	}
	if observation.DurationMs < 0 {
		t.Errorf("negative durationMs: %v", observation.DurationMs)
	}
}

func TestOpenAIReasoningFallback(t *testing.T) {
	for _, rejectStatus := range []int{http.StatusBadRequest, http.StatusUnprocessableEntity} {
		t.Run(fmt.Sprintf("status-%d", rejectStatus), func(t *testing.T) {
			recorder := &upstreamRecorder{}
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				request := readCapturedRequest(t, r)
				recorder.add(request)
				if len(recorder.all()) == 1 {
					if request.Body["reasoning_effort"] != "low" {
						t.Errorf("first attempt reasoning_effort = %v", request.Body["reasoning_effort"])
					}
					w.Header().Set("Content-Type", "application/json")
					w.WriteHeader(rejectStatus)
					_, _ = w.Write([]byte(`{"error":{"message":"unsupported"}}`))
					return
				}
				if _, exists := request.Body["reasoning_effort"]; exists {
					t.Errorf("retry must not send reasoning_effort: %v", request.Body)
				}
				w.Header().Set("Content-Type", "text/event-stream")
				writeDeltaFrame(t, w, "fallback")
				writeDone(w)
			}))
			defer server.Close()

			var attempts []domain.ModelAttemptObservation
			stream := New(openAIConfig(server), 0).Observe(func(observation domain.ModelAttemptObservation) {
				attempts = append(attempts, observation)
			})
			deltas, err := collectDeltas(t, stream, context.Background(), []domain.ModelMessage{{Role: "user", Content: "hi"}})
			if err != nil {
				t.Fatalf("Stream returned error: %v", err)
			}
			if !reflect.DeepEqual(deltas, []string{"fallback"}) {
				t.Fatalf("deltas = %q", deltas)
			}
			if len(recorder.all()) != 2 {
				t.Fatalf("upstream attempts = %d, want 2", len(recorder.all()))
			}
			if len(attempts) != 2 {
				t.Fatalf("observations = %d, want 2", len(attempts))
			}
			first, second := attempts[0], attempts[1]
			if first.Attempt != 1 || first.ReasoningEffort == nil || *first.ReasoningEffort != "low" {
				t.Errorf("first attempt = %+v", first)
			}
			if first.Status == nil || *first.Status != rejectStatus || first.OK == nil || *first.OK {
				t.Errorf("first status/ok = %v/%v", first.Status, first.OK)
			}
			if first.MediaType == nil || *first.MediaType != "application/json" {
				t.Errorf("first mediaType = %v", first.MediaType)
			}
			if second.Attempt != 2 || second.ReasoningEffort != nil {
				t.Errorf("second attempt = %+v", second)
			}
			if second.Status == nil || *second.Status != http.StatusOK || second.OK == nil || !*second.OK {
				t.Errorf("second status/ok = %v/%v", second.Status, second.OK)
			}
		})
	}
}

func TestObserverPanicIsIsolated(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/event-stream")
		writeDeltaFrame(t, w, "ok")
		writeDone(w)
	}))
	defer server.Close()
	stream := New(openAIConfig(server), 0).Observe(func(domain.ModelAttemptObservation) {
		panic("observer boom")
	})
	deltas, err := collectDeltas(t, stream, context.Background(), []domain.ModelMessage{{Role: "user", Content: "hi"}})
	if err != nil {
		t.Fatalf("observer panic leaked into the stream: %v", err)
	}
	if !reflect.DeepEqual(deltas, []string{"ok"}) {
		t.Fatalf("deltas = %q", deltas)
	}
}

func TestModelResponseErrors(t *testing.T) {
	cases := []struct {
		name          string
		status        int
		contentType   string
		body          string
		wantMediaType string
		wantExcerpt   string
	}{
		{"json error", http.StatusServiceUnavailable, "application/json; charset=utf-8", `{"error":"busy"}`, "application/json", `{"error":"busy"}`},
		{"plain text trimmed", http.StatusUnauthorized, "text/plain", "  Unauthorized  ", "text/plain", "Unauthorized"},
		{"non-sse success body", http.StatusOK, "text/html", "<html>no</html>", "text/html", "<html>no</html>"},
		{"sse error status is not read", http.StatusInternalServerError, "text/event-stream", "data: nope\n\n", "text/event-stream", ""},
	}
	for _, testCase := range cases {
		t.Run(testCase.name, func(t *testing.T) {
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				w.Header().Set("Content-Type", testCase.contentType)
				w.WriteHeader(testCase.status)
				_, _ = w.Write([]byte(testCase.body))
			}))
			defer server.Close()
			deltas, err := collectDeltas(t, New(openAIConfig(server), 0), context.Background(), []domain.ModelMessage{{Role: "user", Content: "hi"}})
			if len(deltas) != 0 {
				t.Fatalf("unexpected deltas: %q", deltas)
			}
			var responseErr *ModelResponseError
			if !errors.As(err, &responseErr) {
				t.Fatalf("want *ModelResponseError, got %T: %v", err, err)
			}
			if responseErr.Status != testCase.status || responseErr.MediaType != testCase.wantMediaType || responseErr.BodyExcerpt != testCase.wantExcerpt {
				t.Fatalf("response error = %+v", responseErr)
			}
			if responseErr.Error() != "Model did not return an SSE response" {
				t.Errorf("message = %q", responseErr.Error())
			}
			if responseErr.DiagnosticName() != "ModelResponseError" {
				t.Errorf("diagnostic name = %q", responseErr.DiagnosticName())
			}
			fields := responseErr.DiagnosticFields()
			if fields["status"] != testCase.status {
				t.Errorf("diagnostic status = %v", fields["status"])
			}
			if testCase.wantMediaType == "" {
				if fields["mediaType"] != nil {
					t.Errorf("diagnostic mediaType = %v, want nil", fields["mediaType"])
				}
			} else if fields["mediaType"] != testCase.wantMediaType {
				t.Errorf("diagnostic mediaType = %v", fields["mediaType"])
			}
			if testCase.wantExcerpt == "" {
				if fields["bodyExcerpt"] != nil {
					t.Errorf("diagnostic bodyExcerpt = %v, want nil", fields["bodyExcerpt"])
				}
			} else if fields["bodyExcerpt"] != testCase.wantExcerpt {
				t.Errorf("diagnostic bodyExcerpt = %v", fields["bodyExcerpt"])
			}
		})
	}
}

func TestResponseExcerptIsBounded(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/plain")
		w.WriteHeader(http.StatusBadGateway)
		_, _ = w.Write([]byte(strings.Repeat("a", 3000)))
	}))
	defer server.Close()
	_, err := collectDeltas(t, New(openAIConfig(server), 0), context.Background(), []domain.ModelMessage{{Role: "user", Content: "hi"}})
	var responseErr *ModelResponseError
	if !errors.As(err, &responseErr) {
		t.Fatalf("want *ModelResponseError, got %T: %v", err, err)
	}
	if len(responseErr.BodyExcerpt) != 2000 {
		t.Fatalf("excerpt length = %d, want 2000", len(responseErr.BodyExcerpt))
	}

	invalid := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/plain")
		w.WriteHeader(http.StatusBadGateway)
		_, _ = w.Write([]byte{0xff, 0xfe, 'o', 'k'})
	}))
	defer invalid.Close()
	_, err = collectDeltas(t, New(openAIConfig(invalid), 0), context.Background(), []domain.ModelMessage{{Role: "user", Content: "hi"}})
	var invalidErr *ModelResponseError
	if !errors.As(err, &invalidErr) {
		t.Fatalf("want *ModelResponseError for invalid UTF-8, got %T: %v", err, err)
	}
	if !utf8.ValidString(invalidErr.BodyExcerpt) || !strings.HasSuffix(invalidErr.BodyExcerpt, "ok") {
		t.Fatalf("invalid UTF-8 excerpt = %q", invalidErr.BodyExcerpt)
	}
}

func TestResponseExcerptTimesOut(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/plain")
		w.WriteHeader(http.StatusBadGateway)
		_, _ = w.Write([]byte("partial"))
		if flusher, ok := w.(http.Flusher); ok {
			flusher.Flush()
		}
		select {
		case <-r.Context().Done():
		case <-time.After(5 * time.Second):
		}
	}))
	defer server.Close()
	started := time.Now()
	_, err := collectDeltas(t, New(openAIConfig(server), 0), context.Background(), []domain.ModelMessage{{Role: "user", Content: "hi"}})
	elapsed := time.Since(started)
	var responseErr *ModelResponseError
	if !errors.As(err, &responseErr) {
		t.Fatalf("want *ModelResponseError, got %T: %v", err, err)
	}
	if responseErr.Status != http.StatusBadGateway || responseErr.BodyExcerpt != "partial" {
		t.Fatalf("response error = %+v", responseErr)
	}
	if elapsed < 900*time.Millisecond || elapsed > 4*time.Second {
		t.Fatalf("excerpt read took %v, want about 1s", elapsed)
	}
}

func TestRedirectsAreNotFollowed(t *testing.T) {
	var mu sync.Mutex
	redirectedHits := 0
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/v1/chat/completions" {
			mu.Lock()
			redirectedHits++
			mu.Unlock()
			w.WriteHeader(http.StatusOK)
			return
		}
		http.Redirect(w, r, "/redirected", http.StatusTemporaryRedirect)
	}))
	defer server.Close()
	var attempts []domain.ModelAttemptObservation
	stream := New(openAIConfig(server), 0).Observe(func(observation domain.ModelAttemptObservation) {
		attempts = append(attempts, observation)
	})
	_, err := collectDeltas(t, stream, context.Background(), []domain.ModelMessage{{Role: "user", Content: "hi"}})
	if err == nil || !errors.Is(err, errRedirectBlocked) {
		t.Fatalf("want redirect error, got %v", err)
	}
	mu.Lock()
	hits := redirectedHits
	mu.Unlock()
	if hits != 0 {
		t.Fatalf("redirect target was requested %d times", hits)
	}
	if len(attempts) != 1 || attempts[0].Error == nil || attempts[0].Status != nil {
		t.Fatalf("redirect attempt observation = %+v", attempts)
	}
}

func TestStreamCancellationIsPropagated(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/event-stream")
		w.WriteHeader(http.StatusOK)
		writeDeltaFrame(t, w, "first")
		if flusher, ok := w.(http.Flusher); ok {
			flusher.Flush()
		}
		select {
		case <-r.Context().Done():
		case <-time.After(5 * time.Second):
		}
	}))
	defer server.Close()
	var deltas []string
	err := New(openAIConfig(server), 0).Stream(ctx, []domain.ModelMessage{{Role: "user", Content: "hi"}}, func(delta string) error {
		deltas = append(deltas, delta)
		cancel()
		return nil
	})
	if !errors.Is(err, context.Canceled) {
		t.Fatalf("want context.Canceled, got %v", err)
	}
	if !reflect.DeepEqual(deltas, []string{"first"}) {
		t.Fatalf("deltas = %q", deltas)
	}
}

func TestProbeOpenAI(t *testing.T) {
	t.Run("success without reasoning", func(t *testing.T) {
		recorder := &upstreamRecorder{}
		server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			recorder.add(readCapturedRequest(t, r))
			w.Header().Set("Content-Type", "text/event-stream")
			writeDeltaFrame(t, w, "   ")
			writeDeltaFrame(t, w, "OK")
			writeDone(w)
		}))
		defer server.Close()
		if err := Probe(context.Background(), openAIConfig(server)); err != nil {
			t.Fatalf("Probe returned error: %v", err)
		}
		requests := recorder.all()
		if len(requests) != 1 {
			t.Fatalf("requests = %d, want 1", len(requests))
		}
		if _, exists := requests[0].Body["reasoning_effort"]; exists {
			t.Errorf("probe must not send reasoning_effort: %v", requests[0].Body)
		}
		if requests[0].Body["stream"] != true {
			t.Errorf("probe stream = %v", requests[0].Body["stream"])
		}
		messages, ok := requests[0].Body["messages"].([]any)
		if !ok || len(messages) != 1 {
			t.Fatalf("probe messages = %v", requests[0].Body["messages"])
		}
		first, ok := messages[0].(map[string]any)
		if !ok || first["role"] != "user" || first["content"] != "Reply with OK only." {
			t.Errorf("probe message = %v", messages[0])
		}
	})

	t.Run("blank text is rejected", func(t *testing.T) {
		server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			w.Header().Set("Content-Type", "text/event-stream")
			writeDeltaFrame(t, w, "   ")
			_, _ = w.Write([]byte("data: {\"choices\":[{\"index\":0,\"delta\":{\"content\":null}}]}\n\n"))
			writeDone(w)
		}))
		defer server.Close()
		err := Probe(context.Background(), openAIConfig(server))
		if err == nil || err.Error() != "Model did not stream text" {
			t.Fatalf("want Model did not stream text, got %v", err)
		}
	})

	t.Run("ECMAScript whitespace decides blank text", func(t *testing.T) {
		// U+0085 is not trimmed by String.prototype.trim, so a lone NEL is text.
		nelServer := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			w.Header().Set("Content-Type", "text/event-stream")
			writeDeltaFrame(t, w, "\u0085")
			writeDone(w)
		}))
		defer nelServer.Close()
		if err := Probe(context.Background(), openAIConfig(nelServer)); err != nil {
			t.Fatalf("a NEL-only delta must count as streamed text: %v", err)
		}

		// U+FEFF, NBSP and the other ECMAScript spaces are trimmed, so a
		// whitespace-only delta stays blank.
		blankServer := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			w.Header().Set("Content-Type", "text/event-stream")
			writeDeltaFrame(t, w, "\uFEFF\u00A0\u3000\u2028")
			writeDone(w)
		}))
		defer blankServer.Close()
		err := Probe(context.Background(), openAIConfig(blankServer))
		if err == nil || err.Error() != "Model did not stream text" {
			t.Fatalf("want Model did not stream text, got %v", err)
		}
	})

	t.Run("response errors are returned", func(t *testing.T) {
		server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			w.Header().Set("Content-Type", "application/json")
			w.WriteHeader(http.StatusUnauthorized)
			_, _ = w.Write([]byte(`{"error":"denied"}`))
		}))
		defer server.Close()
		err := Probe(context.Background(), openAIConfig(server))
		var responseErr *ModelResponseError
		if !errors.As(err, &responseErr) || responseErr.Status != http.StatusUnauthorized {
			t.Fatalf("want *ModelResponseError with status 401, got %T: %v", err, err)
		}
	})
}

func TestTrimJSSpaceMatchesECMAScript(t *testing.T) {
	whitespace := "\u0009\u000A\u000B\u000C\u000D\u0020\u00A0\u1680" +
		"\u2000\u2001\u2002\u2003\u2004\u2005\u2006\u2007\u2008\u2009\u200A" +
		"\u2028\u2029\u202F\u205F\u3000\uFEFF"
	if got := trimJSSpace(whitespace + "value" + whitespace); got != "value" {
		t.Fatalf("trimJSSpace = %q, want value", got)
	}
	for _, retained := range []string{"\u0085", "\u180E", "\u200B"} {
		if got := trimJSSpace(retained); got != retained {
			t.Fatalf("trimJSSpace(%q) = %q, must not trim non-ECMAScript whitespace", retained, got)
		}
	}
}

func TestResponseExcerptUsesJavaScriptTrim(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/plain")
		w.WriteHeader(http.StatusBadGateway)
		_, _ = w.Write([]byte("\u0085body\u0085"))
	}))
	defer server.Close()
	_, err := collectDeltas(t, New(openAIConfig(server), 0), context.Background(), []domain.ModelMessage{{Role: "user", Content: "hi"}})
	var responseErr *ModelResponseError
	if !errors.As(err, &responseErr) {
		t.Fatalf("want *ModelResponseError, got %T: %v", err, err)
	}
	if responseErr.BodyExcerpt != "\u0085body\u0085" {
		t.Fatalf("excerpt = %q, want U+0085 preserved by JavaScript trim", responseErr.BodyExcerpt)
	}
}
