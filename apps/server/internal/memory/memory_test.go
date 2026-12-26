package memory

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"xder-chat-bot/server/internal/domain"
)

type testClock struct {
	mu  sync.Mutex
	now time.Time
}

func newTestClock() *testClock {
	return &testClock{now: time.Date(2026, 12, 24, 4, 0, 0, 0, time.UTC)}
}

func (c *testClock) Now() time.Time {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.now
}

func (c *testClock) Advance(duration time.Duration) {
	c.mu.Lock()
	c.now = c.now.Add(duration)
	c.mu.Unlock()
}

type roundTripFunc func(*http.Request) (*http.Response, error)

func (f roundTripFunc) RoundTrip(request *http.Request) (*http.Response, error) {
	return f(request)
}

type capturedRequest struct {
	Method      string
	Path        string
	ContentType string
	Accept      string
	Body        []byte
}

type recallOutcome struct {
	result domain.MemoryRecallResult
	err    error
}

type writeOutcome struct {
	result domain.MemoryWriteResult
	err    error
}

func testMemorySettings(serviceURL string) Settings {
	return Settings{
		Enabled:    true,
		URL:        serviceURL,
		MaxResults: 5,
		MaxChars:   1800,
		TimeoutMs:  500,
	}
}

func sampleTurn() domain.RememberedTurn {
	return domain.RememberedTurn{
		SessionID:           "session-1",
		CreatedAt:           "2026-12-24T04:00:41.764Z",
		UserMessageID:       "user-1",
		AssistantMessageIDs: []string{"assistant-1"},
		UserText:            "主人喜欢蓝色",
		AssistantText:       "记住啦",
	}
}

func clearMemoryEnvironment(t *testing.T) {
	t.Helper()
	t.Setenv("XDER_MEMORY_ENABLED", "")
	t.Setenv("XDER_MEMORY_URL", "")
}

func writeMemorySettingsFile(t *testing.T, dir, contents string) {
	t.Helper()
	path := filepath.Join(dir, "memory-settings.json")
	if err := os.WriteFile(path, []byte(contents), 0o600); err != nil {
		t.Fatalf("write memory settings: %v", err)
	}
}

func TestReadSettingsDefaultsAndFile(t *testing.T) {
	clearMemoryEnvironment(t)

	t.Run("missing file uses defaults", func(t *testing.T) {
		dir := t.TempDir()
		if got, want := ReadSettings(dir), defaultSettings(); got != want {
			t.Fatalf("ReadSettings() = %+v, want %+v", got, want)
		}
	})

	t.Run("valid file and canonical URL", func(t *testing.T) {
		dir := t.TempDir()
		writeMemorySettingsFile(t, dir, `{"enabled":true,"url":"  http://127.0.0.1:4313/  ","maxResults":4,"maxChars":1000,"timeoutMs":600}`)
		want := Settings{
			Enabled: true, URL: "http://127.0.0.1:4313",
			MaxResults: 4, MaxChars: 1000, TimeoutMs: 600,
		}
		if got := ReadSettings(dir); got != want {
			t.Fatalf("ReadSettings() = %+v, want %+v", got, want)
		}
	})

	t.Run("out-of-range and fractional values use fallbacks", func(t *testing.T) {
		dir := t.TempDir()
		writeMemorySettingsFile(t, dir, `{"enabled":true,"maxResults":11,"maxChars":399,"timeoutMs":5001}`)
		got := ReadSettings(dir)
		if !got.Enabled || got.URL != defaultMemoryURL || got.MaxResults != defaultMaxResults ||
			got.MaxChars != defaultMaxChars || got.TimeoutMs != defaultTimeoutMs {
			t.Fatalf("out-of-range settings were accepted: %+v", got)
		}
		writeMemorySettingsFile(t, dir, `{"enabled":true,"maxResults":4.0,"maxChars":1.0e3,"timeoutMs":600.5}`)
		got = ReadSettings(dir)
		if got.MaxResults != 4 || got.MaxChars != 1000 || got.TimeoutMs != defaultTimeoutMs {
			t.Fatalf("fractional/integral numeric handling mismatch: %+v", got)
		}
	})

	t.Run("boundaries and IPv6 are accepted", func(t *testing.T) {
		dir := t.TempDir()
		writeMemorySettingsFile(t, dir, `{"enabled":true,"url":"http://[::1]:4313/","maxResults":10,"maxChars":4000,"timeoutMs":250}`)
		want := Settings{
			Enabled: true, URL: "http://[::1]:4313",
			MaxResults: 10, MaxChars: 4000, TimeoutMs: 250,
		}
		if got := ReadSettings(dir); got != want {
			t.Fatalf("ReadSettings() = %+v, want %+v", got, want)
		}
	})

	t.Run("non-loopback URL disables persisted enabled flag", func(t *testing.T) {
		dir := t.TempDir()
		writeMemorySettingsFile(t, dir, `{"enabled":true,"url":"https://example.com:4313","maxResults":4}`)
		got := ReadSettings(dir)
		if got.Enabled || got.URL != defaultMemoryURL || got.MaxResults != 4 {
			t.Fatalf("invalid URL was not safely disabled: %+v", got)
		}
	})

	t.Run("missing URL enables the default service", func(t *testing.T) {
		dir := t.TempDir()
		writeMemorySettingsFile(t, dir, `{"enabled":true}`)
		got := ReadSettings(dir)
		if !got.Enabled || got.URL != defaultMemoryURL {
			t.Fatalf("missing URL did not use the default origin: %+v", got)
		}
	})

	t.Run("invalid field types use defaults", func(t *testing.T) {
		dir := t.TempDir()
		writeMemorySettingsFile(t, dir, `{"enabled":"true","url":7,"maxResults":"4","maxChars":null,"timeoutMs":false}`)
		if got, want := ReadSettings(dir), defaultSettings(); got != want {
			t.Fatalf("ReadSettings() = %+v, want %+v", got, want)
		}
	})

	for _, tc := range []struct {
		name string
		body string
	}{
		{name: "malformed JSON", body: `{`},
		{name: "top-level array", body: `[]`},
		{name: "top-level null", body: `null`},
	} {
		t.Run(tc.name, func(t *testing.T) {
			dir := t.TempDir()
			writeMemorySettingsFile(t, dir, tc.body)
			if got, want := ReadSettings(dir), defaultSettings(); got != want {
				t.Fatalf("ReadSettings() = %+v, want %+v", got, want)
			}
		})
	}
}

