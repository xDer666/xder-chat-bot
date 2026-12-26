package api

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"xder-chat-bot/server/internal/domain"
)

type diagnosticMemory struct {
	recalled string
}

func (m *diagnosticMemory) Enabled() bool { return true }

func (m *diagnosticMemory) Recall(ctx context.Context, sessionID, query string) (string, error) {
	return m.recalled, nil
}

func (m *diagnosticMemory) RecallDetailed(ctx context.Context, sessionID, query string) (domain.MemoryRecallResult, error) {
	return domain.MemoryRecallResult{
		Text:       m.recalled,
		Status:     domain.MemoryRecallHit,
		DurationMs: 0.4,
	}, nil
}

func (m *diagnosticMemory) Remember(turn domain.RememberedTurn) (bool, error) {
	return true, nil
}

func (m *diagnosticMemory) RememberDetailed(turn domain.RememberedTurn) (domain.MemoryWriteResult, error) {
	return domain.MemoryWriteResult{OK: true, Status: "stored", DurationMs: 0.5}, nil
}

func (m *diagnosticMemory) Status(ctx context.Context) domain.MemoryStatus {
	return domain.MemoryStatus{Enabled: true, Available: true, URL: "http://127.0.0.1:4313"}
}

func (m *diagnosticMemory) Shutdown() {}

func readJSONLines(t *testing.T, filename string) []map[string]any {
	t.Helper()
	raw, err := os.ReadFile(filename)
	if err != nil {
		t.Fatalf("read JSONL %s: %v", filename, err)
	}
	records := make([]map[string]any, 0)
	for _, line := range strings.Split(strings.TrimSpace(string(raw)), "\n") {
		if strings.TrimSpace(line) == "" {
			continue
		}
		var record map[string]any
		if err := json.Unmarshal([]byte(line), &record); err != nil {
			t.Fatalf("decode JSONL line %q from %s: %v", line, filename, err)
		}
		records = append(records, record)
	}
	return records
}

func nestedMap(t *testing.T, parent map[string]any, key string) map[string]any {
	t.Helper()
	value, ok := parent[key].(map[string]any)
	if !ok {
		t.Fatalf("field %q is %#v, want object", key, parent[key])
	}
	return value
}

func nestedSlice(t *testing.T, parent map[string]any, key string) []any {
	t.Helper()
	value, ok := parent[key].([]any)
	if !ok {
		t.Fatalf("field %q is %#v, want array", key, parent[key])
	}
	return value
}

func allLogText(t *testing.T, root string) string {
	t.Helper()
	var builder strings.Builder
	err := filepath.WalkDir(root, func(path string, entry os.DirEntry, walkErr error) error {
		if walkErr != nil {
			return walkErr
		}
		if entry.IsDir() || !strings.HasSuffix(entry.Name(), ".jsonl") {
			return nil
		}
		data, err := os.ReadFile(path)
		if err != nil {
			return err
		}
		builder.Write(data)
		builder.WriteByte('\n')
		return nil
	})
	if err != nil {
		t.Fatalf("walk logs under %s: %v", root, err)
	}
	return builder.String()
}

func runtimeLogRecords(t *testing.T, runtimeDir string) []map[string]any {
	t.Helper()
	entries, err := os.ReadDir(runtimeDir)
	if err != nil {
		t.Fatalf("read runtime log directory: %v", err)
	}
	records := make([]map[string]any, 0)
	for _, entry := range entries {
		if entry.IsDir() || !strings.HasSuffix(entry.Name(), ".jsonl") {
			continue
		}
		records = append(records, readJSONLines(t, filepath.Join(runtimeDir, entry.Name()))...)
	}
	return records
}

