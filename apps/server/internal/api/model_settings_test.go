package api

import (
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"reflect"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"xder-chat-bot/server/internal/domain"
	"xder-chat-bot/server/internal/persona"
)

type recordedChatCall struct {
	Method        string
	Path          string
	Authorization string
	Body          upstreamChatRequest
}

func TestAppProbesPersistsAndKeepsModelOfActiveStream(t *testing.T) {
	var mu sync.Mutex
	calls := make([]recordedChatCall, 0, 4)
	finishFirst := make(chan struct{})
	var finishOnce sync.Once
	finish := func() { finishOnce.Do(func() { close(finishFirst) }) }
	upstream := newUpstreamServer(t, func(w http.ResponseWriter, r *http.Request) {
		raw, _ := io.ReadAll(r.Body)
		var body upstreamChatRequest
		if err := json.Unmarshal(raw, &body); err != nil {
			t.Errorf("decode upstream request: %v", err)
			return
		}
		mu.Lock()
		calls = append(calls, recordedChatCall{
			Method:        r.Method,
			Path:          r.URL.Path,
			Authorization: r.Header.Get("Authorization"),
			Body:          body,
		})
		mu.Unlock()
		w.Header().Set("Content-Type", "text/event-stream")
		writeUpstreamDelta(w, body.Model)
		lastContent := ""
		if len(body.Messages) > 0 {
			lastContent = body.Messages[len(body.Messages)-1].Content
		}
		// User messages reach the model with the server-only send time prefix
		// ([发送时间：…]\n), so the fixture matches the user's own text at the end of
		// the message instead of the whole content.
		if strings.HasSuffix(strings.TrimSpace(lastContent), "Private first chat") {
			flushHTTP(w)
			select {
			case <-finishFirst:
			case <-r.Context().Done():
				return
			}
			writeUpstreamDelta(w, " continued")
		}
		writeUpstreamDone(w)
	})
	t.Cleanup(finish)
	snapshotCalls := func() []recordedChatCall {
		mu.Lock()
		defer mu.Unlock()
		return append([]recordedChatCall(nil), calls...)
	}
	dataDir := t.TempDir()
	a := startTestApp(t, dataDir, nil)
	if settings := decodeTestJSON[domain.ModelSettings](t, a.api(t, http.MethodGet, "/model-settings", nil, nil)); settings.Mode != domain.ModelModeMock || settings.HasAPIKey || settings.BaseURL != "" || settings.Model != "" {
		t.Fatalf("startup model settings = %+v", settings)
	}
	session := newTestSession(t, a)
	a.startGeneration(t, session.ID, "Private history", "").collect(t)

	baseURL := upstream.URL + "/v1/"
	settings := map[string]any{
		"mode":    "openai",
		"baseUrl": baseURL,
		"model":   "first-model",
	}
	apiKey := fmt.Sprintf("probe-%d", len(t.Name()))
	wantAuth := "Bearer " + apiKey
	keyed := map[string]any{
		"mode":    "openai",
		"baseUrl": baseURL,
		"model":   "first-model",
		"apiKey":  apiKey,
	}
	probe := a.requestJSON(t, http.MethodPost, "/model-settings/test", keyed)
	if probe.StatusCode != http.StatusOK {
		body := readTestBody(t, probe)
		t.Fatalf("probe status = %d, body = %s", probe.StatusCode, body)
	}
	if result := decodeTestJSON[map[string]any](t, probe); result["ok"] != true {
		t.Fatalf("probe response = %+v, want ok true", result)
	}
	snapshot := snapshotCalls()
	if len(snapshot) != 1 {
		t.Fatalf("calls after probe = %d, want 1", len(snapshot))
	}
	wantProbe := recordedChatCall{
		Method:        http.MethodPost,
		Path:          "/v1/chat/completions",
		Authorization: wantAuth,
		Body: upstreamChatRequest{
			Model:    "first-model",
			Messages: []domain.ModelMessage{{Role: "user", Content: "Reply with OK only."}},
			Stream:   true,
		},
	}
	if !reflect.DeepEqual(snapshot[0], wantProbe) {
		t.Fatalf("unexpected probe: method=%s path=%s authorizationMatches=%t bodyMatches=%t", snapshot[0].Method, snapshot[0].Path, snapshot[0].Authorization == wantAuth, reflect.DeepEqual(snapshot[0].Body, wantProbe.Body))
	}
	if settings := decodeTestJSON[domain.ModelSettings](t, a.api(t, http.MethodGet, "/model-settings", nil, nil)); settings.Mode != domain.ModelModeMock || settings.HasAPIKey {
		t.Fatalf("probe changed settings: %+v", settings)
	}

	applied := a.requestJSON(t, http.MethodPut, "/model-settings", keyed)
	if applied.StatusCode != http.StatusOK {
		body := readTestBody(t, applied)
		t.Fatalf("save settings status = %d, body = %s", applied.StatusCode, body)
	}
	wantApplied := domain.ModelSettings{Mode: domain.ModelModeOpenAI, BaseURL: baseURL, Model: "first-model", HasAPIKey: true}
	if got := decodeTestJSON[domain.ModelSettings](t, applied); got != wantApplied {
		t.Fatalf("applied settings = %+v, want %+v", got, wantApplied)
	}
	currentResponse := a.api(t, http.MethodGet, "/model-settings", nil, nil)
	if got := currentResponse.Header.Get("Cache-Control"); got != "no-store" {
		t.Fatalf("model settings Cache-Control = %q, want no-store", got)
	}
	if got := decodeTestJSON[domain.ModelSettings](t, currentResponse); got != wantApplied {
		t.Fatalf("current settings = %+v, want %+v", got, wantApplied)
	}
	status := decodeTestJSON[domain.Status](t, a.api(t, http.MethodGet, "/status", nil, nil))
	if status.Mode != domain.ModelModeOpenAI {
		t.Fatalf("status after save = %q, want openai", status.Mode)
	}
	if len(snapshotCalls()) != 1 {
		t.Fatalf("saving settings must not call upstream")
	}

	probeNoKey := a.requestJSON(t, http.MethodPost, "/model-settings/test", settings)
	if probeNoKey.StatusCode != http.StatusOK {
		body := readTestBody(t, probeNoKey)
		t.Fatalf("probe without key status = %d, body = %s", probeNoKey.StatusCode, body)
	}
	if result := decodeTestJSON[map[string]any](t, probeNoKey); result["ok"] != true {
		t.Fatalf("probe without key response = %+v", result)
	}
	if got := snapshotCalls()[1].Authorization; got != "" {
		t.Fatal("probe without a key sent authorization")
	}

	first := a.startGeneration(t, session.ID, "Private first chat", "")
	if start, ok := first.next(t); !ok || start.Type != "start" {
		t.Fatalf("first gen start = %+v", start)
	}
	if modeEvent, ok := first.next(t); !ok || modeEvent.Type != "replyMode" {
		t.Fatalf("first gen replyMode = %+v", modeEvent)
	}
	firstDelta, ok := first.next(t)
	if !ok || firstDelta.Type != "delta" || firstDelta.Text == nil || *firstDelta.Text != "first-model" {
		t.Fatalf("first gen delta = %+v", firstDelta)
	}
	if len(snapshotCalls()) != 3 {
		t.Fatalf("calls after first delta = %d, want 3", len(snapshotCalls()))
	}
	nextSettings := map[string]any{
		"mode":    "openai",
		"baseUrl": baseURL,
		"model":   "next-model",
	}
	nextResponse := a.requestJSON(t, http.MethodPut, "/model-settings", nextSettings)
	if nextResponse.StatusCode != http.StatusOK {
		body := readTestBody(t, nextResponse)
		t.Fatalf("save next settings status = %d, body = %s", nextResponse.StatusCode, body)
	}
	wantNext := domain.ModelSettings{Mode: domain.ModelModeOpenAI, BaseURL: baseURL, Model: "next-model", HasAPIKey: false}
	if got := decodeTestJSON[domain.ModelSettings](t, nextResponse); got != wantNext {
		t.Fatalf("next settings = %+v, want %+v", got, wantNext)
	}
	if len(snapshotCalls()) != 3 {
		t.Fatalf("saving next settings must not call upstream")
	}
	finish()
	firstRest := first.collect(t)
	firstEnd := firstRest[len(firstRest)-1]
	if firstEnd.Message == nil || firstEnd.Message.Status != domain.MessageStatusComplete || firstEnd.Message.Content != "first-model continued" {
		t.Fatalf("first generation end = %+v", firstEnd)
	}
	secondEvents := a.startGeneration(t, session.ID, "Second chat", "").collect(t)
	secondEnd := secondEvents[len(secondEvents)-1]
	if secondEnd.Message == nil || secondEnd.Message.Status != domain.MessageStatusComplete || secondEnd.Message.Content != "next-model" {
		t.Fatalf("second generation end = %+v", secondEnd)
	}

	finalCalls := snapshotCalls()
	if len(finalCalls) != 4 {
		t.Fatalf("total upstream calls = %d, want 4", len(finalCalls))
	}
	firstCall := finalCalls[2]
	if firstCall.Authorization != wantAuth || firstCall.Body.Model != "first-model" || !firstCall.Body.Stream {
		t.Fatalf("unexpected first call: model=%q stream=%t authorizationMatches=%t", firstCall.Body.Model, firstCall.Body.Stream, firstCall.Authorization == wantAuth)
	}
	if firstCall.Body.ReasoningEffort == nil || *firstCall.Body.ReasoningEffort != "low" {
		t.Fatalf("first chat reasoning effort = %v, want low", firstCall.Body.ReasoningEffort)
	}
	// The stored rows keep the raw text, but the model input carries the
	// server-only send time prefix, and the mock echoes exactly that content.
	historyUserContent := storedUserContent(t, a, session.ID, "Private history")
	wantFirstMessages := []domain.ModelMessage{
		{Role: "system", Content: persona.CompanionPersona},
		{Role: "user", Content: historyUserContent},
		{Role: "assistant", Content: "Mock response: " + historyUserContent},
		{Role: "system", Content: persona.TextMessageGuidance},
		{Role: "user", Content: storedUserContent(t, a, session.ID, "Private first chat")},
	}
	if !reflect.DeepEqual(firstCall.Body.Messages, wantFirstMessages) {
		t.Fatalf("first chat messages = %#v, want %#v", firstCall.Body.Messages, wantFirstMessages)
	}
	secondCall := finalCalls[3]
	if secondCall.Authorization != "" || secondCall.Body.Model != "next-model" || !secondCall.Body.Stream {
		t.Fatalf("unexpected second call: model=%q stream=%t hasAuthorization=%t", secondCall.Body.Model, secondCall.Body.Stream, secondCall.Authorization != "")
	}
	if secondCall.Body.ReasoningEffort == nil || *secondCall.Body.ReasoningEffort != "low" {
		t.Fatalf("second chat reasoning effort = %v, want low", secondCall.Body.ReasoningEffort)
	}

	a.close()
	restarted := startTestApp(t, dataDir, nil)
	if got := decodeTestJSON[domain.ModelSettings](t, restarted.api(t, http.MethodGet, "/model-settings", nil, nil)); got != wantNext {
		t.Fatalf("settings after restart = %+v, want %+v", got, wantNext)
	}
	if status := decodeTestJSON[domain.Status](t, restarted.api(t, http.MethodGet, "/status", nil, nil)); status.Mode != domain.ModelModeOpenAI {
		t.Fatalf("status after restart = %q, want openai", status.Mode)
	}
}

