package api

import (
	"database/sql"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"path/filepath"
	"reflect"
	"strings"
	"sync"
	"testing"
	"time"

	_ "modernc.org/sqlite"

	"xder-chat-bot/server/internal/config"
	"xder-chat-bot/server/internal/domain"
	"xder-chat-bot/server/internal/persona"
)

func TestAppStreamsTypedEventsAndPersistsAcrossRestart(t *testing.T) {
	dataDir := t.TempDir()
	a := startTestApp(t, dataDir, nil)
	status := decodeTestJSON[domain.Status](t, a.api(t, http.MethodGet, "/status", nil, nil))
	if status.Mode != domain.ModelModeMock {
		t.Fatalf("status mode = %q, want mock", status.Mode)
	}
	session := newTestSession(t, a)
	generationID := testUUID(t)
	events := a.startGeneration(t, session.ID, "Hello 🌍", generationID).collect(t)
	// Model text is forwarded while it streams, so the mock echo arrives as
	// several deltas that are only complete when concatenated.
	if len(events) < 4 {
		t.Fatalf("event count = %d, want start, replyMode, delta+, end: %+v", len(events), events)
	}
	if events[0].Type != "start" || events[1].Type != "replyMode" {
		t.Fatalf("leading events = %q, %q, want start, replyMode", events[0].Type, events[1].Type)
	}
	if trailing := events[len(events)-1]; trailing.Type != "end" {
		t.Fatalf("trailing event = %q, want end", trailing.Type)
	}
	first := events[0]
	last := events[len(events)-1]
	if first.User == nil || first.Assistant == nil {
		t.Fatalf("start event missing messages: %+v", first)
	}
	if first.Assistant.ID != generationID || first.Assistant.Content != "" || first.Assistant.Status != domain.MessageStatusStreaming {
		t.Fatalf("start assistant = %+v", *first.Assistant)
	}

	// The mock echoes the last non-system message, which carries the send time prefix.
	wantReply := "Mock response: " + modelUserContent("Hello 🌍", first.User.CreatedAt)
	streamedText := make([]string, 0, len(events))
	for index, event := range events[2 : len(events)-1] {
		if event.Type != "delta" || event.Text == nil {
			t.Fatalf("event[%d] = %+v, want a delta carrying text", index+2, event)
		}
		streamedText = append(streamedText, *event.Text)
	}
	if len(streamedText) < 2 {
		t.Fatalf("delta count = %d, want at least 2 streamed deltas", len(streamedText))
	}
	if joined := strings.Join(streamedText, ""); joined != wantReply {
		t.Fatalf("streamed text = %q, want %q", joined, wantReply)
	}
	if last.Message == nil {
		t.Fatalf("end event missing message: %+v", last)
	}
	if last.Message.ID != generationID || last.Message.Content != wantReply || last.Message.Status != domain.MessageStatusComplete {
		t.Fatalf("end message = %+v", *last.Message)
	}
	if len(last.Messages) != 0 {
		t.Fatalf("single-message end event must omit messages, got %d", len(last.Messages))
	}

	a.close()
	restarted := startTestApp(t, dataDir, nil)
	sessions := decodeTestJSON[[]domain.Session](t, restarted.api(t, http.MethodGet, "/sessions", nil, nil))
	if len(sessions) != 1 || sessions[0].ID != session.ID || sessions[0].Title != "Hello 🌍" {
		t.Fatalf("sessions after restart = %+v", sessions)
	}
	detail := getTestSession(t, restarted, session.ID)
	if len(detail.Messages) != 2 {
		t.Fatalf("persisted message count = %d, want 2", len(detail.Messages))
	}
	if !reflect.DeepEqual(detail.Messages[0], *first.User) {
		t.Fatalf("persisted user = %+v, want %+v", detail.Messages[0], *first.User)
	}
	if !reflect.DeepEqual(detail.Messages[1], *last.Message) {
		t.Fatalf("persisted assistant = %+v, want %+v", detail.Messages[1], *last.Message)
	}
}