func TestTurnDiagnosticsRecordRequestMemoryTimingsReceiptAndCompaction(t *testing.T) {
	dataDir := t.TempDir()
	secret := fmt.Sprintf("snapshot-%d", len(t.Name()))
	recalled := strings.Join([]string{"【长期记忆召回】", "- 主人喜欢蓝色", "【记忆结束】"}, "\n")
	upstream := newUpstreamServer(t, func(w http.ResponseWriter, r *http.Request) {
		_, _ = io.Copy(io.Discard, r.Body)
		w.Header().Set("Content-Type", "text/event-stream")
		writeUpstreamDelta(w, "好的")
		writeUpstreamDone(w)
	})
	cfg := openAITestConfig(t, upstream.URL+"/v1", "diag-model", secret)
	memory := &diagnosticMemory{recalled: recalled}
	a := startTestApp(t, dataDir, func(options *Options) {
		options.InitialModel = cfg
		options.Memory = memory
		options.DisableMemory = false
	})
	session := newTestSession(t, a)
	generationID := testUUID(t)
	events := a.startGeneration(t, session.ID, "今天想吃什么", generationID).collect(t)
	end := events[len(events)-1]
	if end.Message == nil || end.Message.Content != "好的" || end.Message.Status != domain.MessageStatusComplete {
		t.Fatalf("generation end = %+v", end)
	}
	if len(events) == 0 || events[0].User == nil {
		t.Fatalf("start event missing the user message: %+v", events)
	}
	// The snapshot records the request as sent, which carries the send time prefix.
	lastUserContent := modelUserContent("今天想吃什么", events[0].User.CreatedAt)
	turnFile := filepath.Join(dataDir, "logs", "turns", time.Now().In(time.Local).Format("2006-01-02"), generationID+".jsonl")
	// Compaction is launched asynchronously after Run returns. Wait until both
	// post-turn journal records exist before closing, so the assertion below does
	// not depend on goroutine scheduling.
	waitFor(t, 3*time.Second, func() bool {
		raw, err := os.ReadFile(turnFile)
		if err != nil {
			return false
		}
		text := string(raw)
		return strings.Contains(text, `"type":"memory_write"`) &&
			strings.Contains(text, `"type":"compaction"`) &&
			strings.Contains(text, `"phase":"finished"`)
	})
	a.close()
	if strings.Contains(allLogText(t, filepath.Join(dataDir, "logs")), secret) {
		t.Fatal("diagnostics logs leaked the API key")
	}

	turnEvents := readJSONLines(t, turnFile)
	types := make(map[string]bool)
	for _, event := range turnEvents {
		if kind, ok := event["type"].(string); ok {
			types[kind] = true
		}
	}
	for _, wanted := range []string{"turn_started", "turn_snapshot", "memory_write", "compaction"} {
		if !types[wanted] {
			t.Fatalf("turn events missing %q: %+v", wanted, types)
		}
	}

	var snapshot map[string]any
	for _, event := range turnEvents {
		if event["type"] == "turn_snapshot" {
			snapshot = event
			break
		}
	}
	if snapshot == nil {
		t.Fatal("missing turn_snapshot")
	}
	if snapshot["status"] != "complete" || snapshot["persisted"] != true || snapshot["voice"] != false {
		t.Fatalf("snapshot core fields = %+v", snapshot)
	}
	model := nestedMap(t, snapshot, "model")
	if model["mode"] != "openai" || model["name"] != "diag-model" || model["hasApiKey"] != true {
		t.Fatalf("snapshot model = %+v", model)
	}
	memoryFields := nestedMap(t, snapshot, "memory")
	if memoryFields["enabled"] != true {
		t.Fatalf("snapshot memory.enabled = %#v", memoryFields["enabled"])
	}
	recall := nestedMap(t, memoryFields, "recall")
	if recall["status"] != "hit" || recall["returnedBlock"] != recalled || recall["returnedChars"] != float64(jsLength(recalled)) {
		t.Fatalf("snapshot memory.recall = %+v", recall)
	}
	injection := nestedMap(t, memoryFields, "injection")
	if injection["budgetTokens"] != float64(2000) ||
		injection["returnedChars"] != float64(jsLength(recalled)) ||
		injection["clippedByClient"] != false ||
		injection["injectedBlock"] != recalled ||
		injection["injectedChars"] != float64(jsLength(recalled)) {
		t.Fatalf("snapshot memory.injection = %+v", injection)
	}
	contextFields := nestedMap(t, snapshot, "context")
	if contextFields["windowTokens"] != float64(100000) ||
		contextFields["summaryBoundary"] != nil ||
		contextFields["summaryApplied"] != nil ||
		contextFields["droppedByEmergencyFit"] != float64(0) {
		t.Fatalf("snapshot context = %+v", contextFields)
	}
	if nestedMap(t, contextFields, "budget")["memoryRecallTokens"] != float64(2000) {
		t.Fatalf("snapshot context.budget = %+v", contextFields["budget"])
	}
	memoryWrite := nestedMap(t, snapshot, "memoryWrite")
	if memoryWrite["status"] != "pending" {
		t.Fatalf("snapshot memoryWrite = %+v", memoryWrite)
	}

	requestFields := nestedMap(t, snapshot, "request")
	messages := nestedSlice(t, requestFields, "messages")
	if len(messages) == 0 {
		t.Fatal("snapshot request.messages is empty")
	}
	foundInjectedMemory := false
	for _, rawMessage := range messages {
		message, ok := rawMessage.(map[string]any)
		if !ok {
			t.Fatalf("request message = %#v", rawMessage)
		}
		if message["role"] == "system" && message["content"] == recalled {
			foundInjectedMemory = true
		}
	}
	if !foundInjectedMemory {
		t.Fatalf("request messages missing injected memory block: %+v", messages)
	}
	lastMessage, ok := messages[len(messages)-1].(map[string]any)
	if !ok || lastMessage["role"] != "user" || lastMessage["content"] != lastUserContent {
		t.Fatalf("last request message = %#v", messages[len(messages)-1])
	}

	upstreamFields := nestedMap(t, snapshot, "upstream")
	attempts := nestedSlice(t, upstreamFields, "attempts")
	if len(attempts) != 1 {
		t.Fatalf("upstream attempts = %#v, want 1", attempts)
	}
	attempt, ok := attempts[0].(map[string]any)
	if !ok {
		t.Fatalf("upstream attempt = %#v", attempts[0])
	}
	if attempt["kind"] != "upstream_attempt" ||
		attempt["attempt"] != float64(1) ||
		attempt["reasoningEffort"] != "low" ||
		attempt["status"] != float64(200) ||
		attempt["ok"] != true ||
		attempt["mediaType"] != "text/event-stream" {
		t.Fatalf("upstream attempt = %+v", attempt)
	}
	output := nestedMap(t, snapshot, "output")
	if value, exists := output["firstTokenDurationMs"]; !exists || value == nil {
		t.Fatalf("firstTokenDurationMs = %#v", value)
	}
	ids := nestedSlice(t, output, "assistantMessageIds")
	if len(ids) != 1 || ids[0] != generationID {
		t.Fatalf("assistantMessageIds = %#v, want [%s]", ids, generationID)
	}
	requestID, ok := snapshot["requestId"].(string)
	if !ok || requestID == "" {
		t.Fatalf("snapshot requestId = %#v", snapshot["requestId"])
	}

	foundWriteReceipt := false
	foundCompaction := false
	for _, event := range turnEvents {
		if event["type"] == "memory_write" {
			if event["generationId"] != generationID || event["ok"] != true || event["status"] != "stored" {
				t.Fatalf("memory_write event = %+v", event)
			}
			foundWriteReceipt = true
			continue
		}
		if event["type"] == "compaction" && event["phase"] == "finished" {
			if event["generationId"] != generationID ||
				event["changed"] != false ||
				event["reason"] != "below-threshold" ||
				event["passes"] != float64(0) ||
				event["boundary"] != nil {
				t.Fatalf("compaction finished event = %+v", event)
			}
			foundCompaction = true
		}
	}
	if !foundWriteReceipt {
		t.Fatal("missing memory_write receipt")
	}
	if !foundCompaction {
		t.Fatal("missing compaction finished event")
	}

	runtimeRecords := runtimeLogRecords(t, filepath.Join(dataDir, "logs", "runtime"))
	foundGenerationFinished := false
	foundHTTPRequest := false
	for _, record := range runtimeRecords {
		if record["event"] == "generation.finished" && record["generationId"] == generationID {
			if record["sessionId"] != session.ID ||
				record["requestId"] != requestID ||
				record["status"] != "complete" ||
				record["memoryRecallStatus"] != "hit" {
				t.Fatalf("generation.finished record = %+v", record)
			}
			foundGenerationFinished = true
		}
		if record["event"] == "http.request" && record["statusCode"] == float64(200) {
			foundHTTPRequest = true
		}
	}
	if !foundGenerationFinished {
		t.Fatal("runtime log missing generation.finished for the turn")
	}
	if !foundHTTPRequest {
		t.Fatal("runtime log missing http.request status 200")
	}
}