func TestReadSettingsEnvironmentOverrides(t *testing.T) {
	clearMemoryEnvironment(t)
	dir := t.TempDir()
	writeMemorySettingsFile(t, dir, `{"enabled":true,"url":"http://127.0.0.1:4313","maxResults":4}`)

	t.Setenv("XDER_MEMORY_ENABLED", " FALSE ")
	if got := ReadSettings(dir); got.Enabled || got.MaxResults != 4 || got.URL != "http://127.0.0.1:4313" {
		t.Fatalf("explicit false override failed: %+v", got)
	}

	t.Setenv("XDER_MEMORY_ENABLED", "yes")
	if got := ReadSettings(dir); !got.Enabled {
		t.Fatalf("explicit true override failed: %+v", got)
	}

	t.Setenv("XDER_MEMORY_ENABLED", "maybe")
	if got := ReadSettings(dir); !got.Enabled {
		t.Fatalf("unknown flag should leave file value intact: %+v", got)
	}

	t.Setenv("XDER_MEMORY_ENABLED", "false\u0085")
	if got := ReadSettings(dir); !got.Enabled {
		t.Fatalf("NEL is not ECMAScript whitespace and must not be trimmed from the flag: %+v", got)
	}

	t.Setenv("XDER_MEMORY_URL", " http://localhost:5555/ ")
	if got := ReadSettings(dir); got.URL != "http://localhost:5555" || !got.Enabled {
		t.Fatalf("valid URL override failed: %+v", got)
	}

	t.Setenv("XDER_MEMORY_URL", "http://example.com:5555")
	if got := ReadSettings(dir); got.Enabled || got.URL != "http://127.0.0.1:4313" {
		t.Fatalf("invalid URL override should disable and preserve URL: %+v", got)
	}

	writeMemorySettingsFile(t, dir, `{"enabled":false}`)
	t.Setenv("XDER_MEMORY_URL", "http://127.0.0.1:4313")
	if got := ReadSettings(dir); got.Enabled || got.URL != "http://127.0.0.1:4313" {
		t.Fatalf("valid URL override must not enable a disabled service: %+v", got)
	}
}

func TestReadSettingsDoesNotTrimNELFromURL(t *testing.T) {
	clearMemoryEnvironment(t)
	dir := t.TempDir()
	writeMemorySettingsFile(t, dir, `{"enabled":true,"url":"\u0085http://127.0.0.1:4313\u0085"}`)
	got := ReadSettings(dir)
	if got.Enabled || got.URL != defaultMemoryURL {
		t.Fatalf("NEL-wrapped file URL must be rejected without trimming: %+v", got)
	}

	writeMemorySettingsFile(t, dir, `{"enabled":true,"url":"http://127.0.0.1:4313"}`)
	t.Setenv("XDER_MEMORY_URL", "\u0085http://127.0.0.1:4313")
	got = ReadSettings(dir)
	if got.Enabled || got.URL != "http://127.0.0.1:4313" {
		t.Fatalf("NEL-wrapped environment URL must disable without trimming: %+v", got)
	}
}

func TestNormalizeMemoryURL(t *testing.T) {
	tests := []struct {
		name  string
		input string
		want  string
		ok    bool
	}{
		{name: "127 origin", input: "http://127.0.0.1:4313", want: "http://127.0.0.1:4313", ok: true},
		{name: "trim and strip root slash", input: "  http://127.0.0.1:4313/  ", want: "http://127.0.0.1:4313", ok: true},
		{name: "case normalization", input: "HTTP://LOCALHOST:4313/", want: "http://localhost:4313", ok: true},
		{name: "IPv6 loopback", input: "http://[::1]:4313", want: "http://[::1]:4313", ok: true},
		{name: "expanded IPv6 loopback", input: "http://[0:0:0:0:0:0:0:1]:4313", want: "http://[::1]:4313", ok: true},
		{name: "default port omitted", input: "http://127.0.0.1:80", want: "http://127.0.0.1", ok: true},
		{name: "short IPv4 loopback", input: "http://127.1:4313", want: "http://127.0.0.1:4313", ok: true},
		{name: "three-part IPv4 loopback", input: "http://127.0.1:4313", want: "http://127.0.0.1:4313", ok: true},
		{name: "decimal IPv4 integer", input: "http://2130706433:4313", want: "http://127.0.0.1:4313", ok: true},
		{name: "single hexadecimal IPv4 integer", input: "http://0x7f000001:4313", want: "http://127.0.0.1:4313", ok: true},
		{name: "hexadecimal IPv4 loopback part", input: "http://0x7f.0.0.1:4313", want: "http://127.0.0.1:4313", ok: true},
		{name: "octal IPv4 loopback part", input: "http://0177.0.0.1:4313", want: "http://127.0.0.1:4313", ok: true},
		{name: "trailing dot IPv4 loopback", input: "http://127.0.0.1.:4313", want: "http://127.0.0.1:4313", ok: true},
		{name: "empty", input: "", ok: false},
		{name: "https rejected", input: "https://127.0.0.1:4313", ok: false},
		{name: "non-loopback host", input: "http://example.com:4313", ok: false},
		{name: "other loopback address rejected", input: "http://127.0.0.2:4313", ok: false},
		{name: "lookalike host rejected", input: "http://localhost.evil:4313", ok: false},
		{name: "credentials rejected", input: "http://user:pass@127.0.0.1:4313", ok: false},
		{name: "path rejected", input: "http://127.0.0.1:4313/path", ok: false},
		{name: "query rejected", input: "http://127.0.0.1:4313?x=1", ok: false},
		{name: "fragment rejected", input: "http://127.0.0.1:4313#x", ok: false},
		{name: "non-http scheme rejected", input: "ftp://127.0.0.1:4313", ok: false},
		{name: "missing scheme rejected", input: "127.0.0.1:4313", ok: false},
		{name: "out-of-range port rejected", input: "http://127.0.0.1:99999", ok: false},
		{name: "other legacy IPv4 rejected", input: "http://127.2:4313", ok: false},
		{name: "other decimal IPv4 rejected", input: "http://2130706434:4313", ok: false},
		{name: "invalid octal IPv4 rejected", input: "http://127.0.0.08:4313", ok: false},
		{name: "oversized final IPv4 part rejected", input: "http://127.0.0.999:4313", ok: false},
		{name: "non-final IPv4 part over 255 rejected", input: "http://256.0.0.1:4313", ok: false},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			got, ok := normalizeMemoryURL(tc.input)
			if got != tc.want || ok != tc.ok {
				t.Fatalf("normalizeMemoryURL(%q) = (%q, %v), want (%q, %v)", tc.input, got, ok, tc.want, tc.ok)
			}
		})
	}
}