func TestAppSplitsReplyAndMergesForHistory(t *testing.T) {
	var mu sync.Mutex
	requests := make([]upstreamChatRequest, 0, 2)
	upstream := newUpstreamServer(t, func(w http.ResponseWriter, r *http.Request) {
		raw, _ := io.ReadAll(r.Body)
		var body upstreamChatRequest
		if err := json.Unmarshal(raw, &body); err != nil {
			t.Errorf("decode upstream request: %v", err)
			return
		}
		mu.Lock()
		requests = append(requests, body)
		count := len(requests)
		mu.Unlock()
		w.Header().Set("Content-Type", "text/event-stream")
		if count == 1 {
			writeUpstreamDelta(w, "在呢||")
			writeUpstreamDelta(w, "刚睡醒，有点想你||")
			writeUpstreamDelta(w, "`a || b` 不会拆||\n```ts\nconst x = a || b;\n```||好的")
		} else {
			writeUpstreamDelta(w, "嗯")
		}
		writeUpstreamDone(w)
	})
	a := startTestApp(t, t.TempDir(), nil)
	applied := a.requestJSON(t, http.MethodPut, "/model-settings", map[string]any{
		"mode":    "openai",
		"baseUrl": upstream.URL + "/v1",
		"model":   "split-model",
	})
	if applied.StatusCode != http.StatusOK {
		body := readTestBody(t, applied)
		t.Fatalf("save model status = %d, body = %s", applied.StatusCode, body)
	}
	_ = readTestBody(t, applied)
	session := newTestSession(t, a)
	events := a.startGeneration(t, session.ID, "今天怎么样", "").collect(t)
	end := events[len(events)-1]
	if end.Type != "end" || end.Message == nil {
		t.Fatalf("missing end event: %+v", end)
	}
	wantBubbles := []string{
		"在呢",
		"刚睡醒，有点想你",
		"`a || b` 不会拆",
		"```ts\nconst x = a || b;\n```",
		"好的",
	}
	if len(end.Messages) != len(wantBubbles) {
		t.Fatalf("bubble count = %d, want %d: %+v", len(end.Messages), len(wantBubbles), end.Messages)
	}
	for index, want := range wantBubbles {
		if end.Messages[index].Content != want {
			t.Fatalf("bubble[%d] = %q, want %q", index, end.Messages[index].Content, want)
		}
	}
	if !reflect.DeepEqual(*end.Message, end.Messages[0]) {
		t.Fatalf("end.message must equal first bubble")
	}
	detail := getTestSession(t, a, session.ID)
	wantRoles := []string{"user", "assistant", "assistant", "assistant", "assistant", "assistant"}
	wantContents := append([]string{"今天怎么样"}, wantBubbles...)
	if len(detail.Messages) != len(wantContents) {
		t.Fatalf("stored messages = %d, want %d", len(detail.Messages), len(wantContents))
	}
	for index := range wantContents {
		if detail.Messages[index].Role != wantRoles[index] || detail.Messages[index].Content != wantContents[index] {
			t.Fatalf("stored[%d] = %+v", index, detail.Messages[index])
		}
	}
	a.startGeneration(t, session.ID, "再说一句", "").collect(t)
	// User messages reach the model with the server-only send time prefix; the
	// stored rows themselves keep the raw text.
	firstUserContent := storedUserContent(t, a, session.ID, "今天怎么样")
	secondUserContent := storedUserContent(t, a, session.ID, "再说一句")
	mu.Lock()
	defer mu.Unlock()
	if len(requests) != 2 {
		t.Fatalf("upstream request count = %d, want 2", len(requests))
	}
	wantHistory := []domain.ModelMessage{
		{Role: "system", Content: persona.CompanionPersona},
		{Role: "user", Content: firstUserContent},
		{Role: "assistant", Content: "在呢\n刚睡醒，有点想你\n`a || b` 不会拆\n```ts\nconst x = a || b;\n```\n好的"},
		{Role: "system", Content: persona.TextMessageGuidance},
		{Role: "user", Content: secondUserContent},
	}
	if !reflect.DeepEqual(requests[1].Messages, wantHistory) {
		t.Fatalf("history messages = %#v, want %#v", requests[1].Messages, wantHistory)
	}
}