func TestAppRestoresSavedModelSettingsAndAPIKeyAfterRestart(t *testing.T) {
	var mu sync.Mutex
	authorizations := make([]string, 0, 1)
	upstream := newUpstreamServer(t, func(w http.ResponseWriter, r *http.Request) {
		_, _ = io.Copy(io.Discard, r.Body)
		mu.Lock()
		authorizations = append(authorizations, r.Header.Get("Authorization"))
		mu.Unlock()
		w.Header().Set("Content-Type", "text/event-stream")
		writeUpstreamDelta(w, "还记得你")
		writeUpstreamDone(w)
	})
	dataDir := t.TempDir()
	a := startTestApp(t, dataDir, nil)
	apiKey := fmt.Sprintf("restart-%d", len(t.Name()))
	saved := map[string]any{
		"mode":    "openai",
		"baseUrl": upstream.URL + "/v1",
		"model":   "remembered-model",
		"apiKey":  apiKey,
	}
	result := a.requestJSON(t, http.MethodPut, "/model-settings", saved)
	if result.StatusCode != http.StatusOK {
		body := readTestBody(t, result)
		t.Fatalf("save status = %d, body = %s", result.StatusCode, body)
	}
	wantSettings := domain.ModelSettings{
		Mode:      domain.ModelModeOpenAI,
		BaseURL:   upstream.URL + "/v1",
		Model:     "remembered-model",
		HasAPIKey: true,
	}
	if got := decodeTestJSON[domain.ModelSettings](t, result); got != wantSettings {
		t.Fatalf("saved settings = %+v, want %+v", got, wantSettings)
	}
	a.close()

	restarted := startTestApp(t, dataDir, nil)
	if got := decodeTestJSON[domain.ModelSettings](t, restarted.api(t, http.MethodGet, "/model-settings", nil, nil)); got != wantSettings {
		t.Fatalf("restored settings = %+v, want %+v", got, wantSettings)
	}
	if status := decodeTestJSON[domain.Status](t, restarted.api(t, http.MethodGet, "/status", nil, nil)); status.Mode != domain.ModelModeOpenAI {
		t.Fatalf("restored status = %q, want openai", status.Mode)
	}
	session := newTestSession(t, restarted)
	events := restarted.startGeneration(t, session.ID, "还记得我吗", "").collect(t)
	end := events[len(events)-1]
	if end.Message == nil || end.Message.Status != domain.MessageStatusComplete || end.Message.Content != "还记得你" {
		t.Fatalf("restored generation end = %+v", end)
	}
	mu.Lock()
	defer mu.Unlock()
	wantAuth := []string{"Bearer " + apiKey}
	if !reflect.DeepEqual(authorizations, wantAuth) {
		t.Fatalf("unexpected authorization after restart (%d calls)", len(authorizations))
	}
}

