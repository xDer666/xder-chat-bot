package api

import (
	"bytes"
	"context"
	"encoding/base64"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"xder-chat-bot/server/internal/domain"
	"xder-chat-bot/server/internal/voice"
)

func TestVoiceStatusDefaultsAndActiveVoiceID(t *testing.T) {
	t.Setenv("XDER_VOICE_ID", "")
	t.Setenv("XDER_BREEZE_SERVER", "")
	t.Setenv("XDER_BREEZE_MODEL", "")
	t.Setenv("XDER_BREEZE_VOICES", "")
	t.Setenv("XDER_ASR_MODEL_DIR", "")
	voiceRoot := filepath.Join(t.TempDir(), "voice")
	a := startTestApp(t, t.TempDir(), func(options *Options) {
		options.VoiceRoot = voiceRoot
	})
	status := decodeTestJSON[domain.VoiceStatus](t, a.api(t, http.MethodGet, "/voice/status", nil, nil))
	if status.Breeze.State != domain.VoiceStateMissing || status.ASR.State != domain.VoiceStateMissing {
		t.Fatalf("missing voice engines state = %+v", status)
	}
	if status.Defaults.Instruction != voice.Defaults.Instruction || status.Defaults.Seed != voice.Defaults.Seed {
		t.Fatalf("voice defaults = %+v, want instruction/seed from voice.Defaults", status.Defaults)
	}
	if status.Defaults.VoiceID != "" {
		t.Fatalf("voiceId = %q without a .breeze file, want omitted/empty", status.Defaults.VoiceID)
	}
	voiceDir := filepath.Join(voiceRoot, "breeze", "voices")
	if err := os.MkdirAll(voiceDir, 0o755); err != nil {
		t.Fatalf("create voice dir: %v", err)
	}
	if err := os.WriteFile(filepath.Join(voiceDir, voice.DefaultVoiceID+".breeze"), []byte("voice"), 0o644); err != nil {
		t.Fatalf("write active voice: %v", err)
	}
	withVoice := decodeTestJSON[domain.VoiceStatus](t, a.api(t, http.MethodGet, "/voice/status", nil, nil))
	if withVoice.Defaults.VoiceID != voice.DefaultVoiceID {
		t.Fatalf("voiceId = %q, want %q", withVoice.Defaults.VoiceID, voice.DefaultVoiceID)
	}
	prepare := a.api(t, http.MethodPost, "/voice/prepare", nil, nil)
	if prepare.StatusCode != http.StatusOK {
		body := readTestBody(t, prepare)
		t.Fatalf("prepare status = %d, body = %s", prepare.StatusCode, body)
	}
	prepared := decodeTestJSON[domain.VoiceStatus](t, prepare)
	if prepared.Defaults.VoiceID != voice.DefaultVoiceID || prepared.Defaults.Instruction != voice.Defaults.Instruction || prepared.Defaults.Seed != voice.Defaults.Seed {
		t.Fatalf("prepare returned unexpected status: %+v", prepared)
	}
}

func TestVoiceTranscribeValidationAndEmptyWAV(t *testing.T) {
	a := startTestApp(t, t.TempDir(), nil)

	jsonResponse := a.api(t, http.MethodPost, "/voice/transcribe", []byte(`{}`), jsonHeader())
	expectJSONError(t, jsonResponse, http.StatusBadRequest, "Expected an audio/wav body")

	wavHeader := make(http.Header)
	wavHeader.Set("Content-Type", "audio/wav")
	invalid := a.api(t, http.MethodPost, "/voice/transcribe", []byte("RIFF"), wavHeader)
	expectJSONError(t, invalid, http.StatusBadRequest, "不是有效的 WAV 音频")

	wrongRate := a.api(t, http.MethodPost, "/voice/transcribe", makePCM16WAV(24000, 1), wavHeader)
	expectJSONError(t, wrongRate, http.StatusBadRequest, "仅支持 16000 Hz 单声道 16-bit PCM WAV")

	empty := a.api(t, http.MethodPost, "/voice/transcribe", makePCM16WAV(16000, 0), wavHeader)
	if empty.StatusCode != http.StatusOK {
		body := readTestBody(t, empty)
		t.Fatalf("empty WAV status = %d, body = %s", empty.StatusCode, body)
	}
	result := decodeTestJSON[domain.VoiceTranscription](t, empty)
	if result.Text != "" || result.ElapsedMs != 0 || result.SpeakerID != "" || result.SpeakerName != "" {
		t.Fatalf("empty WAV transcription = %+v, want text empty and elapsedMs 0", result)
	}
}

func TestDecodeNodeBase64MatchesBufferFromSemantics(t *testing.T) {
	payload := []byte{0xfb, 0xff, 0xbe, 0xef, 0x00, 0x10, 0x80, 0x7f}
	standard := base64.StdEncoding.EncodeToString(payload)
	urlSafe := base64.RawURLEncoding.EncodeToString(payload)
	for _, value := range []string{
		standard,
		urlSafe,
		strings.NewReplacer("+", "-", "/", "_").Replace(strings.TrimRight(standard, "=")),
		urlSafe[:3] + "\n!@#$%^*" + urlSafe[3:],
		standard + "====ignored-after-first-padding",
	} {
		if got := decodeNodeBase64(value); !bytes.Equal(got, payload) {
			t.Fatalf("decodeNodeBase64(%q) = %x, want %x", value, got, payload)
		}
	}
	if got := decodeNodeBase64("TQ==SGVsbG8="); string(got) != "M" {
		t.Fatalf("padding stop result = %q, want M", got)
	}
	if got := decodeNodeBase64("!!!!"); len(got) != 0 {
		t.Fatalf("invalid-only base64 returned %x", got)
	}
}

func TestBackgroundPrepareTasksAreCanceledAndRefusedAfterClose(t *testing.T) {
	a := startTestApp(t, t.TempDir(), nil)
	started := make(chan struct{})
	stopped := make(chan struct{})
	accepted := a.app.startBackgroundTask(func(ctx context.Context) {
		close(started)
		<-ctx.Done()
		close(stopped)
	})
	if !accepted {
		t.Fatal("background prepare task was refused before Close")
	}
	select {
	case <-started:
	case <-time.After(2 * time.Second):
		t.Fatal("background prepare task did not start")
	}
	closed := make(chan error, 1)
	go func() { closed <- a.app.Close() }()
	select {
	case <-stopped:
	case <-time.After(2 * time.Second):
		t.Fatal("Close did not cancel the background prepare task")
	}
	select {
	case err := <-closed:
		if err != nil {
			t.Fatalf("Close: %v", err)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("Close did not wait for the background prepare task")
	}
	if a.app.startBackgroundTask(func(context.Context) {}) {
		t.Fatal("background prepare task was accepted after Close")
	}
	a.close()
}