func TestTurnDiagnosticsRecordRetriesAndRedactedUpstreamError(t *testing.T) {
	dataDir := t.TempDir()
	secret := fmt.Sprintf("retry-%d", len(t.Name()))
	var count atomic.Int32
	upstream := newUpstreamServer(t, func(w http.ResponseWriter, r *http.Request) {
		_, _ = io.Copy(io.Discard, r.Body)
		number := count.Add(1)
		if number == 1 {
			w.Header().Set("Content-Type", "application/json")
			w.WriteHeader(http.StatusBadRequest)
			_, _ = io.WriteString(w, `{"error":{"message":"reasoning_effort unsupported"}}`)
			return
		}
		if number == 2 {
			w.Header().Set("Content-Type", "text/plain")
			w.WriteHeader(http.StatusServiceUnavailable)
			_, _ = io.WriteString(w, "upstream failed for key "+secret)
			return
		}
		w.Header().Set("Content-Type", "text/event-stream")
		writeUpstreamDelta(w, "不应到达")
		writeUpstreamDone(w)
	})
	cfg := openAITestConfig(t, upstream.URL+"/v1", "retry-model", secret)
	a := startTestApp(t, dataDir, func(options *Options) {
		options.InitialModel = cfg
		options.DisableMemory = true
	})
	session := newTestSession(t, a)
	generationID := testUUID(t)
	events := a.startGeneration(t, session.ID, "测试失败", generationID).collect(t)
	if end := events[len(events)-1]; end.Message == nil || end.Message.Status != domain.MessageStatusFailed {
		t.Fatalf("failed generation end = %+v", end)
	}
	a.close()
	allLogs := allLogText(t, filepath.Join(dataDir, "logs"))
	if strings.Contains(allLogs, secret) {
		t.Fatal("diagnostics logs leaked the API key or upstream body")
	}

	turnFile := filepath.Join(dataDir, "logs", "turns", time.Now().In(time.Local).Format("2006-01-02"), generationID+".jsonl")
	turnEvents := readJSONLines(t, turnFile)
	var snapshot map[string]any
	for _, event := range turnEvents {
		if event["type"] == "turn_snapshot" {
			snapshot = event
			break
		}
	}
	if snapshot == nil {
		t.Fatal("missing turn_snapshot")
	}
	if snapshot["status"] != "failed" || snapshot["persisted"] != true {
		t.Fatalf("failed snapshot = %+v", snapshot)
	}
	memoryFields := nestedMap(t, snapshot, "memory")
	if memoryFields["enabled"] != false || nestedMap(t, memoryFields, "recall")["status"] != "disabled" {
		t.Fatalf("failed snapshot memory = %+v", memoryFields)
	}
	memoryWrite := nestedMap(t, snapshot, "memoryWrite")
	if memoryWrite["status"] != "skipped" || memoryWrite["reason"] != "generation-not-complete" {
		t.Fatalf("failed snapshot memoryWrite = %+v", memoryWrite)
	}
	errorFields := nestedMap(t, snapshot, "error")
	if errorFields["name"] != "ModelResponseError" ||
		errorFields["message"] != "Model did not return an SSE response" ||
		errorFields["status"] != float64(503) ||
		errorFields["mediaType"] != "text/plain" ||
		errorFields["bodyExcerpt"] != "upstream failed for key [REDACTED]" {
		t.Fatalf("failed snapshot error = %+v", errorFields)
	}
	attempts := nestedSlice(t, nestedMap(t, snapshot, "upstream"), "attempts")
	if len(attempts) != 2 {
		t.Fatalf("attempt count = %d, want 2: %#v", len(attempts), attempts)
	}
	firstAttempt, ok := attempts[0].(map[string]any)
	if !ok {
		t.Fatalf("first attempt = %#v", attempts[0])
	}
	if firstAttempt["attempt"] != float64(1) ||
		firstAttempt["reasoningEffort"] != "low" ||
		firstAttempt["status"] != float64(400) ||
		firstAttempt["ok"] != false {
		t.Fatalf("first attempt = %+v", firstAttempt)
	}
	secondAttempt, ok := attempts[1].(map[string]any)
	if !ok {
		t.Fatalf("second attempt = %#v", attempts[1])
	}
	if secondAttempt["attempt"] != float64(2) ||
		secondAttempt["status"] != float64(503) ||
		secondAttempt["ok"] != false {
		t.Fatalf("second attempt = %+v", secondAttempt)
	}
	if effort, exists := secondAttempt["reasoningEffort"]; !exists || effort != nil {
		t.Fatalf("second attempt reasoningEffort = %#v (present=%v), want null", effort, exists)
	}
	if count.Load() != 2 {
		t.Fatalf("upstream requests = %d, want 2", count.Load())
	}
	if !strings.Contains(allLogs, "model.upstream_attempt") {
		t.Fatal("runtime logs missing model.upstream_attempt")
	}
}

func TestClosingAPIStillLogsRejected503Request(t *testing.T) {
	dataDir := t.TempDir()
	a := startTestApp(t, dataDir, nil)
	if err := a.app.Close(); err != nil {
		t.Fatalf("Close: %v", err)
	}
	response := a.api(t, http.MethodGet, "/status", nil, nil)
	body := readTestBody(t, response)
	if response.StatusCode != http.StatusServiceUnavailable {
		t.Fatalf("closed API status = %d, body = %s", response.StatusCode, body)
	}
	var problem domain.ErrorResponse
	if err := json.Unmarshal(body, &problem); err != nil || problem.Error != "Server is shutting down" {
		t.Fatalf("closed API error = %s (decode err %v)", body, err)
	}
	a.close()

	found := false
	for _, record := range runtimeLogRecords(t, filepath.Join(dataDir, "logs", "runtime")) {
		if record["event"] == "http.request" &&
			record["method"] == http.MethodGet &&
			record["path"] == "/api/v1/status" &&
			record["statusCode"] == float64(http.StatusServiceUnavailable) {
			found = true
			break
		}
	}
	if !found {
		t.Fatal("closing-time 503 request was not recorded by http.request diagnostics")
	}
}