func TestAppRequestsLowReasoningAndFallsBackWhenRejected(t *testing.T) {
	var mu sync.Mutex
	bodies := make([]map[string]any, 0, 2)
	upstream := newUpstreamServer(t, func(w http.ResponseWriter, r *http.Request) {
		raw, _ := io.ReadAll(r.Body)
		var parsed map[string]any
		if err := json.Unmarshal(raw, &parsed); err != nil {
			t.Errorf("decode request: %v", err)
			return
		}
		mu.Lock()
		bodies = append(bodies, parsed)
		mu.Unlock()
		if _, exists := parsed["reasoning_effort"]; exists {
			w.Header().Set("Content-Type", "application/json")
			w.WriteHeader(http.StatusBadRequest)
			_, _ = io.WriteString(w, `{"error":{"message":"Unsupported parameter"}}`)
			return
		}
		w.Header().Set("Content-Type", "text/event-stream")
		writeUpstreamDelta(w, "默认档位回复")
		writeUpstreamDone(w)
	})
	a := startTestApp(t, t.TempDir(), nil)
	applied := a.requestJSON(t, http.MethodPut, "/model-settings", map[string]any{
		"mode":    "openai",
		"baseUrl": upstream.URL + "/v1",
		"model":   "compat-model",
	})
	if applied.StatusCode != http.StatusOK {
		body := readTestBody(t, applied)
		t.Fatalf("save status = %d, body = %s", applied.StatusCode, body)
	}
	_ = readTestBody(t, applied)
	session := newTestSession(t, a)
	events := a.startGeneration(t, session.ID, "你好", "").collect(t)
	end := events[len(events)-1]
	if end.Message == nil || end.Message.Status != domain.MessageStatusComplete || end.Message.Content != "默认档位回复" {
		t.Fatalf("fallback generation end = %+v", end)
	}
	mu.Lock()
	defer mu.Unlock()
	if len(bodies) != 2 {
		t.Fatalf("upstream attempts = %d, want 2", len(bodies))
	}
	first, second := bodies[0], bodies[1]
	if first["model"] != "compat-model" || first["stream"] != true || first["reasoning_effort"] != "low" {
		t.Fatalf("first upstream body = %+v", first)
	}
	if second["model"] != "compat-model" || second["stream"] != true {
		t.Fatalf("second upstream body = %+v", second)
	}
	if _, exists := second["reasoning_effort"]; exists {
		t.Fatalf("fallback body must omit reasoning_effort: %+v", second)
	}
}

