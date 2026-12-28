package chat

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"xder-chat-bot/server/internal/contextwin"
	"xder-chat-bot/server/internal/diagnostics"
	"xder-chat-bot/server/internal/domain"
	"xder-chat-bot/server/internal/persona"
)

func readJSONLines(t *testing.T, path string) []map[string]any {
	t.Helper()
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("read %s: %v", path, err)
	}
	var records []map[string]any
	for _, line := range strings.Split(strings.TrimSpace(string(data)), "\n") {
		if strings.TrimSpace(line) == "" {
			continue
		}
		var record map[string]any
		if err := json.Unmarshal([]byte(line), &record); err != nil {
			t.Fatalf("decode %s line %q: %v", path, line, err)
		}
		records = append(records, record)
	}
	return records
}

func asMap(t *testing.T, value any, label string) map[string]any {
	t.Helper()
	object, ok := value.(map[string]any)
	if !ok {
		t.Fatalf("%s = %#v, want an object", label, value)
	}
	return object
}

func asList(t *testing.T, value any, label string) []any {
	t.Helper()
	list, ok := value.([]any)
	if !ok {
		t.Fatalf("%s = %#v, want an array", label, value)
	}
	return list
}

func TestRunWritesTurnDiagnostics(t *testing.T) {
	// Pin the zone so the server-only send time prefix stays a literal below.
	previousLocal := time.Local
	time.Local = time.FixedZone("UTC+8", 8*60*60)
	defer func() { time.Local = previousLocal }()

	dataDir := t.TempDir()
	diag := diagnostics.New(dataDir)
	store := newFakeStore()
	store.addSession("session-a")
	recalled := "【长期记忆召回】\n- 主人喜欢蓝色\n【记忆结束】"
	mem := &fakeMemory{
		enabled:        true,
		recallResult:   domain.MemoryRecallResult{Text: recalled, Status: domain.MemoryRecallHit, DurationMs: 3.5},
		rememberResult: domain.MemoryWriteResult{OK: true, Status: "stored", DurationMs: 4.5, ContentHash: "hash-1"},
	}
	generations := newTestGenerations(store, nil, mem, nil, diag)
	model := newFakeModel(func(state *fakeModelState, ctx context.Context, messages []domain.ModelMessage, emit func(string) error) error {
		state.notify(domain.ModelAttemptObservation{
			Kind:            "upstream_attempt",
			Attempt:         1,
			ReasoningEffort: testStringPtr("low"),
			DurationMs:      1.25,
			Status:          testIntPtr(200),
			OK:              testBoolPtr(true),
			MediaType:       testStringPtr("text/event-stream"),
			HasBody:         testBoolPtr(true),
		})
		return emit("好的")
	})
	prepared, err := generations.Prepare("session-a", domain.GenerationRequest{Content: "今天想吃什么", GenerationID: "gen-diag"}, model, "diag-model", domain.GenerationDiagnosticContext{
		RequestID: "req-1",
		Model: domain.DiagnosticModelInfo{
			Mode:      "openai",
			Name:      "diag-model",
			BaseURL:   "https://example.invalid/v1/",
			HasAPIKey: testBoolPtr(true),
		},
	})
	if err != nil {
		t.Fatalf("Prepare returned error: %v", err)
	}
	if _, err := prepared.Run(func(domain.ChatEvent) error { return nil }); err != nil {
		t.Fatalf("Run returned error: %v", err)
	}
	// Shutdown waits for the memory write report, so the journal is complete.
	generations.Shutdown()

	journalMatches, err := filepath.Glob(filepath.Join(dataDir, "logs", "turns", "*", "gen-diag.jsonl"))
	if err != nil || len(journalMatches) != 1 {
		t.Fatalf("turn journal matches = %v (err=%v)", journalMatches, err)
	}
	records := readJSONLines(t, journalMatches[0])
	byType := make(map[string]map[string]any)
	types := make([]string, 0, len(records))
	for _, record := range records {
		kind, _ := record["type"].(string)
		types = append(types, kind)
		if _, exists := byType[kind]; !exists {
			byType[kind] = record
		}
	}
	for _, wantType := range []string{"turn_started", "turn_snapshot", "memory_write"} {
		if _, ok := byType[wantType]; !ok {
			t.Fatalf("missing %s in journal types %v", wantType, types)
		}
	}

	turnStarted := byType["turn_started"]
	if turnStarted["generationId"] != "gen-diag" || turnStarted["sessionId"] != "session-a" || turnStarted["requestId"] != "req-1" {
		t.Errorf("turn_started identity = %v", turnStarted)
	}
	if turnStarted["voice"] != false || turnStarted["memoryEnabled"] != true {
		t.Errorf("turn_started flags = %v", turnStarted)
	}
	if turnStarted["userMessageId"] != "user-gen-diag" || turnStarted["assistantMessageId"] != "gen-diag" || turnStarted["userChars"] != float64(6) {
		t.Errorf("turn_started message fields = %v", turnStarted)
	}
	startedModel := asMap(t, turnStarted["model"], "turn_started.model")
	if startedModel["mode"] != "openai" || startedModel["name"] != "diag-model" || startedModel["hasApiKey"] != true || startedModel["baseUrl"] != "https://example.invalid/v1/" {
		t.Errorf("turn_started.model = %v", startedModel)
	}

	snapshot := byType["turn_snapshot"]
	if snapshot["status"] != "complete" || snapshot["persisted"] != true || snapshot["voice"] != false || snapshot["requestId"] != "req-1" {
		t.Errorf("snapshot flags = %v", snapshot)
	}
	if snapshot["stopReason"] != nil || snapshot["error"] != nil {
		t.Errorf("snapshot stopReason/error = %v/%v", snapshot["stopReason"], snapshot["error"])
	}
	if _, ok := snapshot["startedAt"].(string); !ok {
		t.Errorf("snapshot startedAt = %v", snapshot["startedAt"])
	}
	if _, ok := snapshot["completedAt"].(string); !ok {
		t.Errorf("snapshot completedAt = %v", snapshot["completedAt"])
	}
	if snapshot["durationMs"] == nil {
		t.Errorf("snapshot durationMs is nil")
	}
	snapshotModel := asMap(t, snapshot["model"], "snapshot.model")
	if snapshotModel["mode"] != "openai" || snapshotModel["name"] != "diag-model" {
		t.Errorf("snapshot.model = %v", snapshotModel)
	}

	memoryFields := asMap(t, snapshot["memory"], "snapshot.memory")
	if memoryFields["enabled"] != true || memoryFields["query"] != "今天想吃什么" || memoryFields["scopeTag"] != "xder:session:session-a" {
		t.Errorf("snapshot.memory = %v", memoryFields)
	}
	recall := asMap(t, memoryFields["recall"], "snapshot.memory.recall")
	if recall["status"] != "hit" || recall["returnedBlock"] != recalled {
		t.Errorf("snapshot.memory.recall = %v", recall)
	}
	if recall["returnedChars"] != float64(utf16Len(recalled)) || recall["returnedTokens"] != float64(contextwin.EstimateTokens(recalled)) {
		t.Errorf("snapshot.memory.recall counts = %v", recall)
	}
	for _, absent := range []string{"httpStatus", "error"} {
		if _, exists := recall[absent]; exists {
			t.Errorf("snapshot.memory.recall unexpectedly contains %s: %v", absent, recall)
		}
	}
	if recall["serviceTruncation"] != nil {
		t.Errorf("snapshot.memory.recall.serviceTruncation = %v", recall["serviceTruncation"])
	}
	injection := asMap(t, memoryFields["injection"], "snapshot.memory.injection")
	if injection["budgetTokens"] != float64(2000) || injection["clippedByClient"] != false || injection["injectedBlock"] != recalled {
		t.Errorf("snapshot.memory.injection = %v", injection)
	}
	if injection["injectedChars"] != float64(utf16Len(recalled)) || injection["injectedTokens"] != float64(contextwin.EstimateTokens(recalled)) {
		t.Errorf("snapshot.memory.injection counts = %v", injection)
	}

	contextFields := asMap(t, snapshot["context"], "snapshot.context")
	if contextFields["windowTokens"] != float64(100000) || contextFields["summaryBoundary"] != nil || contextFields["summaryApplied"] != nil || contextFields["droppedByEmergencyFit"] != float64(0) {
		t.Errorf("snapshot.context = %v", contextFields)
	}
	budget := asMap(t, contextFields["budget"], "snapshot.context.budget")
	if budget["windowTokens"] != float64(100000) || budget["outputReserveTokens"] != float64(8000) || budget["inputHardLimitTokens"] != float64(92000) || budget["memoryRecallTokens"] != float64(2000) || budget["chunkTokens"] != float64(15000) {
		t.Errorf("snapshot.context.budget = %v", budget)
	}
	for _, key := range []string{"triggerTokens", "targetTokens", "recentRawTokens", "summaryTokens"} {
		if _, exists := budget[key]; !exists {
			t.Errorf("snapshot.context.budget is missing %s: %v", key, budget)
		}
	}
	counts := asMap(t, contextFields["messageCounts"], "snapshot.context.messageCounts")
	if counts["total"] != float64(4) || counts["system"] != float64(3) || counts["user"] != float64(1) || counts["assistant"] != float64(0) {
		t.Errorf("snapshot.context.messageCounts = %v", counts)
	}

	requestFields := asMap(t, snapshot["request"], "snapshot.request")
	requestMessages := asList(t, requestFields["messages"], "snapshot.request.messages")
	if len(requestMessages) != 5 {
		t.Fatalf("snapshot.request.messages = %v", requestMessages)
	}
	if asMap(t, requestMessages[0], "request.messages[0]")["role"] != "system" || asMap(t, requestMessages[0], "request.messages[0]")["content"] != persona.CompanionPersona {
		t.Errorf("request.messages[0] = %v", requestMessages[0])
	}
	// 记忆召回排在 guidance 之前、历史之后：每轮都变的内容不能紧贴人格块，否则会
	// 切断 upstream 的 prompt 前缀缓存。
	if asMap(t, requestMessages[1], "request.messages[1]")["content"] != recalled {
		t.Errorf("request.messages[1] = %v", requestMessages[1])
	}
	// 时间锚点每轮都变，和记忆一起排在 guidance 之前、当前用户消息之外。
	if content, _ := asMap(t, requestMessages[2], "request.messages[2]")["content"].(string); !strings.HasPrefix(content, "[现在 ") {
		t.Errorf("request.messages[2] = %v", requestMessages[2])
	}
	if asMap(t, requestMessages[3], "request.messages[3]")["content"] != persona.TextMessageGuidance {
		t.Errorf("request.messages[3] = %v", requestMessages[3])
	}
	lastRequest := asMap(t, requestMessages[4], "request.messages[4]")
	if lastRequest["role"] != "user" || lastRequest["content"] != "今天想吃什么" {
		t.Errorf("request.messages[4] = %v", lastRequest)
	}

	upstream := asMap(t, snapshot["upstream"], "snapshot.upstream")
	attempts := asList(t, upstream["attempts"], "snapshot.upstream.attempts")
	if len(attempts) != 1 {
		t.Fatalf("snapshot.upstream.attempts = %v", attempts)
	}
	attempt := asMap(t, attempts[0], "attempt")
	if attempt["kind"] != "upstream_attempt" || attempt["attempt"] != float64(1) || attempt["reasoningEffort"] != "low" || attempt["status"] != float64(200) || attempt["ok"] != true || attempt["mediaType"] != "text/event-stream" || attempt["hasBody"] != true {
		t.Errorf("snapshot.upstream.attempts[0] = %v", attempt)
	}

	output := asMap(t, snapshot["output"], "snapshot.output")
	if output["chunkCount"] != float64(1) || output["rawChars"] != float64(2) || output["storedChars"] != float64(2) {
		t.Errorf("snapshot.output = %v", output)
	}
	if output["firstTokenDurationMs"] == nil || output["modelDurationMs"] == nil {
		t.Errorf("snapshot.output timings = %v", output)
	}
	ids := asList(t, output["assistantMessageIds"], "snapshot.output.assistantMessageIds")
	if len(ids) != 1 || ids[0] != "gen-diag" {
		t.Errorf("snapshot.output.assistantMessageIds = %v", ids)
	}
	memoryWrite := asMap(t, snapshot["memoryWrite"], "snapshot.memoryWrite")
	if memoryWrite["status"] != "pending" {
		t.Errorf("snapshot.memoryWrite = %v", memoryWrite)
	}

	writeRecord := byType["memory_write"]
	if writeRecord["generationId"] != "gen-diag" || writeRecord["sessionId"] != "session-a" || writeRecord["ok"] != true || writeRecord["status"] != "stored" || writeRecord["contentHash"] != "hash-1" || writeRecord["durationMs"] != float64(4.5) {
		t.Errorf("memory_write record = %v", writeRecord)
	}

	runtimeMatches, err := filepath.Glob(filepath.Join(dataDir, "logs", "runtime", "*.jsonl"))
	if err != nil || len(runtimeMatches) == 0 {
		t.Fatalf("runtime log matches = %v (err=%v)", runtimeMatches, err)
	}
	byEvent := make(map[string]map[string]any)
	eventNames := make([]string, 0)
	for _, path := range runtimeMatches {
		for _, record := range readJSONLines(t, path) {
			name, _ := record["event"].(string)
			eventNames = append(eventNames, name)
			byEvent[name] = record
		}
	}
	for _, wantEvent := range []string{"generation.started", "memory.recall", "model.upstream_attempt", "generation.finished", "memory.write"} {
		if _, ok := byEvent[wantEvent]; !ok {
			t.Errorf("missing runtime event %s in %v", wantEvent, eventNames)
		}
	}
	finishedEvent := byEvent["generation.finished"]
	if finishedEvent["generationId"] != "gen-diag" || finishedEvent["sessionId"] != "session-a" || finishedEvent["requestId"] != "req-1" || finishedEvent["status"] != "complete" || finishedEvent["persisted"] != true || finishedEvent["memoryRecallStatus"] != "hit" || finishedEvent["memoryInjected"] != true || finishedEvent["chunkCount"] != float64(1) || finishedEvent["voice"] != false {
		t.Errorf("generation.finished event = %v", finishedEvent)
	}
	if finishedEvent["firstTokenDurationMs"] == nil {
		t.Errorf("generation.finished firstTokenDurationMs is nil")
	}
	if _, exists := finishedEvent["error"]; exists {
		t.Errorf("generation.finished unexpectedly contains error: %v", finishedEvent)
	}
	recallEvent := byEvent["memory.recall"]
	if recallEvent["generationId"] != "gen-diag" || recallEvent["sessionId"] != "session-a" || recallEvent["status"] != "hit" || recallEvent["returnedChars"] != float64(utf16Len(recalled)) {
		t.Errorf("memory.recall event = %v", recallEvent)
	}
	attemptEvent := byEvent["model.upstream_attempt"]
	if attemptEvent["generationId"] != "gen-diag" || attemptEvent["sessionId"] != "session-a" || attemptEvent["attempt"] != float64(1) || attemptEvent["reasoningEffort"] != "low" || attemptEvent["ok"] != true {
		t.Errorf("model.upstream_attempt event = %v", attemptEvent)
	}
	memoryWriteEvent := byEvent["memory.write"]
	if memoryWriteEvent["generationId"] != "gen-diag" || memoryWriteEvent["ok"] != true || memoryWriteEvent["status"] != "stored" {
		t.Errorf("memory.write event = %v", memoryWriteEvent)
	}
	startedEvent := byEvent["generation.started"]
	if startedEvent["generationId"] != "gen-diag" || startedEvent["requestId"] != "req-1" || startedEvent["voice"] != false {
		t.Errorf("generation.started event = %v", startedEvent)
	}
}
