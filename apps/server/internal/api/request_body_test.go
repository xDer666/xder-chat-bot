package api

import (
	"bytes"
	"net/http"
	"net/http/httptest"
	"testing"

	"xder-chat-bot/server/internal/domain"
)

func TestAPIBodyParserPrecedenceMatchesFastify(t *testing.T) {
	a := startTestApp(t, t.TempDir(), nil)
	session := newTestSession(t, a)
	events := a.startGeneration(t, session.ID, "Body parser", "").collect(t)
	assistantID := events[len(events)-1].Message.ID
	stopPath := "/sessions/" + session.ID + "/generations/" + testUUID(t) + "/stop"
	settingsPath := "/sessions/" + session.ID + "/settings"
	wav := makePCM16WAV(16000, 0)

	withHeader := func(contentType string) http.Header {
		header := make(http.Header)
		header.Set("Content-Type", contentType)
		return header
	}
	expect := func(method, path, contentType string, body []byte, status int, message string) {
		t.Helper()
		var header http.Header
		if contentType != "" {
			header = withHeader(contentType)
		}
		response := a.api(t, method, path, body, header)
		expectJSONError(t, response, status, message)
	}

	// The global parser runs before route/handler checks: malformed JSON wins
	// over the audio handler's Buffer check, while a valid JSON object reaches
	// the handler and is rejected there as a non-Buffer body.
	expect(http.MethodPut, "/messages/"+assistantID+"/audio", "application/json", []byte("{\"broken\""), http.StatusBadRequest, "Invalid request")
	expect(http.MethodPut, "/messages/"+assistantID+"/audio", "application/json", []byte{}, http.StatusBadRequest, "Invalid request")
	expect(http.MethodPut, "/messages/"+assistantID+"/audio", "image/png", []byte("not audio"), http.StatusUnsupportedMediaType, "Invalid request")
	expect(http.MethodPut, "/messages/"+assistantID+"/audio", "text/plain", []byte("not audio"), http.StatusBadRequest, "Expected an audio/wav body")

	// Body-less handlers still pass through the parser, so malformed JSON or
	// unregistered media types are rejected there, while valid parsed bodies
	// are ignored as in Fastify.
	expect(http.MethodPost, "/voice/prepare", "application/json", []byte("{\"broken\""), http.StatusBadRequest, "Invalid request")
	expect(http.MethodPost, "/voice/prepare", "image/png", []byte("png"), http.StatusUnsupportedMediaType, "Invalid request")
	prepare := a.api(t, http.MethodPost, "/voice/prepare", []byte("{}"), withHeader("application/json"))
	if prepare.StatusCode != http.StatusOK {
		body := readTestBody(t, prepare)
		t.Fatalf("prepare with valid ignored JSON status = %d, body = %s", prepare.StatusCode, body)
	}
	_ = decodeTestJSON[domain.VoiceStatus](t, prepare)

	expect(http.MethodPost, stopPath, "application/json", []byte("{\"broken\""), http.StatusBadRequest, "Invalid request")
	expect(http.MethodPost, stopPath, "application/json", []byte{}, http.StatusBadRequest, "Invalid request")
	expect(http.MethodPost, stopPath, "image/png", []byte("png"), http.StatusUnsupportedMediaType, "Invalid request")
	expect(http.MethodPost, stopPath, "", []byte("{}"), http.StatusUnsupportedMediaType, "Invalid request")
	ignoredJSONStop := a.api(t, http.MethodPost, stopPath, []byte("{\"ignored\":true}"), withHeader("application/json"))
	if ignoredJSONStop.StatusCode != http.StatusOK {
		body := readTestBody(t, ignoredJSONStop)
		t.Fatalf("stop with valid ignored JSON status = %d, body = %s", ignoredJSONStop.StatusCode, body)
	}
	if result := decodeTestJSON[domain.StopResult](t, ignoredJSONStop); result.Stopping {
		t.Fatal("stop with ignored JSON body unexpectedly stopped a generation")
	}
	bufferStop := a.api(t, http.MethodPost, stopPath, wav, withHeader("audio/wav"))
	if bufferStop.StatusCode != http.StatusOK {
		body := readTestBody(t, bufferStop)
		t.Fatalf("stop with audio/wav buffer status = %d, body = %s", bufferStop.StatusCode, body)
	}
	if result := decodeTestJSON[domain.StopResult](t, bufferStop); result.Stopping {
		t.Fatal("stop with audio/wav buffer unexpectedly stopped a generation")
	}

	// JSON schema endpoints accept only parsed JSON values; Buffers and text
	// bodies fail schema validation with 400 Invalid request, not 415.
	expect(http.MethodPut, settingsPath, "audio/wav", wav, http.StatusBadRequest, "Invalid request")
	expect(http.MethodPut, settingsPath, "text/plain", []byte("{\"contextWindowTokens\":100000}"), http.StatusBadRequest, "Invalid request")
	expect(http.MethodPut, settingsPath, "application/vnd.api+json", []byte("{\"contextWindowTokens\":100000}"), http.StatusUnsupportedMediaType, "Invalid request")

	expect(http.MethodPost, "/voice/transcribe", "application/json", []byte("{\"broken\""), http.StatusBadRequest, "Invalid request")
	expect(http.MethodPost, "/sessions", "application/json", []byte("{\"broken\""), http.StatusBadRequest, "Invalid request")
	expect(http.MethodPost, "/sessions", "audio/wav", wav, http.StatusBadRequest, "Session creation takes no body")

	// Routing wins over body parsing: unknown paths and wrong methods return
	// 404 without interpreting malformed JSON, unsupported media types, or an
	// oversized payload.
	expect(http.MethodPost, "/does-not-exist", "application/json", []byte("{\"broken\""), http.StatusNotFound, "Not found")
	expect(http.MethodPost, "/does-not-exist", "image/png", []byte("png"), http.StatusNotFound, "Not found")
	expect(http.MethodPost, "/status", "application/json", []byte("{\"broken\""), http.StatusNotFound, "Not found")
	expect(http.MethodPost, "/status", "image/png", []byte("png"), http.StatusNotFound, "Not found")
	expect(http.MethodDelete, "/sessions", "application/json", []byte("{\"broken\""), http.StatusNotFound, "Not found")
	expect(http.MethodPost, settingsPath, "application/json", []byte("{\"broken\""), http.StatusNotFound, "Not found")

	oversized := bytes.Repeat([]byte("a"), int(defaultJSONBodyLimit)+1)
	directRequest := httptest.NewRequest(http.MethodPost, domain.APIPrefix+"/does-not-exist", bytes.NewReader(oversized))
	directRequest.Host = "localhost"
	directRequest.Header.Set("Content-Type", "application/json")
	recorder := httptest.NewRecorder()
	a.app.Handler().ServeHTTP(recorder, directRequest)
	if recorder.Code != http.StatusNotFound {
		t.Fatalf("oversized unknown-route status = %d, want 404", recorder.Code)
	}
	if message := errorMessage(t, recorder.Result()); message != "Not found" {
		t.Fatalf("oversized unknown-route error = %q", message)
	}
}