func TestAppSendsCompanionPersonaWithoutStoringIt(t *testing.T) {
	var mu sync.Mutex
	requests := make([]upstreamChatRequest, 0, 2)
	upstream := newUpstreamServer(t, func(w http.ResponseWriter, r *http.Request) {
		raw, _ := io.ReadAll(r.Body)
		var body upstreamChatRequest
		if err := json.Unmarshal(raw, &body); err != nil {
			t.Errorf("decode request: %v", err)
			return
		}
		mu.Lock()
		requests = append(requests, body)
		mu.Unlock()
		w.Header().Set("Content-Type", "text/event-stream")
		writeUpstreamDelta(w, "好呀")
		writeUpstreamDone(w)
	})
	a := startTestApp(t, t.TempDir(), nil)
	applied := a.requestJSON(t, http.MethodPut, "/model-settings", map[string]any{
		"mode":    "openai",
		"baseUrl": upstream.URL + "/v1",
		"model":   "persona-model",
	})
	if applied.StatusCode != http.StatusOK {
		body := readTestBody(t, applied)
		t.Fatalf("save status = %d, body = %s", applied.StatusCode, body)
	}
	_ = readTestBody(t, applied)
	session := newTestSession(t, a)
	a.startGeneration(t, session.ID, "你好", "").collect(t)
	a.startGeneration(t, session.ID, "今天有点累", "").collect(t)
	mu.Lock()
	gotRequests := append([]upstreamChatRequest(nil), requests...)
	mu.Unlock()
	if len(gotRequests) != 2 {
		t.Fatalf("upstream request count = %d, want 2", len(gotRequests))
	}
	// User messages reach the model with the server-only send time prefix; the
	// stored rows themselves keep the raw text.
	firstUserContent := storedUserContent(t, a, session.ID, "你好")
	secondUserContent := storedUserContent(t, a, session.ID, "今天有点累")
	wantFirst := []domain.ModelMessage{
		{Role: "system", Content: persona.CompanionPersona},
		{Role: "system", Content: persona.TextMessageGuidance},
		{Role: "user", Content: firstUserContent},
	}
	wantSecond := []domain.ModelMessage{
		{Role: "system", Content: persona.CompanionPersona},
		{Role: "user", Content: firstUserContent},
		{Role: "assistant", Content: "好呀"},
		{Role: "system", Content: persona.TextMessageGuidance},
		{Role: "user", Content: secondUserContent},
	}
	if !reflect.DeepEqual(gotRequests[0].Messages, wantFirst) {
		t.Fatalf("first messages = %#v, want %#v", gotRequests[0].Messages, wantFirst)
	}
	if !reflect.DeepEqual(gotRequests[1].Messages, wantSecond) {
		t.Fatalf("second messages = %#v, want %#v", gotRequests[1].Messages, wantSecond)
	}
	detail := getTestSession(t, a, session.ID)
	if len(detail.Messages) != 4 {
		t.Fatalf("stored messages = %d, want 4", len(detail.Messages))
	}
	for _, message := range detail.Messages {
		if message.Role == "system" {
			t.Fatalf("stored a system message: %+v", message)
		}
	}
	encoded, err := json.Marshal(detail)
	if err != nil {
		t.Fatalf("encode detail: %v", err)
	}
	if strings.Contains(string(encoded), persona.CompanionPersona) {
		t.Fatal("stored session detail contains the persona prompt")
	}
}