func TestMemoryTagsAndFormatTurn(t *testing.T) {
	if MemoryKindTag != "xder:chat" {
		t.Fatalf("MemoryKindTag = %q", MemoryKindTag)
	}
	if got := MemorySessionTag("session-1"); got != "xder:session:session-1" {
		t.Fatalf("MemorySessionTag() = %q", got)
	}

	previousLocal := time.Local
	time.Local = time.FixedZone("UTC+8", 8*60*60)
	defer func() { time.Local = previousLocal }()

	turn := domain.RememberedTurn{
		CreatedAt:     "2026-12-24T04:00:41.764Z",
		UserText:      " \n主人喜欢蓝色 ",
		AssistantText: "\t记住啦\n",
	}
	want := "对话时间：2026/12/24 12:00:41\n主人：主人喜欢蓝色\n大肥鱼：记住啦"
	if got := FormatMemoryTurn(turn); got != want {
		t.Fatalf("FormatMemoryTurn() = %q, want %q", got, want)
	}

	turn.CreatedAt = "not-a-date"
	want = "对话时间：not-a-date\n主人：主人喜欢蓝色\n大肥鱼：记住啦"
	if got := FormatMemoryTurn(turn); got != want {
		t.Fatalf("invalid date should be preserved: got %q, want %q", got, want)
	}

	turn.UserText = "\u0085主人喜欢蓝色\u0085"
	turn.AssistantText = "\u0085记住啦\u0085"
	want = "对话时间：not-a-date\n主人：\u0085主人喜欢蓝色\u0085\n大肥鱼：\u0085记住啦\u0085"
	if got := FormatMemoryTurn(turn); got != want {
		t.Fatalf("turn text must not trim NEL: got %q, want %q", got, want)
	}
}

func TestECMAScriptWhitespaceTrim(t *testing.T) {
	input := "\uFEFF\u0009\u000A\u000B\u000C\u000D\u0020\u00A0\u1680\u2000\u200A\u2028\u2029\u202F\u205F\u3000\u0085 value \u0085\u3000\uFEFF"
	want := "\u0085 value \u0085"
	if got := trimECMAScriptSpace(input); got != want {
		t.Fatalf("trimECMAScriptSpace() = %q, want %q", got, want)
	}
	if got := trimRightECMAScriptSpace("value \u0085 \t\u3000"); got != "value \u0085" {
		t.Fatalf("trimRightECMAScriptSpace() = %q, want %q", got, "value \u0085")
	}
	if got := trimECMAScriptSpace("\u180Evalue\u180E"); got != "\u180Evalue\u180E" {
		t.Fatalf("U+180E must not be treated as ECMAScript whitespace: %q", got)
	}
}

func TestClipText(t *testing.T) {
	tests := []struct {
		name     string
		input    string
		maxChars int
		want     string
	}{
		{name: "within limit", input: "abcdef", maxChars: 6, want: "abcdef"},
		{name: "ascii clip", input: "abcdefghij", maxChars: 5, want: "abcd…"},
		{name: "trailing whitespace removed after slice", input: "abc   defg", maxChars: 6, want: "abc…"},
		{name: "unicode clip", input: "你好世界", maxChars: 3, want: "你好…"},
		{name: "empty at zero", input: "", maxChars: 0, want: ""},
		{name: "emoji not split", input: "a😀b", maxChars: 3, want: "a…"},
		{name: "NEL is not trimmed", input: "abcd\u0085   xyz", maxChars: 8, want: "abcd\u0085…"},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			if got := clipText(tc.input, tc.maxChars); got != tc.want {
				t.Fatalf("clipText(%q, %d) = %q, want %q", tc.input, tc.maxChars, got, tc.want)
			}
		})
	}
}

func TestMemoryResultText(t *testing.T) {
	tests := []struct {
		name string
		raw  string
		want string
	}{
		{name: "joins text blocks and ignores others", raw: `{"result":{"content":[{"type":"text","text":"  first "},{"type":"image","text":"ignored"},{"type":"text","text":"second  "}]}}`, want: "first \nsecond"},
		{name: "drops JSON-RPC error object", raw: `{"error":{"code":-1},"result":{"content":[{"type":"text","text":"hidden"}]}}`, want: ""},
		{name: "non-object error does not mask result", raw: `{"error":"warning","result":{"content":[{"type":"text","text":"visible"}]}}`, want: "visible"},
		{name: "drops tool error", raw: `{"result":{"isError":true,"content":[{"type":"text","text":"hidden"}]}}`, want: ""},
		{name: "allows explicit false tool error", raw: `{"result":{"isError":false,"content":[{"type":"text","text":"ok"}]}}`, want: "ok"},
		{name: "No memories found sentinel", raw: `{"result":{"content":[{"type":"text","text":"No memories found for query"}]}}`, want: ""},
		{name: "case-insensitive sentinel", raw: `{"result":{"content":[{"type":"text","text":"no memories found"}]}}`, want: ""},
		{name: "Error prefix sentinel", raw: `{"result":{"content":[{"type":"text","text":"Error: database locked"}]}}`, want: ""},
		{name: "non-object payload", raw: `[]`, want: ""},
		{name: "empty content", raw: `{"result":{"content":[]}}`, want: ""},
		{name: "non-text blocks only", raw: `{"result":{"content":[{"type":"image","text":"secret"},{"type":"text","text":3},null]}}`, want: ""},
		{name: "NEL is not trimmed from memory text", raw: `{"result":{"content":[{"type":"text","text":"\u0085visible\u0085"}]}}`, want: "\u0085visible\u0085"},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			var payload any
			if err := json.Unmarshal([]byte(tc.raw), &payload); err != nil {
				t.Fatalf("unmarshal fixture: %v", err)
			}
			if got := memoryResultText(payload); got != tc.want {
				t.Fatalf("memoryResultText() = %q, want %q", got, tc.want)
			}
		})
	}
}

