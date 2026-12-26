package api

import (
	"bufio"
	"encoding/json"
	"fmt"
	"io"
	"net"
	"net/http"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"xder-chat-bot/server/internal/domain"
)

func startFloodUpstream(t *testing.T, written *atomic.Int64) string {
	t.Helper()
	frame := upstreamDelta(strings.Repeat("x", 8192))
	upstream := newUpstreamServer(t, func(w http.ResponseWriter, r *http.Request) {
		_, _ = io.Copy(io.Discard, r.Body)
		w.Header().Set("Content-Type", "text/event-stream")
		for index := 0; index < 4096; index++ {
			if r.Context().Err() != nil {
				return
			}
			if _, err := io.WriteString(w, frame); err != nil {
				return
			}
			flushHTTP(w)
			written.Add(int64(len(frame)))
		}
		writeUpstreamDone(w)
	})
	return upstream.URL
}

func openSlowGenerationClient(t *testing.T, a *testApp, sessionID, generationID string) net.Conn {
	t.Helper()
	hostPort := strings.TrimPrefix(a.http.URL, "http://")
	conn, err := net.DialTimeout("tcp", hostPort, 2*time.Second)
	if err != nil {
		t.Fatalf("dial slow client: %v", err)
	}
	if tcp, ok := conn.(*net.TCPConn); ok {
		_ = tcp.SetReadBuffer(1024)
	}
	payload := fmt.Sprintf(`{"content":"slow reader","generationId":"%s"}`, generationID)
	rawRequest := fmt.Sprintf(
		"POST /api/v1/sessions/%s/generations HTTP/1.1\r\nHost: %s\r\nContent-Type: application/json\r\nContent-Length: %d\r\nConnection: close\r\n\r\n%s",
		sessionID, hostPort, len(payload), payload,
	)
	if _, err := io.WriteString(conn, rawRequest); err != nil {
		_ = conn.Close()
		t.Fatalf("write slow generation request: %v", err)
	}
	reader := bufio.NewReaderSize(conn, 1024)
	statusLine, err := reader.ReadString('\n')
	if err != nil {
		_ = conn.Close()
		t.Fatalf("read slow response status: %v", err)
	}
	if !strings.Contains(statusLine, " 200 ") {
		_ = conn.Close()
		t.Fatalf("slow generation response status = %q", strings.TrimSpace(statusLine))
	}
	for {
		line, err := reader.ReadString('\n')
		if err != nil {
			_ = conn.Close()
			t.Fatalf("read slow response header: %v", err)
		}
		if line == "\r\n" || line == "\n" {
			break
		}
	}
	// Consume the start event, then stop reading so the server's response
	// writes fill the TCP send/receive buffers and block.
	for {
		line, err := reader.ReadString('\n')
		if err != nil {
			_ = conn.Close()
			t.Fatalf("read slow response start event: %v", err)
		}
		if line == "\r\n" || line == "\n" {
			break
		}
	}
	return conn
}

func waitForBackpressure(t *testing.T, written *atomic.Int64) {
	t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	last := int64(-1)
	stableSince := time.Time{}
	for time.Now().Before(deadline) {
		current := written.Load()
		if current >= 8*1024 && current == last {
			if stableSince.IsZero() {
				stableSince = time.Now()
			}
			if time.Since(stableSince) >= 100*time.Millisecond {
				return
			}
		} else {
			last = current
			stableSince = time.Time{}
		}
		time.Sleep(5 * time.Millisecond)
	}
	t.Fatalf("upstream did not block on slow client (written=%d)", written.Load())
}

type slowStopOutcome struct {
	status   int
	stopping bool
	err      error
}