func TestAppRejectsUnsafeModelSettingsWithoutLeakingOrChangingState(t *testing.T) {
	a := startTestApp(t, t.TempDir(), nil)
	secret := fmt.Sprintf("invalid-%d", len(t.Name()))
	validBase := "https://example.invalid/v1"
	valid := func() map[string]any {
		return map[string]any{
			"mode":    "openai",
			"baseUrl": validBase,
			"model":   "example",
			"apiKey":  secret,
		}
	}
	with := func(changes map[string]any) map[string]any {
		payload := valid()
		for key, value := range changes {
			payload[key] = value
		}
		return payload
	}
	rejected := []map[string]any{
		with(map[string]any{"model": " "}),
		with(map[string]any{"apiKey": secret + "\r\ninvalid"}),
		with(map[string]any{"baseUrl": "/v1"}),
		with(map[string]any{"baseUrl": "http://example.invalid/v1"}),
		with(map[string]any{"baseUrl": "https://user:" + secret + "@example.invalid/v1"}),
		with(map[string]any{"baseUrl": "https://@example.invalid/v1"}),
		with(map[string]any{"baseUrl": validBase + "?key=" + secret}),
		with(map[string]any{"baseUrl": validBase + "#" + secret}),
		with(map[string]any{"baseUrl": validBase + "?"}),
		with(map[string]any{"baseUrl": validBase + "#"}),
		with(map[string]any{"mode": "other"}),
		with(map[string]any{"mode": "mock"}),
		with(map[string]any{"apiKey": 123}),
		with(map[string]any{"apiKey": nil}),
	}
	for i, payload := range rejected {
		for _, method := range []string{http.MethodPut, http.MethodPost} {
			suffix := "/model-settings"
			if method == http.MethodPost {
				suffix += "/test"
			}
			response := a.requestJSON(t, method, suffix, payload)
			body := readTestBody(t, response)
			if response.StatusCode != http.StatusBadRequest {
				t.Fatalf("%s %s case %d: status = %d, want 400", method, suffix, i, response.StatusCode)
			}
			var problem domain.ErrorResponse
			if err := json.Unmarshal(body, &problem); err != nil || problem.Error == "" {
				t.Fatalf("%s %s case %d: invalid error response: %v", method, suffix, i, err)
			}
			if strings.Contains(string(body), secret) {
				t.Fatalf("%s %s case %d: response leaked the submitted value", method, suffix, i)
			}
		}
	}
	if got := decodeTestJSON[domain.ModelSettings](t, a.api(t, http.MethodGet, "/model-settings", nil, nil)); got.Mode != domain.ModelModeMock || got.HasAPIKey {
		t.Fatalf("active settings changed after rejected payloads: %+v", got)
	}
	accepted := a.requestJSON(t, http.MethodPut, "/model-settings", valid())
	if accepted.StatusCode != http.StatusOK {
		body := readTestBody(t, accepted)
		t.Fatalf("valid settings status = %d, body = %s", accepted.StatusCode, body)
	}
	want := domain.ModelSettings{Mode: domain.ModelModeOpenAI, BaseURL: validBase, Model: "example", HasAPIKey: true}
	if got := decodeTestJSON[domain.ModelSettings](t, accepted); got != want {
		t.Fatalf("valid settings = %+v, want %+v", got, want)
	}
}

func TestAppKeepsModelSettingsBehindLoopbackAndSameOriginGuards(t *testing.T) {
	a := startTestApp(t, t.TempDir(), nil)
	routes := []struct {
		method string
		suffix string
	}{
		{http.MethodGet, ""},
		{http.MethodPut, ""},
		{http.MethodPost, "/test"},
	}
	for _, route := range routes {
		var body []byte
		var header http.Header
		if route.method != http.MethodGet {
			body = []byte(`{"mode":"mock"}`)
			header = jsonHeader()
		}
		response := a.apiWithHost(t, route.method, "/model-settings"+route.suffix, body, header, "example.invalid")
		if response.StatusCode != http.StatusForbidden {
			_ = response.Body.Close()
			t.Fatalf("invalid host %s %s status = %d, want 403", route.method, route.suffix, response.StatusCode)
		}
		_ = response.Body.Close()

		originHeader := jsonHeader()
		originHeader.Set("Origin", "http://example.invalid")
		response = a.api(t, route.method, "/model-settings"+route.suffix, body, originHeader)
		if response.StatusCode != http.StatusForbidden {
			_ = response.Body.Close()
			t.Fatalf("cross origin %s %s status = %d, want 403", route.method, route.suffix, response.StatusCode)
		}
		_ = response.Body.Close()

		siteHeader := jsonHeader()
		siteHeader.Set("Sec-Fetch-Site", "cross-site")
		response = a.api(t, route.method, "/model-settings"+route.suffix, body, siteHeader)
		if response.StatusCode != http.StatusForbidden {
			_ = response.Body.Close()
			t.Fatalf("cross site %s %s status = %d, want 403", route.method, route.suffix, response.StatusCode)
		}
		_ = response.Body.Close()
	}
	response := a.api(t, http.MethodGet, "/model-settings", nil, nil)
	if response.StatusCode != http.StatusOK {
		_ = response.Body.Close()
		t.Fatalf("same-origin GET status = %d", response.StatusCode)
	}
	if got := response.Header.Get("X-Content-Type-Options"); got != "nosniff" {
		t.Fatalf("X-Content-Type-Options = %q", got)
	}
	if got := response.Header.Get("X-Frame-Options"); got != "DENY" {
		t.Fatalf("X-Frame-Options = %q", got)
	}
	if got := response.Header.Get("Cache-Control"); got != "no-store" {
		t.Fatalf("API Cache-Control = %q", got)
	}
	if got := response.Header.Get("Access-Control-Allow-Origin"); got != "" {
		t.Fatalf("unexpected CORS header %q", got)
	}
	_ = response.Body.Close()
}