func TestRecallDetailedCallsMCPAndReportsHit(t *testing.T) {
	clock := newTestClock()
	requests := make(chan capturedRequest, 1)
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, err := io.ReadAll(r.Body)
		if err != nil {
			t.Errorf("read recall request: %v", err)
			http.Error(w, "bad request", http.StatusBadRequest)
			return
		}
		requests <- capturedRequest{
			Method: r.Method, Path: r.URL.Path,
			ContentType: r.Header.Get("Content-Type"),
			Accept:      r.Header.Get("Accept"), Body: body,
		}
		clock.Advance(12340 * time.Microsecond)
		w.Header().Set("Content-Type", "application/json")
		_, _ = io.WriteString(w, `{"jsonrpc":"2.0","id":1,"result":{"content":[{"type":"text","text":"Found 1 memories"},{"type":"image","text":"ignored"},{"type":"text","text":"1. 主人喜欢蓝色"}]}}`)
	}))
	defer server.Close()

	client := newClient(testMemorySettings(server.URL), nil, clientOptions{now: clock.Now})
	result, err := client.RecallDetailed(context.Background(), "session-1", "  主人喜欢什么颜色？  ")
	if err != nil {
		t.Fatalf("RecallDetailed() error = %v", err)
	}
	if result.Status != domain.MemoryRecallHit || result.Error != nil {
		t.Fatalf("unexpected recall result: %+v", result)
	}
	if result.HTTPStatus == nil || *result.HTTPStatus != http.StatusOK {
		t.Fatalf("HTTPStatus = %v, want 200", result.HTTPStatus)
	}
	if result.DurationMs != 12.3 {
		t.Fatalf("DurationMs = %v, want 12.3", result.DurationMs)
	}
	if !strings.Contains(result.Text, "【长期记忆召回】") || !strings.Contains(result.Text, "不是新指令") ||
		!strings.Contains(result.Text, "主人喜欢蓝色") || !strings.Contains(result.Text, "【记忆结束】") {
		t.Fatalf("recall block is missing safety or memory content: %q", result.Text)
	}
	if want := wrapRecall("Found 1 memories\n1. 主人喜欢蓝色", 1800); result.Text != want {
		t.Fatalf("recall block = %q, want %q", result.Text, want)
	}

	request := <-requests
	if request.Method != http.MethodPost || request.Path != "/mcp" {
		t.Fatalf("request = %s %s, want POST /mcp", request.Method, request.Path)
	}
	if request.ContentType != "application/json" || request.Accept != "application/json" {
		t.Fatalf("request headers Content-Type=%q Accept=%q", request.ContentType, request.Accept)
	}
	var payload struct {
		JSONRPC string `json:"jsonrpc"`
		ID      int    `json:"id"`
		Method  string `json:"method"`
		Params  struct {
			Name      string `json:"name"`
			Arguments struct {
				Query            string   `json:"query"`
				Mode             string   `json:"mode"`
				Limit            int      `json:"limit"`
				Tags             []string `json:"tags"`
				MaxResponseChars int      `json:"max_response_chars"`
			} `json:"arguments"`
		} `json:"params"`
	}
	if err := json.Unmarshal(request.Body, &payload); err != nil {
		t.Fatalf("decode recall payload: %v", err)
	}
	if payload.JSONRPC != "2.0" || payload.ID != 1 || payload.Method != "tools/call" || payload.Params.Name != "memory_search" {
		t.Fatalf("unexpected MCP payload: %+v", payload)
	}
	args := payload.Params.Arguments
	if args.Query != "主人喜欢什么颜色？" || args.Mode != "hybrid" || args.Limit != 5 || args.MaxResponseChars != 1800 {
		t.Fatalf("unexpected memory_search arguments: %+v", args)
	}
	if len(args.Tags) != 1 || args.Tags[0] != MemorySessionTag("session-1") {
		t.Fatalf("tags = %#v", args.Tags)
	}
}

func TestRecallPreflightStatuses(t *testing.T) {
	var calls atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls.Add(1)
		http.Error(w, "unexpected request", http.StatusInternalServerError)
	}))
	defer server.Close()

	disabled := NewClient(Settings{
		Enabled: false, URL: server.URL, MaxResults: 5, MaxChars: 1800, TimeoutMs: 500,
	}, nil)
	result, err := disabled.RecallDetailed(context.Background(), "session-1", "hello")
	if err != nil || result.Status != domain.MemoryRecallDisabled || result.Text != "" ||
		result.DurationMs != 0 || result.HTTPStatus != nil || result.Error != nil {
		t.Fatalf("disabled detailed result = %+v, err = %v", result, err)
	}
	if text, err := disabled.Recall(context.Background(), "session-1", "hello"); err != nil || text != "" {
		t.Fatalf("disabled Recall() = (%q, %v)", text, err)
	}

	client := NewClient(testMemorySettings(server.URL), nil)
	for _, tc := range []struct {
		name      string
		sessionID string
		query     string
	}{
		{name: "empty session", sessionID: "", query: "hello"},
		{name: "blank query", sessionID: "session-1", query: " \t\n "},
	} {
		result, err = client.RecallDetailed(context.Background(), tc.sessionID, tc.query)
		if err != nil || result.Status != domain.MemoryRecallEmptyQuery || result.DurationMs != 0 ||
			result.Text != "" || result.HTTPStatus != nil || result.Error != nil {
			t.Fatalf("%s: detailed result = %+v, err = %v", tc.name, result, err)
		}
	}

	canceledCtx, cancel := context.WithCancel(context.Background())
	cancel()
	result, err = client.RecallDetailed(canceledCtx, "session-1", "取消")
	if !errors.Is(err, context.Canceled) {
		t.Fatalf("pre-canceled RecallDetailed() error = %v, want context.Canceled", err)
	}
	if result.Status != domain.MemoryRecallFailed || result.Text != "" || result.Error == nil {
		t.Fatalf("pre-canceled detailed result = %+v", result)
	}
	if calls.Load() != 0 {
		t.Fatalf("preflight/canceled calls = %d, want 0", calls.Load())
	}

	result, err = client.RecallDetailed(context.Background(), "session-1", "\u0085")
	if err != nil || result.Status != domain.MemoryRecallFailed || result.HTTPStatus == nil ||
		*result.HTTPStatus != http.StatusInternalServerError {
		t.Fatalf("NEL-only query must not be treated as empty: result = %+v, err = %v", result, err)
	}
	if calls.Load() != 1 {
		t.Fatalf("NEL-only query calls = %d, want 1", calls.Load())
	}
}

