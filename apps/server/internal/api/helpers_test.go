package api

import (
	"bufio"
	"bytes"
	"context"
	"crypto/rand"
	"encoding/binary"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"
	"unicode/utf16"

	"xder-chat-bot/server/internal/config"
	"xder-chat-bot/server/internal/domain"
	"xder-chat-bot/server/internal/history"
)

type testApp struct {
	t         *testing.T
	dataDir   string
	app       *Server
	http      *httptest.Server
	baseURL   string
	closeOnce sync.Once
}

func startTestApp(t *testing.T, dataDir string, configure func(*Options)) *testApp {
	t.Helper()
	mock := config.ModelConfig{Mode: domain.ModelModeMock}
	options := Options{
		DataDir:       dataDir,
		InitialModel:  &mock,
		MockDelay:     10 * time.Millisecond,
		DisableMemory: true,
		// 这些用例断言宿主自己的提示词拼装，不带插件贡献；核心插件的自动安装与
		// 不可卸载另见 core_plugins_test.go（那里显式打开）。
		DisableCorePlugins: true,
	}
	if configure != nil {
		configure(&options)
	}
	application, err := New(options)
	if err != nil {
		t.Fatalf("api.New: %v", err)
	}
	server := httptest.NewServer(application.Handler())
	started := &testApp{
		t:       t,
		dataDir: dataDir,
		app:     application,
		http:    server,
		baseURL: server.URL + domain.APIPrefix,
	}
	t.Cleanup(started.close)
	return started
}

func (a *testApp) close() {
	a.closeOnce.Do(func() {
		_ = a.app.Close()
		a.http.Close()
	})
}

func (a *testApp) do(t *testing.T, method, path string, body []byte, header http.Header, host string) *http.Response {
	t.Helper()
	var reader io.Reader
	if body != nil {
		reader = bytes.NewReader(body)
	}
	request, err := http.NewRequest(method, a.http.URL+path, reader)
	if err != nil {
		t.Fatalf("new request: %v", err)
	}
	if header != nil {
		request.Header = header.Clone()
	}
	if host != "" {
		request.Host = host
	}
	response, err := http.DefaultClient.Do(request)
	if err != nil {
		t.Fatalf("%s %s: %v", method, path, err)
	}
	return response
}

func (a *testApp) api(t *testing.T, method, suffix string, body []byte, header http.Header) *http.Response {
	t.Helper()
	return a.do(t, method, domain.APIPrefix+suffix, body, header, "")
}

func (a *testApp) apiWithHost(t *testing.T, method, suffix string, body []byte, header http.Header, host string) *http.Response {
	t.Helper()
	return a.do(t, method, domain.APIPrefix+suffix, body, header, host)
}

func jsonHeader() http.Header {
	header := make(http.Header)
	header.Set("Content-Type", "application/json")
	return header
}

func (a *testApp) requestJSON(t *testing.T, method, suffix string, payload any) *http.Response {
	t.Helper()
	var body []byte
	if payload != nil {
		encoded, err := json.Marshal(payload)
		if err != nil {
			t.Fatalf("encode request payload: %v", err)
		}
		body = encoded
	}
	return a.api(t, method, suffix, body, jsonHeader())
}

func decodeTestJSON[T any](t *testing.T, response *http.Response) T {
	t.Helper()
	defer response.Body.Close()
	data, err := io.ReadAll(response.Body)
	if err != nil {
		t.Fatalf("read response: %v", err)
	}
	var value T
	if err := json.Unmarshal(data, &value); err != nil {
		t.Fatalf("decode response %q: %v", string(data), err)
	}
	return value
}

func readTestBody(t *testing.T, response *http.Response) []byte {
	t.Helper()
	defer response.Body.Close()
	data, err := io.ReadAll(response.Body)
	if err != nil {
		t.Fatalf("read response body: %v", err)
	}
	return data
}

func errorMessage(t *testing.T, response *http.Response) string {
	t.Helper()
	value := decodeTestJSON[domain.ErrorResponse](t, response)
	return value.Error
}

func testUUID(t *testing.T) string {
	t.Helper()
	var raw [16]byte
	if _, err := rand.Read(raw[:]); err != nil {
		t.Fatalf("random UUID: %v", err)
	}
	raw[6] = (raw[6] & 0x0f) | 0x40
	raw[8] = (raw[8] & 0x3f) | 0x80
	return fmt.Sprintf("%x-%x-%x-%x-%x", raw[0:4], raw[4:6], raw[6:8], raw[8:10], raw[10:16])
}