func TestAppStopsActiveGenerationAfterFirstDelta(t *testing.T) {
	a := startTestApp(t, t.TempDir(), func(options *Options) {
		options.MockDelay = 500 * time.Millisecond
	})
	session := newTestSession(t, a)
	generationID := testUUID(t)
	stream := a.startGeneration(t, session.ID, "Stop here", generationID)
	start, ok := stream.next(t)
	if !ok || start.Type != "start" || start.User == nil {
		t.Fatalf("first event = %+v, want start", start)
	}
	if modeEvent, ok := stream.next(t); !ok || modeEvent.Type != "replyMode" {
		t.Fatalf("second event = %+v, want replyMode", modeEvent)
	}
	// The mock streams "Mock response: " before the echo, so the first delta is
	// that prefix and the stop below lands while the reply is still arriving.
	streamedText := "Mock response: "
	partial, ok := stream.next(t)
	if !ok || partial.Type != "delta" || partial.Text == nil || *partial.Text != streamedText {
		t.Fatalf("partial event = %+v, want the first streamed delta %q", partial, streamedText)
	}
	stopPath := fmt.Sprintf("/sessions/%s/generations/%s/stop", session.ID, generationID)
	stopped := a.api(t, http.MethodPost, stopPath, nil, nil)
	if stopped.StatusCode != http.StatusOK {
		body := readTestBody(t, stopped)
		t.Fatalf("stop status = %d, body = %s", stopped.StatusCode, body)
	}
	if result := decodeTestJSON[domain.StopResult](t, stopped); !result.Stopping {
		t.Fatal("first stop must report stopping=true")
	}
	end, ok := stream.next(t)
	if !ok || end.Type != "end" || end.Message == nil {
		t.Fatalf("end event = %+v", end)
	}
	if end.Message.ID != generationID || end.Message.Status != domain.MessageStatusStopped || end.Message.Content != streamedText {
		t.Fatalf("stopped message = %+v", *end.Message)
	}
	if _, ok := stream.next(t); ok {
		t.Fatal("stream produced an event after end")
	}
	again := a.api(t, http.MethodPost, stopPath, nil, nil)
	if result := decodeTestJSON[domain.StopResult](t, again); result.Stopping {
		t.Fatal("second stop must report stopping=false")
	}
	detail := getTestSession(t, a, session.ID)
	if len(detail.Messages) != 2 || detail.Messages[1].Role != "assistant" || detail.Messages[1].Status != domain.MessageStatusStopped || detail.Messages[1].Content != streamedText {
		t.Fatalf("persisted messages = %+v", detail.Messages)
	}
}

func TestAppMarksMockDisconnectFailedKeepingFirstDelta(t *testing.T) {
	a := startTestApp(t, t.TempDir(), nil)
	session := newTestSession(t, a)
	events := a.startGeneration(t, session.ID, "/disconnect", "").collect(t)
	wantTypes := []string{"start", "replyMode", "delta", "end"}
	if len(events) != len(wantTypes) {
		t.Fatalf("events = %+v, want %v", events, wantTypes)
	}
	for index, want := range wantTypes {
		if events[index].Type != want {
			t.Fatalf("event[%d] = %q, want %q", index, events[index].Type, want)
		}
	}
	last := events[len(events)-1]
	if last.Message == nil || last.Message.Status != domain.MessageStatusFailed || last.Message.Content != "Mock response: " {
		t.Fatalf("failed end message = %+v", last.Message)
	}
}

func TestAppRetainsPartialOutputWhenClientDisconnects(t *testing.T) {
	a := startTestApp(t, t.TempDir(), func(options *Options) {
		options.MockDelay = 300 * time.Millisecond
	})
	session := newTestSession(t, a)
	stream := a.startGeneration(t, session.ID, "Cancel this", "")
	if event, ok := stream.next(t); !ok || event.Type != "start" {
		t.Fatalf("first event = %+v, want start", event)
	}
	if event, ok := stream.next(t); !ok || event.Type != "replyMode" {
		t.Fatalf("second event = %+v, want replyMode", event)
	}
	if event, ok := stream.next(t); !ok || event.Type != "delta" {
		t.Fatalf("third event = %+v, want delta", event)
	}
	stream.close()

	waitFor(t, 3*time.Second, func() bool {
		detail := getTestSession(t, a, session.ID)
		if len(detail.Messages) < 2 {
			return false
		}
		last := detail.Messages[len(detail.Messages)-1]
		return last.Status == domain.MessageStatusFailed && last.Content == "Mock response: "
	})
	// The row is finalized just before the active map is released; avoid a
	// same-instant race when starting the next turn.
	time.Sleep(30 * time.Millisecond)
	next := a.startGeneration(t, session.ID, "Next", "").collect(t)
	last := next[len(next)-1]
	// The mock echoes the model-facing user content, which carries the send time
	// prefix; the stored row keeps the raw text.
	wantNext := "Mock response: " + storedUserContent(t, a, session.ID, "Next")
	if last.Message == nil || last.Message.Status != domain.MessageStatusComplete || last.Message.Content != wantNext {
		t.Fatalf("next generation end = %+v, want content %q", last, wantNext)
	}
}