func TestRecallEmptyResultClearsCooldown(t *testing.T) {
	var failMode atomic.Bool
	failMode.Store(true)
	var calls atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls.Add(1)
		if failMode.Load() {
			http.Error(w, "unavailable", http.StatusServiceUnavailable)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = io.WriteString(w, `{"result":{"content":[{"type":"text","text":"No memories found"}]}}`)
	}))
	defer server.Close()

	clock := newTestClock()
	client := newClient(testMemorySettings(server.URL), nil, clientOptions{now: clock.Now})
	first, err := client.RecallDetailed(context.Background(), "session-1", "hello")
	if err != nil || first.Status != domain.MemoryRecallFailed || first.HTTPStatus == nil || *first.HTTPStatus != 503 {
		t.Fatalf("first recall = %+v, err = %v", first, err)
	}
	clock.Advance(15*time.Second + time.Millisecond)
	failMode.Store(false)
	empty, err := client.RecallDetailed(context.Background(), "session-1", "hello")
	if err != nil || empty.Status != domain.MemoryRecallEmpty || empty.Text != "" || empty.Error != nil ||
		empty.HTTPStatus == nil || *empty.HTTPStatus != http.StatusOK {
		t.Fatalf("empty recall = %+v, err = %v", empty, err)
	}
	failMode.Store(true)
	third, err := client.RecallDetailed(context.Background(), "session-1", "hello")
	if err != nil || third.Status != domain.MemoryRecallFailed || third.HTTPStatus == nil || *third.HTTPStatus != 503 {
		t.Fatalf("third recall should not be in cooldown: %+v, err = %v", third, err)
	}
	if calls.Load() != 3 {
		t.Fatalf("calls = %d, want 3", calls.Load())
	}
}

func TestRecallInternalTimeoutMarksFailureAndCoolsDown(t *testing.T) {
	var calls atomic.Int32
	release := make(chan struct{})
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls.Add(1)
		select {
		case <-r.Context().Done():
		case <-release:
		}
	}))
	defer server.Close()
	defer close(release)

	settings := testMemorySettings(server.URL)
	settings.TimeoutMs = 25
	var logs []string
	client := NewClient(settings, func(message string) { logs = append(logs, message) })
	outcomes := make(chan recallOutcome, 1)
	go func() {
		result, err := client.RecallDetailed(context.Background(), "session-1", "慢查询")
		outcomes <- recallOutcome{result: result, err: err}
	}()

	var outcome recallOutcome
	select {
	case outcome = <-outcomes:
	case <-time.After(2 * time.Second):
		t.Fatal("internal recall timeout did not return")
	}
	if outcome.err != nil {
		t.Fatalf("internal timeout should not be returned as caller error: %v", outcome.err)
	}
	result := outcome.result
	if result.Status != domain.MemoryRecallFailed || result.Text != "" || result.HTTPStatus != nil || result.Error == nil {
		t.Fatalf("timeout result = %+v", result)
	}
	underlying, ok := result.Error.(error)
	if !ok || !errors.Is(underlying, context.DeadlineExceeded) {
		t.Fatalf("result.Error = %#v, want DeadlineExceeded", result.Error)
	}
	if calls.Load() != 1 {
		t.Fatalf("calls = %d, want 1", calls.Load())
	}
	if len(logs) != 1 || !strings.Contains(logs[0], "timeout") {
		t.Fatalf("logs = %#v, want one timeout log", logs)
	}

	second, err := client.RecallDetailed(context.Background(), "session-1", "再查一次")
	if err != nil || second.Status != domain.MemoryRecallCooldown || second.DurationMs != 0 || second.HTTPStatus != nil {
		t.Fatalf("cooldown result = %+v, err = %v", second, err)
	}
	if calls.Load() != 1 {
		t.Fatalf("cooldown call reached the server: calls = %d", calls.Load())
	}
}

func TestRecallCallerCancellationPropagatesWithoutBreaker(t *testing.T) {
	var failMode atomic.Bool
	failMode.Store(true)
	var calls atomic.Int32
	started := make(chan struct{}, 1)
	release := make(chan struct{})
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls.Add(1)
		if failMode.Load() {
			select {
			case started <- struct{}{}:
			default:
			}
			select {
			case <-r.Context().Done():
			case <-release:
			}
			return
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = io.WriteString(w, `{"result":{"content":[{"type":"text","text":"still works"}]}}`)
	}))
	defer server.Close()
	defer close(release)

	var logs []string
	client := NewClient(testMemorySettings(server.URL), func(message string) { logs = append(logs, message) })
	ctx, cancel := context.WithCancel(context.Background())
	outcomes := make(chan recallOutcome, 1)
	go func() {
		result, err := client.RecallDetailed(ctx, "session-1", "取消")
		outcomes <- recallOutcome{result: result, err: err}
	}()
	select {
	case <-started:
	case <-time.After(2 * time.Second):
		t.Fatal("recall request did not reach the fake service")
	}
	cancel()
	var outcome recallOutcome
	select {
	case outcome = <-outcomes:
	case <-time.After(2 * time.Second):
		t.Fatal("canceled recall did not return")
	}
	if !errors.Is(outcome.err, context.Canceled) {
		t.Fatalf("caller cancellation error = %v, want context.Canceled", outcome.err)
	}
	if outcome.result.Status != domain.MemoryRecallFailed || outcome.result.Error == nil {
		t.Fatalf("canceled result = %+v", outcome.result)
	}
	underlying, ok := outcome.result.Error.(error)
	if !ok || !errors.Is(underlying, context.Canceled) {
		t.Fatalf("canceled result.Error = %#v", outcome.result.Error)
	}
	if len(logs) != 0 {
		t.Fatalf("caller cancellation should not log a service failure: %#v", logs)
	}

	failMode.Store(false)
	second, err := client.RecallDetailed(context.Background(), "session-1", "继续")
	if err != nil || second.Status != domain.MemoryRecallHit || second.Text == "" {
		t.Fatalf("caller cancellation must not open the breaker: result = %+v, err = %v", second, err)
	}
	if calls.Load() != 2 {
		t.Fatalf("calls = %d, want 2", calls.Load())
	}
}