func TestAppAllowsSameOriginPrivateLANHostsOnlyWhenEnabled(t *testing.T) {
	a := startTestApp(t, t.TempDir(), func(options *Options) {
		options.AllowLAN = true
	})
	lanHost := "192.168.5.168:4311"
	headers := make(http.Header)
	headers.Set("Origin", "http://"+lanHost)
	headers.Set("Sec-Fetch-Site", "same-origin")
	accepted := a.apiWithHost(t, http.MethodGet, "/model-settings", nil, headers, lanHost)
	if accepted.StatusCode != http.StatusOK {
		_ = accepted.Body.Close()
		t.Fatalf("LAN same-origin status = %d, want 200", accepted.StatusCode)
	}
	_ = accepted.Body.Close()

	secureHeaders := make(http.Header)
	secureHeaders.Set("Origin", "https://"+lanHost)
	secureHeaders.Set("Sec-Fetch-Site", "same-origin")
	secureAccepted := a.apiWithHost(t, http.MethodGet, "/model-settings", nil, secureHeaders, lanHost)
	if secureAccepted.StatusCode != http.StatusOK {
		_ = secureAccepted.Body.Close()
		t.Fatalf("LAN HTTPS origin status = %d, want 200", secureAccepted.StatusCode)
	}
	_ = secureAccepted.Body.Close()

	for _, host := range []string{
		"example.invalid",
		"8.8.8.8:4311",
		"172.15.1.1:4311",
		"172.32.1.1:4311",
		"192.168.5.999:4311",
		"192.168.5.168.evil.test:4311",
		"192.168.5.168:99999",
		"10.0.0.256",
	} {
		rejectedHeaders := make(http.Header)
		rejectedHeaders.Set("Origin", "http://"+host)
		response := a.apiWithHost(t, http.MethodGet, "/model-settings", nil, rejectedHeaders, host)
		if response.StatusCode != http.StatusForbidden {
			_ = response.Body.Close()
			t.Fatalf("host %q status = %d, want 403", host, response.StatusCode)
		}
		_ = response.Body.Close()
	}

	mismatchHeaders := make(http.Header)
	mismatchHeaders.Set("Origin", "http://192.168.5.168:4310")
	mismatchHeaders.Set("Sec-Fetch-Site", "same-origin")
	mismatch := a.apiWithHost(t, http.MethodGet, "/model-settings", nil, mismatchHeaders, lanHost)
	if mismatch.StatusCode != http.StatusForbidden {
		_ = mismatch.Body.Close()
		t.Fatalf("mismatched origin port status = %d, want 403", mismatch.StatusCode)
	}
	_ = mismatch.Body.Close()

	a.close()
	restarted := startTestApp(t, t.TempDir(), nil)
	loopbackHeaders := make(http.Header)
	loopbackHeaders.Set("Origin", "http://"+lanHost)
	rejected := restarted.apiWithHost(t, http.MethodGet, "/model-settings", nil, loopbackHeaders, lanHost)
	if rejected.StatusCode != http.StatusForbidden {
		_ = rejected.Body.Close()
		t.Fatalf("LAN host without AllowLAN status = %d, want 403", rejected.StatusCode)
	}
	_ = rejected.Body.Close()
	loopback := restarted.api(t, http.MethodGet, "/model-settings", nil, nil)
	if loopback.StatusCode != http.StatusOK {
		_ = loopback.Body.Close()
		t.Fatalf("loopback GET status = %d, want 200", loopback.StatusCode)
	}
	_ = loopback.Body.Close()
}

func TestAppSanitizesUpstreamFailuresAndDoesNotFollowRedirects(t *testing.T) {
	secret := fmt.Sprintf("upstream-%d", len(t.Name()))
	var mu sync.Mutex
	paths := make([]string, 0, 3)
	upstream := newUpstreamServer(t, func(w http.ResponseWriter, r *http.Request) {
		_, _ = io.Copy(io.Discard, r.Body)
		mu.Lock()
		paths = append(paths, r.URL.Path)
		mu.Unlock()
		switch r.URL.Path {
		case "/redirect/chat/completions":
			w.Header().Set("Location", "/redirected")
			w.WriteHeader(http.StatusTemporaryRedirect)
		case "/malformed/chat/completions":
			w.Header().Set("Content-Type", "text/event-stream")
			_, _ = io.WriteString(w, "data: malformed "+secret+"\n\n")
		default:
			w.WriteHeader(http.StatusUnauthorized)
			_, _ = io.WriteString(w, "Unauthorized: "+secret)
		}
	})
	a := startTestApp(t, t.TempDir(), nil)
	for _, path := range []string{"denied", "redirect", "malformed"} {
		response := a.requestJSON(t, http.MethodPost, "/model-settings/test", map[string]any{
			"mode":    "openai",
			"baseUrl": upstream.URL + "/" + path,
			"model":   "example",
			"apiKey":  secret,
		})
		body := readTestBody(t, response)
		if response.StatusCode != http.StatusBadGateway {
			t.Fatalf("%s: status = %d, want 502", path, response.StatusCode)
		}
		var problem domain.ErrorResponse
		if err := json.Unmarshal(body, &problem); err != nil || problem.Error != "Model did not return a usable stream" {
			t.Fatalf("%s: unexpected upstream error response: %v", path, err)
		}
		if strings.Contains(string(body), secret) {
			t.Fatalf("%s: response leaked the upstream value", path)
		}
	}
	mu.Lock()
	gotPaths := append([]string(nil), paths...)
	mu.Unlock()
	wantPaths := []string{
		"/denied/chat/completions",
		"/redirect/chat/completions",
		"/malformed/chat/completions",
	}
	if !reflect.DeepEqual(gotPaths, wantPaths) {
		t.Fatalf("upstream paths = %#v, want %#v", gotPaths, wantPaths)
	}
}

