package api

import (
	"bytes"
	"fmt"
	"net/http"
	"testing"

	"xder-chat-bot/server/internal/domain"
)

func TestVoiceAudioUploadReplacementAndRanges(t *testing.T) {
	a := startTestApp(t, t.TempDir(), nil)
	session := newTestSession(t, a)
	events := a.startGeneration(t, session.ID, "Voice test", "").collect(t)
	assistantID := events[len(events)-1].Message.ID
	detail := getTestSession(t, a, session.ID)
	userID := detail.Messages[0].ID

	wav := makePCM16WAV(16000, 1600)
	wavHeader := make(http.Header)
	wavHeader.Set("Content-Type", "audio/wav")

	wrongRole := a.api(t, http.MethodPut, "/messages/"+userID+"/audio", wav, wavHeader)
	if wrongRole.StatusCode != http.StatusBadRequest {
		body := readTestBody(t, wrongRole)
		t.Fatalf("wrong role status = %d, body = %s", wrongRole.StatusCode, body)
	}
	if message := errorMessage(t, wrongRole); message != "Only an assistant message can receive voice output" {
		t.Fatalf("wrong role error = %q", message)
	}
	missingMessage := a.api(t, http.MethodPut, "/messages/"+testUUID(t)+"/audio", wav, wavHeader)
	if missingMessage.StatusCode != http.StatusNotFound {
		body := readTestBody(t, missingMessage)
		t.Fatalf("missing message status = %d, body = %s", missingMessage.StatusCode, body)
	}
	if message := errorMessage(t, missingMessage); message != "Message not found" {
		t.Fatalf("missing message error = %q", message)
	}
	jsonBodyHeader := jsonHeader()
	wrongBody := a.api(t, http.MethodPut, "/messages/"+assistantID+"/audio", []byte(`{"audio":"not a wav"}`), jsonBodyHeader)
	if wrongBody.StatusCode != http.StatusBadRequest {
		body := readTestBody(t, wrongBody)
		t.Fatalf("wrong body status = %d, body = %s", wrongBody.StatusCode, body)
	}
	if message := errorMessage(t, wrongBody); message != "Expected an audio/wav body" {
		t.Fatalf("wrong body error = %q", message)
	}

	upload := a.api(t, http.MethodPut, "/messages/"+assistantID+"/audio", wav, wavHeader)
	if upload.StatusCode != http.StatusOK {
		body := readTestBody(t, upload)
		t.Fatalf("upload status = %d, body = %s", upload.StatusCode, body)
	}
	saved := decodeTestJSON[domain.MessageAudio](t, upload)
	if saved.ID == "" || saved.DurationMs != 100 {
		t.Fatalf("saved audio = %+v, want duration 100", saved)
	}

	getAudio := func(id, rangeHeader string) *http.Response {
		header := make(http.Header)
		if rangeHeader != "" {
			header.Set("Range", rangeHeader)
		}
		return a.api(t, http.MethodGet, "/voice/messages/"+id, nil, header)
	}
	checkAudioHeaders := func(response *http.Response, wantLength int64) {
		t.Helper()
		if got := response.Header.Get("Accept-Ranges"); got != "bytes" {
			t.Fatalf("Accept-Ranges = %q, want bytes", got)
		}
		if got := response.Header.Get("Cache-Control"); got != "private, max-age=3600" {
			t.Fatalf("Cache-Control = %q, want private, max-age=3600", got)
		}
		if got := response.Header.Get("Content-Type"); got != "audio/wav" {
			t.Fatalf("Content-Type = %q, want audio/wav", got)
		}
		if response.ContentLength != wantLength {
			t.Fatalf("Content-Length = %d, want %d", response.ContentLength, wantLength)
		}
	}

	full := getAudio(saved.ID, "")
	if full.StatusCode != http.StatusOK {
		body := readTestBody(t, full)
		t.Fatalf("full audio status = %d, body = %s", full.StatusCode, body)
	}
	checkAudioHeaders(full, int64(len(wav)))
	if body := readTestBody(t, full); !bytes.Equal(body, wav) {
		t.Fatal("full audio response differs from uploaded bytes")
	}

	rangeCases := []struct {
		header string
		start  int
		end    int
	}{
		{"bytes=0-9", 0, 9},
		{"bytes=10-", 10, len(wav) - 1},
		{"bytes=-20", len(wav) - 20, len(wav) - 1},
		{fmt.Sprintf("bytes=5-%d", len(wav)+999), 5, len(wav) - 1},
	}
	for _, testCase := range rangeCases {
		response := getAudio(saved.ID, testCase.header)
		if response.StatusCode != http.StatusPartialContent {
			body := readTestBody(t, response)
			t.Fatalf("range %q status = %d, body = %s", testCase.header, response.StatusCode, body)
		}
		checkAudioHeaders(response, int64(testCase.end-testCase.start+1))
		wantRange := fmt.Sprintf("bytes %d-%d/%d", testCase.start, testCase.end, len(wav))
		if got := response.Header.Get("Content-Range"); got != wantRange {
			t.Fatalf("range %q Content-Range = %q, want %q", testCase.header, got, wantRange)
		}
		if body := readTestBody(t, response); !bytes.Equal(body, wav[testCase.start:testCase.end+1]) {
			t.Fatalf("range %q body mismatch", testCase.header)
		}
	}

	invalidRanges := []string{
		"bytes=999999-1000000",
		"bytes=10-5",
		"bytes=0-1,4-5",
		"items=0-1",
		"bytes=-0",
		"bytes=-",
		"bytes=abc-def",
		"bytes=1-9007199254740992",
	}
	for _, headerValue := range invalidRanges {
		response := getAudio(saved.ID, headerValue)
		body := readTestBody(t, response)
		if response.StatusCode != http.StatusRequestedRangeNotSatisfiable {
			t.Fatalf("invalid range %q status = %d, body = %q", headerValue, response.StatusCode, body)
		}
		if len(body) != 0 {
			t.Fatalf("invalid range %q body = %q, want empty", headerValue, body)
		}
		wantRange := fmt.Sprintf("bytes */%d", len(wav))
		if got := response.Header.Get("Content-Range"); got != wantRange {
			t.Fatalf("invalid range %q Content-Range = %q, want %q", headerValue, got, wantRange)
		}
		if response.ContentLength != 0 {
			t.Fatalf("invalid range %q ContentLength = %d, want 0", headerValue, response.ContentLength)
		}
		if got := response.Header.Get("Accept-Ranges"); got != "bytes" {
			t.Fatalf("invalid range %q Accept-Ranges = %q", headerValue, got)
		}
		if got := response.Header.Get("Cache-Control"); got != "private, max-age=3600" {
			t.Fatalf("invalid range %q Cache-Control = %q", headerValue, got)
		}
	}

	missing := getAudio(testUUID(t), "")
	if missing.StatusCode != http.StatusNotFound {
		_ = missing.Body.Close()
		t.Fatalf("missing audio status = %d, want 404", missing.StatusCode)
	}
	if message := errorMessage(t, missing); message != "Voice audio not found" {
		t.Fatalf("missing audio error = %q", message)
	}
	// Contract decision: /messages/* is matched before the id is parsed, so an id
	// with an invalid shape never matches the route and answers 404, not 400.
	// See docs/known-issues.md.
	malformed := getAudio("not-a-uuid", "")
	if malformed.StatusCode != http.StatusNotFound {
		_ = malformed.Body.Close()
		t.Fatalf("malformed audio id status = %d, want 404", malformed.StatusCode)
	}
	if message := errorMessage(t, malformed); message != "Not found" {
		t.Fatalf("malformed audio id error = %q", message)
	}

	replacementWAV := makePCM16WAV(24000, 4800)
	reupload := a.api(t, http.MethodPut, "/messages/"+assistantID+"/audio", replacementWAV, wavHeader)
	if reupload.StatusCode != http.StatusOK {
		body := readTestBody(t, reupload)
		t.Fatalf("reupload status = %d, body = %s", reupload.StatusCode, body)
	}
	replaced := decodeTestJSON[domain.MessageAudio](t, reupload)
	if replaced.ID == "" || replaced.ID == saved.ID || replaced.DurationMs != 200 {
		t.Fatalf("replacement audio = %+v, previous = %+v", replaced, saved)
	}
	oldAudio := getAudio(saved.ID, "")
	if oldAudio.StatusCode != http.StatusNotFound {
		_ = oldAudio.Body.Close()
		t.Fatalf("old audio status = %d, want 404", oldAudio.StatusCode)
	}
	_ = oldAudio.Body.Close()
	newAudio := getAudio(replaced.ID, "")
	if newAudio.StatusCode != http.StatusOK {
		body := readTestBody(t, newAudio)
		t.Fatalf("replacement audio status = %d, body = %s", newAudio.StatusCode, body)
	}
	if body := readTestBody(t, newAudio); !bytes.Equal(body, replacementWAV) {
		t.Fatal("replacement audio bytes mismatch")
	}
	after := getTestSession(t, a, session.ID)
	var updated *domain.Message
	for index := range after.Messages {
		if after.Messages[index].ID == assistantID {
			updated = &after.Messages[index]
			break
		}
	}
	if updated == nil || updated.Audio == nil || updated.Audio.ID != replaced.ID || updated.Audio.DurationMs != 200 {
		t.Fatalf("message audio after replacement = %+v", updated)
	}
}