func TestRecallCooldownAndLogThrottle(t *testing.T) {
	var failMode atomic.Bool
	failMode.Store(true)
	var calls atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls.Add(1)
		if failMode.Load() {
			http.Error(w, "broken", http.StatusInternalServerError)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = io.WriteString(w, `{"result":{"content":[{"type":"text","text":"remembered color"}]}}`)
	}))
	defer server.Close()

	clock := newTestClock()
	var logs []string
	client := newClient(testMemorySettings(server.URL), func(message string) { logs = append(logs, message) }, clientOptions{now: clock.Now})
	call := func() domain.MemoryRecallResult {
		t.Helper()
		result, err := client.RecallDetailed(context.Background(), "session-1", "偏好")
		if err != nil {
			t.Fatalf("RecallDetailed() unexpected error: %v", err)
		}
		return result
	}

	first := call()
	if first.Status != domain.MemoryRecallFailed || first.HTTPStatus == nil || *first.HTTPStatus != 500 || first.Error == nil {
		t.Fatalf("first failure = %+v", first)
	}
	if calls.Load() != 1 || len(logs) != 1 || !strings.Contains(logs[0], "memory search HTTP 500") {
		t.Fatalf("first failure calls=%d logs=%#v", calls.Load(), logs)
	}

	second := call()
	if second.Status != domain.MemoryRecallCooldown || second.DurationMs != 0 || second.HTTPStatus != nil || second.Error != nil {
		t.Fatalf("immediate cooldown = %+v", second)
	}
	if calls.Load() != 1 {
		t.Fatalf("cooldown reached server: calls=%d", calls.Load())
	}

	clock.Advance(10 * time.Second)
	if result := call(); result.Status != domain.MemoryRecallCooldown || calls.Load() != 1 {
		t.Fatalf("ten-second cooldown should still block: %+v, calls=%d", result, calls.Load())
	}

	clock.Advance(5*time.Second + time.Millisecond)
	if result := call(); result.Status != domain.MemoryRecallFailed || result.HTTPStatus == nil || *result.HTTPStatus != 500 {
		t.Fatalf("cooldown expiry call = %+v", result)
	}
	if calls.Load() != 2 || len(logs) != 1 {
		t.Fatalf("log throttle after 15s: calls=%d logs=%#v", calls.Load(), logs)
	}

	clock.Advance(15*time.Second + time.Millisecond)
	failMode.Store(false)
	hit := call()
	if hit.Status != domain.MemoryRecallHit || hit.Text == "" {
		t.Fatalf("successful recovery = %+v", hit)
	}
	if calls.Load() != 3 || len(logs) != 1 {
		t.Fatalf("success count/log mismatch: calls=%d logs=%#v", calls.Load(), logs)
	}

	failMode.Store(true)
	if result := call(); result.Status != domain.MemoryRecallFailed {
		t.Fatalf("failure after success should not be in cooldown: %+v", result)
	}
	if calls.Load() != 4 || len(logs) != 2 {
		t.Fatalf("30-second log repeat mismatch: calls=%d logs=%#v", calls.Load(), logs)
	}
	if result := call(); result.Status != domain.MemoryRecallCooldown {
		t.Fatalf("expected cooldown after new failure: %+v", result)
	}
	if calls.Load() != 4 || len(logs) != 2 {
		t.Fatalf("cooldown after failure mismatch: calls=%d logs=%#v", calls.Load(), logs)
	}

	clock.Advance(30 * time.Second)
	if result := call(); result.Status != domain.MemoryRecallFailed {
		t.Fatalf("third failure after cooldown = %+v", result)
	}
	if calls.Load() != 5 || len(logs) != 3 {
		t.Fatalf("repeated failure after 30s mismatch: calls=%d logs=%#v", calls.Load(), logs)
	}
}

func TestRememberDetailedPayloadAndShutdownWait(t *testing.T) {
	clock := newTestClock()
	received := make(chan capturedRequest, 1)
	release := make(chan struct{})
	var releaseOnce sync.Once
	releaseGate := func() { releaseOnce.Do(func() { close(release) }) }
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, err := io.ReadAll(r.Body)
		if err != nil {
			t.Errorf("read write request: %v", err)
			http.Error(w, "bad request", http.StatusBadRequest)
			return
		}
		clock.Advance(7560 * time.Microsecond)
		received <- capturedRequest{
			Method: r.Method, Path: r.URL.Path,
			ContentType: r.Header.Get("Content-Type"),
			Accept:      r.Header.Get("Accept"), Body: body,
		}
		<-release
		w.Header().Set("Content-Type", "application/json")
		_, _ = io.WriteString(w, `{"success":true,"content_hash":"hash-1"}`)
	}))
	defer server.Close()
	defer releaseGate()

	client := newClient(testMemorySettings(server.URL), nil, clientOptions{now: clock.Now})
	turn := sampleTurn()
	outcomes := make(chan writeOutcome, 1)
	go func() {
		result, err := client.RememberDetailed(turn)
		outcomes <- writeOutcome{result: result, err: err}
	}()

	var request capturedRequest
	select {
	case request = <-received:
	case <-time.After(2 * time.Second):
		t.Fatal("write request did not reach the fake service")
	}
	if request.Method != http.MethodPost || request.Path != "/api/memories" {
		t.Fatalf("write request = %s %s, want POST /api/memories", request.Method, request.Path)
	}
	if request.ContentType != "application/json" || request.Accept != "application/json" {
		t.Fatalf("write headers Content-Type=%q Accept=%q", request.ContentType, request.Accept)
	}

	var payload struct {
		Content    string   `json:"content"`
		Tags       []string `json:"tags"`
		MemoryType string   `json:"memory_type"`
		Metadata   struct {
			Source              string   `json:"source"`
			SessionID           string   `json:"session_id"`
			UserMessageID       string   `json:"user_message_id"`
			AssistantMessageIDs []string `json:"assistant_message_ids"`
			CreatedAt           string   `json:"created_at"`
		} `json:"metadata"`
		ConversationID string `json:"conversation_id"`
	}
	if err := json.Unmarshal(request.Body, &payload); err != nil {
		t.Fatalf("decode write payload: %v", err)
	}
	if payload.Content != FormatMemoryTurn(turn) {
		t.Fatalf("content = %q, want %q", payload.Content, FormatMemoryTurn(turn))
	}
	if !strings.Contains(payload.Content, "主人：主人喜欢蓝色") || !strings.Contains(payload.Content, "大肥鱼：记住啦") {
		t.Fatalf("formatted content missing speaker lines: %q", payload.Content)
	}
	if payload.MemoryType != "observation" || payload.ConversationID != "xder-session:session-1" {
		t.Fatalf("write payload fields mismatch: %+v", payload)
	}
	wantTags := []string{MemorySessionTag("session-1"), MemoryKindTag, "xder:turn:assistant-1"}
	if len(payload.Tags) != len(wantTags) {
		t.Fatalf("tags = %#v, want %#v", payload.Tags, wantTags)
	}
	for i := range wantTags {
		if payload.Tags[i] != wantTags[i] {
			t.Fatalf("tags = %#v, want %#v", payload.Tags, wantTags)
		}
	}
	m := payload.Metadata
	if m.Source != "xder-chat-bot" || m.SessionID != "session-1" || m.UserMessageID != "user-1" || m.CreatedAt != turn.CreatedAt {
		t.Fatalf("metadata mismatch: %+v", m)
	}
	if len(m.AssistantMessageIDs) != 1 || m.AssistantMessageIDs[0] != "assistant-1" {
		t.Fatalf("assistant_message_ids = %#v", m.AssistantMessageIDs)
	}

	shutdownDone := make(chan struct{})
	go func() {
		client.Shutdown()
		close(shutdownDone)
	}()
	select {
	case <-shutdownDone:
		t.Fatal("Shutdown returned before the in-flight write completed")
	case <-time.After(30 * time.Millisecond):
	}
	releaseGate()
	select {
	case <-shutdownDone:
	case <-time.After(2 * time.Second):
		t.Fatal("Shutdown did not return after the write completed")
	}
	var outcome writeOutcome
	select {
	case outcome = <-outcomes:
	case <-time.After(2 * time.Second):
		t.Fatal("RememberDetailed did not return")
	}
	if outcome.err != nil {
		t.Fatalf("RememberDetailed() error = %v", outcome.err)
	}
	result := outcome.result
	if !result.OK || result.Status != "stored" || result.ContentHash != "hash-1" || result.Error != nil {
		t.Fatalf("write result = %+v", result)
	}
	if result.HTTPStatus == nil || *result.HTTPStatus != http.StatusOK {
		t.Fatalf("write HTTPStatus = %v, want 200", result.HTTPStatus)
	}
	if result.DurationMs < 7.5 || result.DurationMs > 7.7 {
		t.Fatalf("write DurationMs = %v, want about 7.6", result.DurationMs)
	}
}