func TestStopInterruptsBlockedSSEWriteForSlowClient(t *testing.T) {
	var written atomic.Int64
	upstreamURL := startFloodUpstream(t, &written)
	cfg := openAITestConfig(t, upstreamURL+"/v1", "slow-model", "")
	a := startTestApp(t, t.TempDir(), func(options *Options) {
		options.InitialModel = cfg
	})
	session := newTestSession(t, a)
	generationID := testUUID(t)
	conn := openSlowGenerationClient(t, a, session.ID, generationID)
	defer conn.Close()
	waitForBackpressure(t, &written)

	request, err := http.NewRequest(
		http.MethodPost,
		a.baseURL+"/sessions/"+session.ID+"/generations/"+generationID+"/stop",
		nil,
	)
	if err != nil {
		t.Fatalf("new stop request: %v", err)
	}
	outcomes := make(chan slowStopOutcome, 1)
	go func() {
		response, requestErr := http.DefaultClient.Do(request)
		if requestErr != nil {
			outcomes <- slowStopOutcome{err: requestErr}
			return
		}
		body, readErr := io.ReadAll(response.Body)
		_ = response.Body.Close()
		if readErr != nil {
			outcomes <- slowStopOutcome{err: readErr}
			return
		}
		var result domain.StopResult
		parseErr := json.Unmarshal(body, &result)
		outcomes <- slowStopOutcome{status: response.StatusCode, stopping: result.Stopping, err: parseErr}
	}()
	select {
	case outcome := <-outcomes:
		if outcome.err != nil || outcome.status != http.StatusOK || !outcome.stopping {
			t.Fatalf("stop outcome = %+v, want stopping=true", outcome)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("POST stop hung while an SSE write was blocked by a slow client")
	}

	waitFor(t, 3*time.Second, func() bool {
		detail := getTestSession(t, a, session.ID)
		if len(detail.Messages) < 2 {
			return false
		}
		last := detail.Messages[len(detail.Messages)-1]
		return last.Status == domain.MessageStatusStopped || last.Status == domain.MessageStatusFailed
	})
	// The primary row is finalized just before active is released.
	time.Sleep(30 * time.Millisecond)

	switched := a.requestJSON(t, http.MethodPut, "/model-settings", map[string]any{"mode": "mock"})
	if switched.StatusCode != http.StatusOK {
		body := readTestBody(t, switched)
		t.Fatalf("switch to mock status = %d, body = %s", switched.StatusCode, body)
	}
	_ = readTestBody(t, switched)
	next := a.startGeneration(t, session.ID, "Next", "").collect(t)
	if last := next[len(next)-1]; last.Message == nil || last.Message.Status != domain.MessageStatusComplete {
		t.Fatalf("generation after slow stop = %+v", last)
	}
}

func readTurnSnapshot(t *testing.T, dataDir, generationID string) map[string]any {
	t.Helper()
	turnFile := filepath.Join(
		dataDir,
		"logs", "turns",
		time.Now().In(time.Local).Format("2006-01-02"),
		generationID+".jsonl",
	)
	for _, event := range readJSONLines(t, turnFile) {
		if event["type"] == "turn_snapshot" {
			return event
		}
	}
	t.Fatalf("turn journal %s has no turn_snapshot", turnFile)
	return nil
}

func assertCancelledTurnSnapshot(t *testing.T, dataDir, generationID, reason string) {
	t.Helper()
	snapshot := readTurnSnapshot(t, dataDir, generationID)
	if snapshot["status"] != "failed" || snapshot["persisted"] != true {
		t.Fatalf("cancelled snapshot flags = %+v, want failed/persisted", snapshot)
	}
	if snapshot["stopReason"] != reason {
		t.Fatalf("snapshot stopReason = %#v, want %q", snapshot["stopReason"], reason)
	}
	errorFields, ok := snapshot["error"].(map[string]any)
	if !ok {
		t.Fatalf("snapshot error = %#v, want structured error", snapshot["error"])
	}
	if message, ok := errorFields["message"].(string); !ok || message == "" {
		t.Fatalf("snapshot error message = %#v", errorFields["message"])
	}
}

func TestDisconnectInterruptsBlockedSSEWriteForSlowClient(t *testing.T) {
	dataDir := t.TempDir()
	var written atomic.Int64
	upstreamURL := startFloodUpstream(t, &written)
	cfg := openAITestConfig(t, upstreamURL+"/v1", "slow-model", "")
	a := startTestApp(t, dataDir, func(options *Options) {
		options.InitialModel = cfg
	})
	session := newTestSession(t, a)
	generationID := testUUID(t)
	conn := openSlowGenerationClient(t, a, session.ID, generationID)
	defer conn.Close()
	waitForBackpressure(t, &written)

	if err := conn.Close(); err != nil {
		t.Fatalf("close slow client: %v", err)
	}
	waitFor(t, 4*time.Second, func() bool {
		detail := getTestSession(t, a, session.ID)
		if len(detail.Messages) < 2 {
			return false
		}
		return detail.Messages[len(detail.Messages)-1].Status == domain.MessageStatusFailed
	})
	a.close()
	assertCancelledTurnSnapshot(t, dataDir, generationID, "disconnected")
}

func TestCloseInterruptsBlockedSSEWriteForSlowClient(t *testing.T) {
	var written atomic.Int64
	upstreamURL := startFloodUpstream(t, &written)
	dataDir := t.TempDir()
	cfg := openAITestConfig(t, upstreamURL+"/v1", "slow-model", "")
	a := startTestApp(t, dataDir, func(options *Options) {
		options.InitialModel = cfg
	})
	session := newTestSession(t, a)
	generationID := testUUID(t)
	conn := openSlowGenerationClient(t, a, session.ID, generationID)
	defer conn.Close()
	waitForBackpressure(t, &written)

	closed := make(chan error, 1)
	go func() { closed <- a.app.Close() }()
	select {
	case err := <-closed:
		if err != nil {
			t.Fatalf("Close: %v", err)
		}
	case <-time.After(4 * time.Second):
		t.Fatal("Close hung while an SSE write was blocked by a slow client")
	}
	_ = conn.Close()
	a.close()

	restarted := startTestApp(t, dataDir, nil)
	detail := getTestSession(t, restarted, session.ID)
	var assistant *domain.Message
	for index := range detail.Messages {
		if detail.Messages[index].ID == generationID {
			assistant = &detail.Messages[index]
			break
		}
	}
	if assistant == nil || assistant.Role != "assistant" || assistant.Status != domain.MessageStatusFailed {
		t.Fatalf("finalized assistant after slow shutdown = %+v", assistant)
	}
	assertCancelledTurnSnapshot(t, dataDir, generationID, "shutdown")
}
