package api

import (
	"encoding/json"
	"net/http"
	"strings"
	"testing"

	"xder-chat-bot/server/internal/domain"
)

func expectJSONError(t *testing.T, response *http.Response, wantStatus int, wantMessage string) {
	t.Helper()
	body := readTestBody(t, response)
	if response.StatusCode != wantStatus {
		t.Fatalf("status = %d, want %d, body = %s", response.StatusCode, wantStatus, body)
	}
	var problem domain.ErrorResponse
	if err := json.Unmarshal(body, &problem); err != nil {
		t.Fatalf("decode error body %q: %v", body, err)
	}
	if wantMessage != "" && problem.Error != wantMessage {
		t.Fatalf("error = %q, want %q", problem.Error, wantMessage)
	}
	if problem.Error == "" {
		t.Fatal("error message is empty")
	}
}

func TestAPIRejectsUnknownFieldsTrailingJSONAndWrongTypes(t *testing.T) {
	a := startTestApp(t, t.TempDir(), nil)
	session := newTestSession(t, a)
	validID := testUUID(t)

	generationCases := []string{
		`{"content":"hi","generationId":"` + validID + `","extra":true}`,
		`{"content":"hi","generationId":"` + validID + `"}{"content":"second"}`,
		`{"content":"hi","generationId":"` + validID + `"} trailing`,
		`{"content":5,"generationId":"` + validID + `"}`,
		`{"content":"","generationId":"` + validID + `"}`,
		`{"content":"hi"}`,
		`{"content":"hi","generationId":"` + strings.ToUpper(validID) + `"}`,
		`{"content":"hi","generationId":"` + validID + `","voice":"true"}`,
		`{"content":"hi","generationId":"` + validID + `","voice":null}`,
		`{"content":"hi","generationId":"` + validID + `","audioBase64":""}`,
		`{"content":"hi","generationId":"` + validID + `","speakerId":"user-01"}`,
		`{"content":"hi","generationId":"` + validID + `","speakerId":"user-0"}`,
		`{"content":"hi","generationId":"` + validID + `","speakerId":1}`,
		`{"content":"hi","generationId":"` + validID + `","speakerName":"` + strings.Repeat("a", 81) + `"}`,
		`[]`,
		`null`,
		``,
	}
	for _, raw := range generationCases {
		response := a.api(t, http.MethodPost, "/sessions/"+session.ID+"/generations", []byte(raw), jsonHeader())
		expectJSONError(t, response, http.StatusBadRequest, "Invalid request")
	}
	if detail := getTestSession(t, a, session.ID); len(detail.Messages) != 0 {
		t.Fatalf("invalid generation bodies persisted messages: %+v", detail.Messages)
	}

	bodySession := a.requestJSON(t, http.MethodPost, "/sessions", map[string]any{})
	expectJSONError(t, bodySession, http.StatusBadRequest, "Session creation takes no body")
	sessions := decodeTestJSON[[]domain.Session](t, a.api(t, http.MethodGet, "/sessions", nil, nil))
	if len(sessions) != 1 {
		t.Fatalf("session with rejected body was created: %+v", sessions)
	}

	settingCases := []string{
		`{"contextWindowTokens":100000,"extra":true}`,
		`{"contextWindowTokens":"100000"}`,
		`{"contextWindowTokens":100000.5}`,
		`{"contextWindowTokens":null}`,
		`{"contextWindowTokens":7999}`,
		`{"contextWindowTokens":2000001}`,
		`{}`,
		`null`,
		`[]`,
	}
	for _, raw := range settingCases {
		response := a.api(t, http.MethodPut, "/sessions/"+session.ID+"/settings", []byte(raw), jsonHeader())
		expectJSONError(t, response, http.StatusBadRequest, "Invalid request")
	}
	for _, tokens := range []int{domain.MinContextWindowTokens, domain.MaxContextWindowTokens} {
		response := a.requestJSON(t, http.MethodPut, "/sessions/"+session.ID+"/settings", map[string]any{"contextWindowTokens": tokens})
		if response.StatusCode != http.StatusOK {
			body := readTestBody(t, response)
			t.Fatalf("valid contextWindowTokens %d status = %d, body = %s", tokens, response.StatusCode, body)
		}
		if got := decodeTestJSON[domain.SessionSettings](t, response); got.ContextWindowTokens != tokens {
			t.Fatalf("saved contextWindowTokens = %d, want %d", got.ContextWindowTokens, tokens)
		}
	}

	modelCases := []string{
		`{"mode":"mock","extra":true}`,
		`{"mode":"mock","apiKey":null}`,
		`{"mode":"openai","baseUrl":"https://example.invalid","model":"m","extra":1}`,
		`{"mode":"openai","baseUrl":"https://example.invalid","model":"m","apiKey":null}`,
		`{"mode":"openai","baseUrl":5,"model":"m"}`,
		`{"mode":"openai","baseUrl":"https://example.invalid","model":null}`,
	}
	for _, raw := range modelCases {
		for _, method := range []string{http.MethodPut, http.MethodPost} {
			suffix := "/model-settings"
			if method == http.MethodPost {
				suffix += "/test"
			}
			response := a.api(t, method, suffix, []byte(raw), jsonHeader())
			expectJSONError(t, response, http.StatusBadRequest, "Invalid request")
		}
	}

	voiceCases := []struct {
		path string
		raw  string
	}{
		{"/voice/tts", `{"text":"hi","extra":1}`},
		{"/voice/tts", `{"text":"hi","seed":"42"}`},
		{"/voice/tts", `{"text":"hi","seed":-1}`},
		{"/voice/tts", `{"text":"hi","seed":2147483648}`},
		{"/voice/tts", `{"text":""}`},
		{"/voice/tts", `{"text":"hi","instruction":null}`},
		{"/voice/voices", `{"refText":"x","audioBase64":"x","extra":1}`},
		{"/voice/voices", `{"refText":"","audioBase64":"x"}`},
		{"/voice/voices", `{"refText":"x","audioBase64":5}`},
	}
	for _, testCase := range voiceCases {
		response := a.api(t, http.MethodPost, testCase.path, []byte(testCase.raw), jsonHeader())
		expectJSONError(t, response, http.StatusBadRequest, "Invalid request")
	}
	transcribeJSON := a.api(t, http.MethodPost, "/voice/transcribe", []byte(`{}`), jsonHeader())
	expectJSONError(t, transcribeJSON, http.StatusBadRequest, "Expected an audio/wav body")

	unsupported := make(http.Header)
	unsupported.Set("Content-Type", "image/png")
	response := a.api(t, http.MethodPut, "/sessions/"+session.ID+"/settings", []byte(`{"contextWindowTokens":100000}`), unsupported)
	expectJSONError(t, response, http.StatusUnsupportedMediaType, "Invalid request")
}