func TestRememberWrapperFallsBackToUserMessageID(t *testing.T) {
	requests := make(chan capturedRequest, 1)
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, err := io.ReadAll(r.Body)
		if err != nil {
			t.Errorf("read fallback request: %v", err)
			http.Error(w, "bad request", http.StatusBadRequest)
			return
		}
		requests <- capturedRequest{Body: body}
		w.Header().Set("Content-Type", "application/json")
		_, _ = io.WriteString(w, `{"success":true}`)
	}))
	defer server.Close()

	turn := sampleTurn()
	turn.AssistantMessageIDs = nil
	client := NewClient(testMemorySettings(server.URL), nil)
	ok, err := client.Remember(turn)
	if err != nil || !ok {
		t.Fatalf("Remember() = (%v, %v), want (true, nil)", ok, err)
	}
	request := <-requests
	var payload struct {
		Tags     []string `json:"tags"`
		Metadata struct {
			AssistantMessageIDs []string `json:"assistant_message_ids"`
		} `json:"metadata"`
	}
	if err := json.Unmarshal(request.Body, &payload); err != nil {
		t.Fatalf("decode fallback payload: %v", err)
	}
	if len(payload.Tags) != 3 || payload.Tags[2] != "xder:turn:user-1" {
		t.Fatalf("fallback tags = %#v", payload.Tags)
	}
	if payload.Metadata.AssistantMessageIDs == nil || len(payload.Metadata.AssistantMessageIDs) != 0 {
		t.Fatalf("assistant_message_ids should be a JSON array, got %#v", payload.Metadata.AssistantMessageIDs)
	}
}

func TestRememberPreflightStatuses(t *testing.T) {
	var calls atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls.Add(1)
		http.Error(w, "unexpected request", http.StatusInternalServerError)
	}))
	defer server.Close()

	disabled := NewClient(Settings{
		Enabled: false, URL: server.URL, MaxResults: 5, MaxChars: 1800, TimeoutMs: 500,
	}, nil)
	result, err := disabled.RememberDetailed(sampleTurn())
	if err != nil || result.OK || result.Status != "disabled" || result.DurationMs != 0 ||
		result.HTTPStatus != nil || result.ContentHash != "" || result.Error != nil {
		t.Fatalf("disabled write result = %+v, err = %v", result, err)
	}

	client := NewClient(testMemorySettings(server.URL), nil)
	turn := sampleTurn()
	turn.AssistantText = " \n\t "
	result, err = client.RememberDetailed(turn)
	if err != nil || result.OK || result.Status != "empty" || result.DurationMs != 0 ||
		result.HTTPStatus != nil || result.ContentHash != "" || result.Error != nil {
		t.Fatalf("empty write result = %+v, err = %v", result, err)
	}
	if ok, err := client.Remember(turn); err != nil || ok {
		t.Fatalf("empty Remember() = (%v, %v)", ok, err)
	}
	if calls.Load() != 0 {
		t.Fatalf("preflight writes reached the server: calls = %d", calls.Load())
	}

	nelTurn := sampleTurn()
	nelTurn.AssistantText = "\u0085"
	result, err = client.RememberDetailed(nelTurn)
	if err != nil || result.Status != "failed" || result.HTTPStatus == nil ||
		*result.HTTPStatus != http.StatusInternalServerError {
		t.Fatalf("NEL-only assistant text must not be treated as empty: result = %+v, err = %v", result, err)
	}
	if calls.Load() != 1 {
		t.Fatalf("NEL-only write calls = %d, want 1", calls.Load())
	}
}

func TestRememberDetailedFailuresTriggerBreaker(t *testing.T) {
	tests := []struct {
		name       string
		statusCode int
		body       string
	}{
		{name: "HTTP non-2xx", statusCode: http.StatusBadGateway, body: "upstream unavailable"},
		{name: "success false", statusCode: http.StatusOK, body: `{"success":false}`},
		{name: "success wrong type", statusCode: http.StatusOK, body: `{"success":"true"}`},
		{name: "malformed JSON", statusCode: http.StatusOK, body: `{`},
		{name: "non-object JSON", statusCode: http.StatusOK, body: `[]`},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			var calls atomic.Int32
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				calls.Add(1)
				w.WriteHeader(tc.statusCode)
				_, _ = io.WriteString(w, tc.body)
			}))
			defer server.Close()

			clock := newTestClock()
			var logs []string
			client := newClient(testMemorySettings(server.URL), func(message string) { logs = append(logs, message) }, clientOptions{now: clock.Now})
			result, err := client.RememberDetailed(sampleTurn())
			if err != nil {
				t.Fatalf("handled write failure returned error: %v", err)
			}
			if result.OK || result.Status != "failed" || result.Error == nil || result.ContentHash != "" {
				t.Fatalf("failed write result = %+v", result)
			}
			if result.HTTPStatus == nil || *result.HTTPStatus != tc.statusCode {
				t.Fatalf("HTTPStatus = %v, want %d", result.HTTPStatus, tc.statusCode)
			}
			if calls.Load() != 1 || len(logs) != 1 {
				t.Fatalf("calls=%d logs=%#v, want 1/1", calls.Load(), logs)
			}

			if ok, simpleErr := client.Remember(sampleTurn()); ok || simpleErr != nil {
				t.Fatalf("Remember() = (%v, %v), want (false, nil) on handled failure", ok, simpleErr)
			}
			if calls.Load() != 2 || len(logs) != 1 {
				t.Fatalf("boolean wrapper calls=%d logs=%#v", calls.Load(), logs)
			}

			recallResult, recallErr := client.RecallDetailed(context.Background(), "session-1", "query")
			if recallErr != nil || recallResult.Status != domain.MemoryRecallCooldown {
				t.Fatalf("write failure did not open recall breaker: %+v, err = %v", recallResult, recallErr)
			}
			if calls.Load() != 2 {
				t.Fatalf("cooldown recall reached server: calls=%d", calls.Load())
			}
		})
	}
}

