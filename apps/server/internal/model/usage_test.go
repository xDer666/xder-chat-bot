package model

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"reflect"
	"testing"

	"xder-chat-bot/server/internal/domain"
)

// writeUsageFrame 写一帧只带 usage 的收尾帧，形状与 OpenAI 开了 include_usage 之后
// 的最后一张 data 帧一致：choices 是空数组，用量在 usage 里。
func writeUsageFrame(t *testing.T, w http.ResponseWriter, usage map[string]any) {
	t.Helper()
	payload, err := json.Marshal(map[string]any{"choices": []any{}, "usage": usage})
	if err != nil {
		t.Errorf("encode usage frame: %v", err)
		return
	}
	_, _ = w.Write([]byte("data: " + string(payload) + "\n\n"))
}

// requireUsageReporter 取回用量报告。mock 模型和没有实现可选接口的适配器会在这里
// 直接失败，而不是悄悄少一段数字。
func requireUsageReporter(t *testing.T, stream domain.ModelStream) domain.UsageReporter {
	t.Helper()
	reporter, ok := stream.(domain.UsageReporter)
	if !ok {
		t.Fatalf("model stream %T does not report usage", stream)
	}
	return reporter
}

func TestOpenAIRequestsAndReportsUsage(t *testing.T) {
	recorder := &upstreamRecorder{}
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		recorder.add(readCapturedRequest(t, r))
		w.Header().Set("Content-Type", "text/event-stream")
		writeDeltaFrame(t, w, "好")
		writeUsageFrame(t, w, map[string]any{
			"prompt_tokens":        30403,
			"completion_tokens":    12,
			"total_tokens":         30415,
			"prompt_tokens_details": map[string]any{"cached_tokens": 30342},
		})
		writeDone(w)
	}))
	defer server.Close()

	stream := New(openAIConfig(server), 0)
	deltas, err := collectDeltas(t, stream, context.Background(), []domain.ModelMessage{{Role: "user", Content: "hi"}})
	if err != nil {
		t.Fatalf("Stream returned error: %v", err)
	}
	if !reflect.DeepEqual(deltas, []string{"好"}) {
		t.Fatalf("deltas = %q", deltas)
	}
	requests := recorder.all()
	if len(requests) != 1 {
		t.Fatalf("requests = %d, want 1", len(requests))
	}
	// 请求体必须真的要求 usage，否则后面的一切都不存在。
	options, ok := requests[0].Body["stream_options"].(map[string]any)
	if !ok || options["include_usage"] != true {
		t.Fatalf("stream_options = %v", requests[0].Body["stream_options"])
	}

	report := requireUsageReporter(t, stream).UsageReport()
	if report.Rounds != 1 {
		t.Fatalf("usage rounds = %d, want 1", report.Rounds)
	}
	if report.Usage.PromptTokens != 30403 || report.Usage.CompletionTokens != 12 || report.Usage.TotalTokens != 30415 {
		t.Errorf("usage = %+v", report.Usage)
	}
	// 缓存命中数只出现在 prompt_tokens_details 里，读漏了就看不出前缀缓存有没有生效。
	if report.Usage.CachedTokens != 30342 {
		t.Errorf("cachedTokens = %d, want 30342", report.Usage.CachedTokens)
	}
	if report.FirstPromptTokens != 30403 {
		t.Errorf("firstPromptTokens = %d, want 30403", report.FirstPromptTokens)
	}
	if report.StreamOptionsDropped {
		t.Errorf("streamOptionsDropped = true, want false")
	}
}

func TestOpenAIUsageFrameWithoutChoices(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/event-stream")
		writeDeltaFrame(t, w, "ok")
		// 只带 usage、完全没有 choices 的收尾帧，并且用 DeepSeek 那套缓存字段名。
		payload, err := json.Marshal(map[string]any{"usage": map[string]any{
			"prompt_tokens":          120,
			"completion_tokens":      3,
			"total_tokens":           123,
			"prompt_cache_hit_tokens": 118,
		}})
		if err != nil {
			t.Errorf("encode usage frame: %v", err)
			return
		}
		_, _ = w.Write([]byte("data: " + string(payload) + "\n\n"))
		writeDone(w)
	}))
	defer server.Close()

	stream := New(openAIConfig(server), 0)
	deltas, err := collectDeltas(t, stream, context.Background(), []domain.ModelMessage{{Role: "user", Content: "hi"}})
	if err != nil {
		t.Fatalf("Stream returned error: %v", err)
	}
	if !reflect.DeepEqual(deltas, []string{"ok"}) {
		t.Fatalf("deltas = %q", deltas)
	}
	report := requireUsageReporter(t, stream).UsageReport()
	if report.Rounds != 1 || report.Usage.PromptTokens != 120 || report.Usage.TotalTokens != 123 {
		t.Fatalf("usage report = %+v", report)
	}
	if report.Usage.CachedTokens != 118 {
		t.Errorf("cachedTokens = %d, want 118", report.Usage.CachedTokens)
	}
}

func TestOpenAIStreamOptionsDegradeOnce(t *testing.T) {
	recorder := &upstreamRecorder{}
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		request := readCapturedRequest(t, r)
		recorder.add(request)
		if _, exists := request.Body["stream_options"]; exists {
			// provider 不认这个字段：4xx 加一段点名它的错误文本。
			w.Header().Set("Content-Type", "application/json")
			w.WriteHeader(http.StatusBadRequest)
			_, _ = w.Write([]byte(`{"error":{"message":"Unsupported parameter: 'stream_options' is not supported with this model."}}`))
			return
		}
		w.Header().Set("Content-Type", "text/event-stream")
		writeDeltaFrame(t, w, "ok")
		writeDone(w)
	}))
	defer server.Close()

	stream := New(openAIConfig(server), 0)
	if _, err := collectDeltas(t, stream, context.Background(), []domain.ModelMessage{{Role: "user", Content: "hi"}}); err != nil {
		t.Fatalf("Stream returned error: %v", err)
	}
	requests := recorder.all()
	if len(requests) != 2 {
		t.Fatalf("requests = %d, want 2 (one rejected, one retried)", len(requests))
	}
	if _, exists := requests[1].Body["stream_options"]; exists {
		t.Fatalf("retry must not send stream_options: %v", requests[1].Body)
	}
	// reasoning_effort 不该被这次降级连带丢掉：它不是被拒的字段。
	if requests[1].Body["reasoning_effort"] != "low" {
		t.Errorf("retry reasoning_effort = %v", requests[1].Body["reasoning_effort"])
	}
	report := requireUsageReporter(t, stream).UsageReport()
	if !report.StreamOptionsDropped || report.Rounds != 0 {
		t.Fatalf("usage report = %+v", report)
	}
	// 同一个 endpoint 已经记下来了：下一轮生成不必再撞一次 400。
	if _, err := collectDeltas(t, stream, context.Background(), []domain.ModelMessage{{Role: "user", Content: "hi"}}); err != nil {
		t.Fatalf("second Stream returned error: %v", err)
	}
	if got := len(recorder.all()); got != 3 {
		t.Fatalf("requests = %d, want 3 (the second turn skips stream_options)", got)
	}
}