func TestAppTimesOutUpstreamThatNeverFinishesProbe(t *testing.T) {
	upstream := newUpstreamServer(t, func(w http.ResponseWriter, r *http.Request) {
		_, _ = io.Copy(io.Discard, r.Body)
		w.Header().Set("Content-Type", "text/event-stream")
		w.WriteHeader(http.StatusOK)
		writeUpstreamDelta(w, "partial")
		flushHTTP(w)
		select {
		case <-r.Context().Done():
		case <-time.After(10 * time.Second):
		}
	})
	a := startTestApp(t, t.TempDir(), nil)
	response := a.requestJSON(t, http.MethodPost, "/model-settings/test", map[string]any{
		"mode":    "openai",
		"baseUrl": upstream.URL,
		"model":   "example",
	})
	body := readTestBody(t, response)
	if response.StatusCode != http.StatusGatewayTimeout {
		t.Fatalf("timeout status = %d, body = %s, want 504", response.StatusCode, body)
	}
	var problem domain.ErrorResponse
	if err := json.Unmarshal(body, &problem); err != nil || problem.Error != "Model connection timed out" {
		t.Fatalf("timeout error = %s (decode err %v)", body, err)
	}
}

func TestAppRequiresUpstreamDoneInsteadOfBareEOF(t *testing.T) {
	var complete atomic.Bool
	complete.Store(true)
	upstream := newUpstreamServer(t, func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost || r.URL.Path != "/v1/chat/completions" {
			w.WriteHeader(http.StatusNotFound)
			return
		}
		_, _ = io.Copy(io.Discard, r.Body)
		w.Header().Set("Content-Type", "text/event-stream")
		writeUpstreamDelta(w, "Example")
		if complete.Load() {
			writeUpstreamDone(w)
		}
	})
	cfg := openAITestConfig(t, upstream.URL+"/v1/", "test-model", "")
	a := startTestApp(t, t.TempDir(), func(options *Options) {
		options.InitialModel = cfg
	})
	if status := decodeTestJSON[domain.Status](t, a.api(t, http.MethodGet, "/status", nil, nil)); status.Mode != domain.ModelModeOpenAI {
		t.Fatalf("status mode = %q, want openai", status.Mode)
	}
	session := newTestSession(t, a)
	for _, wantStatus := range []domain.MessageStatus{domain.MessageStatusComplete, domain.MessageStatusFailed} {
		events := a.startGeneration(t, session.ID, "test", "").collect(t)
		end := events[len(events)-1]
		if end.Message == nil || end.Message.Status != wantStatus || end.Message.Content != "Example" {
			t.Fatalf("EOF case %q end = %+v", wantStatus, end.Message)
		}
		complete.Store(false)
	}
}