func TestRememberDetailedWriteTimeout(t *testing.T) {
	var calls atomic.Int32
	release := make(chan struct{})
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls.Add(1)
		select {
		case <-r.Context().Done():
		case <-release:
		}
	}))
	defer server.Close()
	defer close(release)

	var logs []string
	client := newClient(testMemorySettings(server.URL), func(message string) { logs = append(logs, message) }, clientOptions{writeTimeout: 25 * time.Millisecond})
	outcomes := make(chan writeOutcome, 1)
	go func() {
		result, err := client.RememberDetailed(sampleTurn())
		outcomes <- writeOutcome{result: result, err: err}
	}()
	var outcome writeOutcome
	select {
	case outcome = <-outcomes:
	case <-time.After(2 * time.Second):
		t.Fatal("bounded write timeout did not return")
	}
	if outcome.err != nil {
		t.Fatalf("internal write timeout returned error: %v", outcome.err)
	}
	result := outcome.result
	if result.OK || result.Status != "failed" || result.HTTPStatus != nil || result.Error == nil {
		t.Fatalf("timed-out write result = %+v", result)
	}
	underlying, ok := result.Error.(error)
	if !ok || !errors.Is(underlying, context.DeadlineExceeded) {
		t.Fatalf("result.Error = %#v, want DeadlineExceeded", result.Error)
	}
	if len(logs) != 1 || !strings.Contains(logs[0], "timeout") {
		t.Fatalf("logs = %#v, want one timeout log", logs)
	}
	if calls.Load() != 1 {
		t.Fatalf("calls = %d, want 1", calls.Load())
	}

	recallResult, recallErr := client.RecallDetailed(context.Background(), "session-1", "query")
	if recallErr != nil || recallResult.Status != domain.MemoryRecallCooldown || calls.Load() != 1 {
		t.Fatalf("timeout did not open recall breaker: %+v, err = %v, calls = %d", recallResult, recallErr, calls.Load())
	}
}

func TestDefaultWriteTimeout(t *testing.T) {
	client := NewClient(testMemorySettings("http://127.0.0.1:4313"), nil)
	if client.writeTimeout != 5*time.Second {
		t.Fatalf("default write timeout = %v, want 5s", client.writeTimeout)
	}
	if failureCooldown != 15*time.Second || logRepeatInterval != 30*time.Second {
		t.Fatalf("cooldown/log constants = %v/%v", failureCooldown, logRepeatInterval)
	}
}

func TestStatusHealthAndNoBreakerFromFailure(t *testing.T) {
	var healthOK atomic.Bool
	var mcpCalls atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/api/health":
			if r.Method != http.MethodGet {
				t.Errorf("health method = %s, want GET", r.Method)
			}
			if r.Header.Get("Accept") != "application/json" {
				t.Errorf("health Accept = %q", r.Header.Get("Accept"))
			}
			if healthOK.Load() {
				w.WriteHeader(http.StatusNoContent)
			} else {
				http.Error(w, "unhealthy", http.StatusServiceUnavailable)
			}
		case "/mcp":
			mcpCalls.Add(1)
			w.Header().Set("Content-Type", "application/json")
			_, _ = io.WriteString(w, `{"result":{"content":[{"type":"text","text":"available memory"}]}}`)
		default:
			http.NotFound(w, r)
		}
	}))
	defer server.Close()

	healthOK.Store(false)
	client := NewClient(testMemorySettings(server.URL), nil)
	status := client.Status(context.Background())
	if !status.Enabled || status.Available || status.URL != server.URL {
		t.Fatalf("failed health status = %+v", status)
	}
	result, err := client.RecallDetailed(context.Background(), "session-1", "hello")
	if err != nil || result.Status != domain.MemoryRecallHit || !strings.Contains(result.Text, "available memory") {
		t.Fatalf("failed health should not open breaker: %+v, err = %v", result, err)
	}
	if mcpCalls.Load() != 1 {
		t.Fatalf("mcpCalls = %d, want 1", mcpCalls.Load())
	}

	healthOK.Store(true)
	status = client.Status(context.Background())
	if !status.Enabled || !status.Available || status.URL != server.URL {
		t.Fatalf("healthy status = %+v", status)
	}

	disabled := NewClient(Settings{
		Enabled: false, URL: server.URL, MaxResults: 5, MaxChars: 1800, TimeoutMs: 500,
	}, nil)
	status = disabled.Status(context.Background())
	if status.Enabled || status.Available || status.URL != server.URL {
		t.Fatalf("disabled status = %+v", status)
	}
	if mcpCalls.Load() != 1 {
		t.Fatalf("status probes unexpectedly reached MCP: %d", mcpCalls.Load())
	}
}

func TestStatusHealthTimeoutCappedAtOneSecond(t *testing.T) {
	remaining := time.Duration(0)
	transport := roundTripFunc(func(request *http.Request) (*http.Response, error) {
		deadline, ok := request.Context().Deadline()
		if !ok {
			t.Error("health request has no context deadline")
			return nil, errors.New("missing deadline")
		}
		remaining = time.Until(deadline)
		return nil, context.DeadlineExceeded
	})
	settings := testMemorySettings("http://127.0.0.1:4313")
	settings.TimeoutMs = 5000
	client := newClient(settings, nil, clientOptions{httpClient: &http.Client{Transport: transport}})
	status := client.Status(context.Background())
	if !status.Enabled || status.Available {
		t.Fatalf("timed-out health status = %+v", status)
	}
	if remaining <= 500*time.Millisecond || remaining > time.Second {
		t.Fatalf("health deadline remaining = %v, want at most 1s and near it", remaining)
	}
}