func newTestSession(t *testing.T, a *testApp) domain.Session {
	t.Helper()
	response := a.api(t, http.MethodPost, "/sessions", nil, nil)
	if response.StatusCode != http.StatusCreated {
		body := readTestBody(t, response)
		t.Fatalf("create session status = %d, body = %s", response.StatusCode, body)
	}
	session := decodeTestJSON[domain.Session](t, response)
	if session.ID == "" || session.Title != "New chat" || session.UpdatedAt == "" {
		t.Fatalf("unexpected new session: %+v", session)
	}
	return session
}

func getTestSession(t *testing.T, a *testApp, sessionID string) domain.SessionDetail {
	t.Helper()
	response := a.api(t, http.MethodGet, "/sessions/"+sessionID, nil, nil)
	if response.StatusCode != http.StatusOK {
		body := readTestBody(t, response)
		t.Fatalf("get session status = %d, body = %s", response.StatusCode, body)
	}
	return decodeTestJSON[domain.SessionDetail](t, response)
}

func waitFor(t *testing.T, timeout time.Duration, condition func() bool) {
	t.Helper()
	deadline := time.Now().Add(timeout)
	for time.Now().Before(deadline) {
		if condition() {
			return
		}
		time.Sleep(10 * time.Millisecond)
	}
	t.Fatalf("condition was not met within %s", timeout)
}

func upstreamDelta(content string) string {
	payload, _ := json.Marshal(map[string]any{
		"choices": []any{map[string]any{
			"index": 0,
			"delta": map[string]any{"content": content},
		}},
	})
	return "data: " + string(payload) + "\n\n"
}

func writeUpstreamDelta(w http.ResponseWriter, content string) {
	_, _ = io.WriteString(w, upstreamDelta(content))
}

func writeUpstreamDone(w http.ResponseWriter) {
	_, _ = io.WriteString(w, "data: [DONE]\n\n")
}

func flushHTTP(w http.ResponseWriter) {
	if flusher, ok := w.(http.Flusher); ok {
		flusher.Flush()
	}
}

type upstreamChatRequest struct {
	Model           string                `json:"model"`
	Messages        []domain.ModelMessage `json:"messages"`
	Stream          bool                  `json:"stream"`
	ReasoningEffort *string               `json:"reasoning_effort,omitempty"`
}

func newUpstreamServer(t *testing.T, handler func(http.ResponseWriter, *http.Request)) *httptest.Server {
	t.Helper()
	server := httptest.NewServer(http.HandlerFunc(handler))
	t.Cleanup(server.Close)
	return server
}

func openAITestConfig(t *testing.T, baseURL, modelName, apiKey string) *config.ModelConfig {
	t.Helper()
	request := domain.ModelSettingsRequest{
		Mode:    domain.ModelModeOpenAI,
		BaseURL: baseURL,
		Model:   modelName,
	}
	if apiKey != "" {
		key := apiKey
		request.APIKey = &key
	}
	cfg, err := config.ResolveModelConfig(request)
	if err != nil {
		t.Fatalf("resolve OpenAI test config: %v", err)
	}
	return &cfg
}

func jsLength(value string) int {
	return len(utf16.Encode([]rune(value)))
}

func makePCM16WAV(sampleRate, sampleCount int) []byte {
	dataSize := sampleCount * 2
	buffer := make([]byte, 44+dataSize)
	copy(buffer[0:4], "RIFF")
	binary.LittleEndian.PutUint32(buffer[4:8], uint32(36+dataSize))
	copy(buffer[8:12], "WAVE")
	copy(buffer[12:16], "fmt ")
	binary.LittleEndian.PutUint32(buffer[16:20], 16)
	binary.LittleEndian.PutUint16(buffer[20:22], 1)
	binary.LittleEndian.PutUint16(buffer[22:24], 1)
	binary.LittleEndian.PutUint32(buffer[24:28], uint32(sampleRate))
	binary.LittleEndian.PutUint32(buffer[28:32], uint32(sampleRate*2))
	binary.LittleEndian.PutUint16(buffer[32:34], 2)
	binary.LittleEndian.PutUint16(buffer[34:36], 16)
	copy(buffer[36:40], "data")
	binary.LittleEndian.PutUint32(buffer[40:44], uint32(dataSize))
	return buffer
}

// modelUserContent builds the model-facing user content the history builder
// sends upstream: the server-only send time prefix followed by the stored text.
// API tests run on the real clock, so callers pass the stored message CreatedAt
// instead of hard-coding a stamp.
func modelUserContent(rawContent, createdAt string) string {
	if stamp := history.FormatMessageTimestamp(createdAt, time.Local); stamp != "" {
		return "[发送时间：" + stamp + "]\n" + rawContent
	}
	return rawContent
}