// 模型接入按人物保存：第二个人物开始使用自己的接入后，默认人物的配置与状态都不受影响。
func TestAppScopesModelSettingsPerCharacter(t *testing.T) {
	var mu sync.Mutex
	usedModels := make([]string, 0, 2)
	upstream := newUpstreamServer(t, func(w http.ResponseWriter, r *http.Request) {
		raw, _ := io.ReadAll(r.Body)
		var body upstreamChatRequest
		_ = json.Unmarshal(raw, &body)
		mu.Lock()
		usedModels = append(usedModels, body.Model)
		mu.Unlock()
		w.Header().Set("Content-Type", "text/event-stream")
		writeUpstreamDelta(w, body.Model)
		writeUpstreamDone(w)
	})
	dataDir := t.TempDir()
	a := startTestApp(t, dataDir, nil)
	encode := func(payload any) []byte {
		raw, err := json.Marshal(payload)
		if err != nil {
			t.Fatalf("encode payload: %v", err)
		}
		return raw
	}

	created := a.requestJSON(t, http.MethodPost, "/characters", map[string]any{"name": "第二个人物", "slug": "second-character"})
	if created.StatusCode != http.StatusCreated {
		body := readTestBody(t, created)
		t.Fatalf("create character status = %d, body = %s", created.StatusCode, body)
	}
	second := decodeTestJSON[domain.Character](t, created)
	if second.ID == "" || second.ID == domain.DefaultCharacterID {
		t.Fatalf("created character = %+v, want a distinct id", second)
	}
	secondHeader := func() http.Header {
		header := jsonHeader()
		header.Set("X-Xder-Character-Id", second.ID)
		return header
	}

	// 第二个人物还没有保存过模型接入：回落到启动默认（mock），不会读到默认人物的配置。
	if got := decodeTestJSON[domain.ModelSettings](t, a.api(t, http.MethodGet, "/model-settings", nil, secondHeader())); got.Mode != domain.ModelModeMock || got.HasAPIKey {
		t.Fatalf("second character initial settings = %+v, want mock", got)
	}
	if got := decodeTestJSON[domain.Status](t, a.api(t, http.MethodGet, "/status", nil, secondHeader())); got.Mode != domain.ModelModeMock {
		t.Fatalf("second character initial status = %q, want mock", got.Mode)
	}

	defaultPayload := map[string]any{"mode": "openai", "baseUrl": upstream.URL + "/v1", "model": "default-model"}
	if saved := a.requestJSON(t, http.MethodPut, "/model-settings", defaultPayload); saved.StatusCode != http.StatusOK {
		body := readTestBody(t, saved)
		t.Fatalf("save default character settings status = %d, body = %s", saved.StatusCode, body)
	}
	// 第二个人物在默认人物保存后仍然是 mock：两边互不影响。
	if got := decodeTestJSON[domain.ModelSettings](t, a.api(t, http.MethodGet, "/model-settings", nil, secondHeader())); got.Mode != domain.ModelModeMock || got.Model != "" {
		t.Fatalf("second character settings after default save = %+v, want mock", got)
	}

	secondPayload := map[string]any{"mode": "openai", "baseUrl": upstream.URL + "/v1", "model": "second-model", "apiKey": fmt.Sprintf("second-%d", len(t.Name()))}
	if saved := a.api(t, http.MethodPut, "/model-settings", encode(secondPayload), secondHeader()); saved.StatusCode != http.StatusOK {
		body := readTestBody(t, saved)
		t.Fatalf("save second character settings status = %d, body = %s", saved.StatusCode, body)
	}
	wantDefault := domain.ModelSettings{Mode: domain.ModelModeOpenAI, BaseURL: upstream.URL + "/v1", Model: "default-model"}
	if got := decodeTestJSON[domain.ModelSettings](t, a.api(t, http.MethodGet, "/model-settings", nil, nil)); got != wantDefault {
		t.Fatalf("default character settings = %+v, want %+v", got, wantDefault)
	}
	wantSecond := domain.ModelSettings{Mode: domain.ModelModeOpenAI, BaseURL: upstream.URL + "/v1", Model: "second-model", HasAPIKey: true}
	if got := decodeTestJSON[domain.ModelSettings](t, a.api(t, http.MethodGet, "/model-settings", nil, secondHeader())); got != wantSecond {
		t.Fatalf("second character settings = %+v, want %+v", got, wantSecond)
	}
	if got := decodeTestJSON[domain.Status](t, a.api(t, http.MethodGet, "/status", nil, nil)); got.Mode != domain.ModelModeOpenAI {
		t.Fatalf("default character status = %q, want openai", got.Mode)
	}
	if got := decodeTestJSON[domain.Status](t, a.api(t, http.MethodGet, "/status", nil, secondHeader())); got.Mode != domain.ModelModeOpenAI {
		t.Fatalf("second character status = %q, want openai", got.Mode)
	}

	// 每个角色的运行时各自持有自己的适配器，没有共享同一个。
	if got := a.app.modelFor(domain.DefaultCharacterID).config.Model; got != "default-model" {
		t.Fatalf("default character adapter model = %q", got)
	}
	if got := a.app.modelFor(second.ID).config.Model; got != "second-model" {
		t.Fatalf("second character adapter model = %q", got)
	}
	if saved, err := a.app.store.GetModelSettings(second.ID); err != nil || saved == nil || saved.Model != "second-model" {
		t.Fatalf("unexpected saved model for second character: present=%t err=%v", saved != nil, err)
	}

	// 默认人物的会话只用默认人物的模型。
	session := newTestSession(t, a)
	a.startGeneration(t, session.ID, "你好", "").collect(t)
	mu.Lock()
	got := append([]string(nil), usedModels...)
	mu.Unlock()
	if !reflect.DeepEqual(got, []string{"default-model"}) {
		t.Fatalf("default character upstream models = %v, want [default-model]", got)
	}

	a.close()
	restarted := startTestApp(t, dataDir, nil)
	if got := decodeTestJSON[domain.ModelSettings](t, restarted.api(t, http.MethodGet, "/model-settings", nil, nil)); got != wantDefault {
		t.Fatalf("default character settings after restart = %+v, want %+v", got, wantDefault)
	}
	if got := decodeTestJSON[domain.ModelSettings](t, restarted.api(t, http.MethodGet, "/model-settings", nil, secondHeader())); got != wantSecond {
		t.Fatalf("second character settings after restart = %+v, want %+v", got, wantSecond)
	}
}