func TestAppRecoversInterruptedStreamingRecordsOnStartup(t *testing.T) {
	dataDir := t.TempDir()
	a := startTestApp(t, dataDir, nil)
	session := newTestSession(t, a)
	a.close()

	db, err := sql.Open("sqlite", filepath.Join(dataDir, "chat.sqlite"))
	if err != nil {
		t.Fatalf("open sqlite: %v", err)
	}
	_, err = db.Exec(
		"INSERT INTO messages (id, session_id, role, content, status, created_at) VALUES (?, ?, ?, ?, ?, ?)",
		testUUID(t), session.ID, "assistant", "partial", "streaming", session.UpdatedAt,
	)
	if err != nil {
		_ = db.Close()
		t.Fatalf("insert streaming row: %v", err)
	}
	if err := db.Close(); err != nil {
		t.Fatalf("close sqlite: %v", err)
	}

	restarted := startTestApp(t, dataDir, nil)
	detail := getTestSession(t, restarted, session.ID)
	if len(detail.Messages) != 1 || detail.Messages[0].Role != "assistant" || detail.Messages[0].Content != "partial" || detail.Messages[0].Status != domain.MessageStatusFailed {
		t.Fatalf("recovered messages = %+v", detail.Messages)
	}
}

func TestAppFinalizesActiveGenerationBeforeClosingSQLite(t *testing.T) {
	dataDir := t.TempDir()
	a := startTestApp(t, dataDir, func(options *Options) {
		options.MockDelay = 500 * time.Millisecond
	})
	session := newTestSession(t, a)
	stream := a.startGeneration(t, session.ID, "Shutdown", "")
	start, ok := stream.next(t)
	if !ok || start.Type != "start" || start.User == nil {
		t.Fatalf("first event = %+v, want start", start)
	}
	if event, ok := stream.next(t); !ok || event.Type != "replyMode" {
		t.Fatalf("second event = %+v, want replyMode", event)
	}
	// The mock streams "Mock response: " before the echo, so the first delta is
	// that prefix and the close below lands while the reply is still arriving.
	streamedText := "Mock response: "
	partial, ok := stream.next(t)
	if !ok || partial.Type != "delta" || partial.Text == nil || *partial.Text != streamedText {
		t.Fatalf("partial event = %+v", partial)
	}
	closed := make(chan error, 1)
	go func() { closed <- a.app.Close() }()
	end, ok := stream.next(t)
	if !ok || end.Type != "end" || end.Message == nil {
		t.Fatalf("end after close = %+v", end)
	}
	if end.Message.Status != domain.MessageStatusFailed || end.Message.Content != streamedText {
		t.Fatalf("closed generation message = %+v", *end.Message)
	}
	if _, ok := stream.next(t); ok {
		t.Fatal("stream produced data after end")
	}
	if err := <-closed; err != nil {
		t.Fatalf("Close: %v", err)
	}
	a.close()

	restarted := startTestApp(t, dataDir, nil)
	detail := getTestSession(t, restarted, session.ID)
	if len(detail.Messages) != 2 || detail.Messages[0].Role != "user" {
		t.Fatalf("messages after shutdown = %+v", detail.Messages)
	}
	assistant := detail.Messages[1]
	if assistant.Role != "assistant" || assistant.Content != streamedText || assistant.Status != domain.MessageStatusFailed {
		t.Fatalf("persisted assistant after shutdown = %+v", assistant)
	}
}

func TestAppRejectsMalformedGenerationBodiesWithoutPersisting(t *testing.T) {
	a := startTestApp(t, t.TempDir(), nil)
	session := newTestSession(t, a)
	for _, content := range []any{" ", strings.Repeat("a", domain.MessageLimit+1), 5} {
		response := a.requestJSON(t, http.MethodPost, "/sessions/"+session.ID+"/generations", map[string]any{
			"content":      content,
			"generationId": testUUID(t),
		})
		if response.StatusCode != http.StatusBadRequest {
			body := readTestBody(t, response)
			t.Fatalf("content type %T status = %d, body = %s", content, response.StatusCode, body)
		}
		if message := errorMessage(t, response); message == "" {
			t.Fatalf("content type %T returned an empty error", content)
		}
	}
	detail := getTestSession(t, a, session.ID)
	if len(detail.Messages) != 0 {
		t.Fatalf("malformed generations persisted messages: %+v", detail.Messages)
	}
}

func TestLANEnabledByDefaultAndLoopbackOptOut(t *testing.T) {
	t.Setenv("XDER_LAN", "")
	if !config.ReadLANEnabled() || config.ReadListenHost() != "0.0.0.0" {
		t.Fatal("LAN should default to enabled with listen host 0.0.0.0")
	}
	t.Setenv("XDER_LAN", "0")
	if config.ReadLANEnabled() || config.ReadListenHost() != "127.0.0.1" {
		t.Fatal("XDER_LAN=0 must disable LAN and bind loopback")
	}
	t.Setenv("XDER_LAN", "false")
	if config.ReadLANEnabled() {
		t.Fatal("XDER_LAN=false must disable LAN")
	}
	t.Setenv("XDER_LAN", "1")
	if !config.ReadLANEnabled() {
		t.Fatal("XDER_LAN=1 must enable LAN")
	}
}