// storedUserContent looks up the stored user message carrying rawContent and
// returns the content the model sees for it.
func storedUserContent(t *testing.T, a *testApp, sessionID, rawContent string) string {
	t.Helper()
	detail := getTestSession(t, a, sessionID)
	for index := len(detail.Messages) - 1; index >= 0; index-- {
		message := detail.Messages[index]
		if message.Role == "user" && message.Content == rawContent {
			return modelUserContent(rawContent, message.CreatedAt)
		}
	}
	t.Fatalf("no stored user message with content %q", rawContent)
	return rawContent
}

type chatStream struct {
	response     *http.Response
	reader       *bufio.Reader
	cancel       context.CancelFunc
	generationID string
	closeOnce    sync.Once
}

func (a *testApp) startGeneration(t *testing.T, sessionID, content, generationID string) *chatStream {
	t.Helper()
	if generationID == "" {
		generationID = testUUID(t)
	}
	payload, err := json.Marshal(map[string]any{
		"content":      content,
		"generationId": generationID,
	})
	if err != nil {
		t.Fatalf("encode generation: %v", err)
	}
	return a.startGenerationBody(t, sessionID, payload, generationID)
}

func (a *testApp) startGenerationBody(t *testing.T, sessionID string, payload []byte, generationID string) *chatStream {
	t.Helper()
	ctx, cancel := context.WithCancel(context.Background())
	request, err := http.NewRequestWithContext(
		ctx,
		http.MethodPost,
		a.baseURL+"/sessions/"+sessionID+"/generations",
		bytes.NewReader(payload),
	)
	if err != nil {
		cancel()
		t.Fatalf("new generation request: %v", err)
	}
	request.Header.Set("Content-Type", "application/json")
	response, err := http.DefaultClient.Do(request)
	if err != nil {
		cancel()
		t.Fatalf("generation request: %v", err)
	}
	if response.StatusCode != http.StatusOK {
		body, _ := io.ReadAll(response.Body)
		_ = response.Body.Close()
		cancel()
		t.Fatalf("generation status = %d, body = %s", response.StatusCode, body)
	}
	contentType := strings.ToLower(response.Header.Get("Content-Type"))
	if !strings.HasPrefix(contentType, "text/event-stream") {
		_ = response.Body.Close()
		cancel()
		t.Fatalf("generation content type = %q", contentType)
	}
	stream := &chatStream{
		response:     response,
		reader:       bufio.NewReader(response.Body),
		cancel:       cancel,
		generationID: generationID,
	}
	t.Cleanup(stream.close)
	return stream
}

func (s *chatStream) close() {
	s.closeOnce.Do(func() {
		s.cancel()
		_ = s.response.Body.Close()
	})
}

func readSSEEvent(reader *bufio.Reader) (string, string, error) {
	event := ""
	data := make([]string, 0, 1)
	for {
		line, err := reader.ReadString('\n')
		if err != nil {
			if errors.Is(err, io.EOF) {
				if line == "" && event == "" && len(data) == 0 {
					return "", "", io.EOF
				}
				return "", "", io.ErrUnexpectedEOF
			}
			return "", "", err
		}
		line = strings.TrimRight(line, "\r\n")
		if line == "" {
			if event == "" && len(data) == 0 {
				continue
			}
			return event, strings.Join(data, "\n"), nil
		}
		if strings.HasPrefix(line, "event:") {
			event = strings.TrimSpace(strings.TrimPrefix(line, "event:"))
			continue
		}
		if strings.HasPrefix(line, "data:") {
			value := strings.TrimPrefix(line, "data:")
			value = strings.TrimPrefix(value, " ")
			data = append(data, value)
		}
	}
}

func (s *chatStream) next(t *testing.T) (domain.ChatEvent, bool) {
	t.Helper()
	eventName, data, err := readSSEEvent(s.reader)
	if errors.Is(err, io.EOF) {
		return domain.ChatEvent{}, false
	}
	if err != nil {
		t.Fatalf("read SSE event: %v", err)
	}
	if eventName != "chat" {
		t.Fatalf("SSE event name = %q, want chat", eventName)
	}
	var event domain.ChatEvent
	if err := json.Unmarshal([]byte(data), &event); err != nil {
		t.Fatalf("decode SSE data %q: %v", data, err)
	}
	return event, true
}

func (s *chatStream) collect(t *testing.T) []domain.ChatEvent {
	t.Helper()
	events := make([]domain.ChatEvent, 0, 8)
	for {
		event, ok := s.next(t)
		if !ok {
			break
		}
		events = append(events, event)
	}
	s.close()
	return events
}
