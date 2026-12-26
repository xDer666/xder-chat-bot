package voice

import (
	"path/filepath"
	"runtime"
	"strings"
	"testing"
)

func TestResolveActiveVoiceID(t *testing.T) {
	maxValid := strings.Repeat("a", 64)
	tooLong := strings.Repeat("a", 65)
	cases := []struct {
		name  string
		value string
		want  string
	}{
		{name: "empty falls back", value: "", want: DefaultVoiceID},
		{name: "trimmed valid", value: "  custom_voice-2  ", want: "custom_voice-2"},
		{name: "ECMAScript whitespace trimmed", value: "\uFEFF\u3000custom\u00A0", want: "custom"},
		{name: "NEL is not trimmed", value: "\u0085custom\u0085", want: DefaultVoiceID},
		{name: "invalid characters", value: "../evil", want: DefaultVoiceID},
		{name: "too long", value: tooLong, want: DefaultVoiceID},
		{name: "maximum length", value: maxValid, want: maxValid},
	}
	for _, testCase := range cases {
		t.Run(testCase.name, func(t *testing.T) {
			t.Setenv("XDER_VOICE_ID", testCase.value)
			if got := ResolveActiveVoiceID(); got != testCase.want {
				t.Fatalf("ResolveActiveVoiceID() = %q, want %q", got, testCase.want)
			}
		})
	}
}

func TestResolvePathsDefaultsAndOverrides(t *testing.T) {
	t.Setenv("XDER_BREEZE_SERVER", "")
	t.Setenv("XDER_BREEZE_MODEL", "")
	t.Setenv("XDER_BREEZE_VOICES", "")
	t.Setenv("XDER_ASR_MODEL_DIR", "")
	root := filepath.Join("some", "voice-root")
	executable := "breeze-server"
	if runtime.GOOS == "windows" {
		executable += ".exe"
	}
	asrDirectory := filepath.Join(root, "asr", "sherpa-onnx-sense-voice-zh-en-ja-ko-yue-int8-2025-09-09")
	want := Paths{
		Root:         root,
		BreezeServer: filepath.Join(root, "breeze", "server", executable),
		BreezeModel:  filepath.Join(root, "breeze", "models", "breeze-tts-2-q8_0.gguf"),
		BreezeVoices: filepath.Join(root, "breeze", "voices"),
		BreezeLog:    filepath.Join(root, "breeze", "breeze-server.log"),
		ASRModel:     filepath.Join(asrDirectory, "model.int8.onnx"),
		ASRTokens:    filepath.Join(asrDirectory, "tokens.txt"),
	}
	if got := ResolvePaths(root); got != want {
		t.Fatalf("ResolvePaths defaults = %+v, want %+v", got, want)
	}

	t.Setenv("XDER_BREEZE_SERVER", "  /custom/server  ")
	t.Setenv("XDER_BREEZE_MODEL", "  /custom/model.gguf  ")
	t.Setenv("XDER_BREEZE_VOICES", "  /custom/voices  ")
	t.Setenv("XDER_ASR_MODEL_DIR", "  /custom/asr  ")
	got := ResolvePaths(root)
	if got.BreezeServer != "/custom/server" || got.BreezeModel != "/custom/model.gguf" || got.BreezeVoices != "/custom/voices" {
		t.Fatalf("environment overrides not applied: %+v", got)
	}
	if got.ASRModel != filepath.Join("/custom/asr", "model.int8.onnx") || got.ASRTokens != filepath.Join("/custom/asr", "tokens.txt") {
		t.Fatalf("ASR overrides not applied: %+v", got)
	}
	if got.BreezeLog != filepath.Join(root, "breeze", "breeze-server.log") || got.Root != root {
		t.Fatalf("unchanged paths were altered: %+v", got)
	}
}

func TestTrimJSMatchesECMAScriptWhitespace(t *testing.T) {
	cases := []struct {
		name  string
		input string
		want  string
	}{
		{name: "NEL preserved", input: "\u0085voice\u0085", want: "\u0085voice\u0085"},
		{name: "FEFF and Zs removed", input: "\uFEFF\u3000voice\u00A0\u2028", want: "voice"},
		{name: "ASCII controls removed", input: " \t\n\v\f\rvoice \u2029", want: "voice"},
		{name: "only whitespace", input: "\uFEFF \u3000\t", want: ""},
		{name: "interior NEL stays", input: " \u0085 voice \u0085 ", want: "\u0085 voice \u0085"},
	}
	for _, testCase := range cases {
		t.Run(testCase.name, func(t *testing.T) {
			if got := trimJS(testCase.input); got != testCase.want {
				t.Fatalf("trimJS(%q) = %q, want %q", testCase.input, got, testCase.want)
			}
		})
	}
}

func TestResolvePathsUsesECMAScriptEnvTrim(t *testing.T) {
	t.Setenv("XDER_BREEZE_MODEL", "")
	t.Setenv("XDER_BREEZE_VOICES", "")
	t.Setenv("XDER_ASR_MODEL_DIR", "")
	root := filepath.Join("some", "voice-root")
	t.Setenv("XDER_BREEZE_SERVER", "\uFEFF\u3000/custom/server\u00A0")
	if got := ResolvePaths(root).BreezeServer; got != "/custom/server" {
		t.Fatalf("BreezeServer = %q, want /custom/server", got)
	}
	t.Setenv("XDER_BREEZE_SERVER", "\u0085/custom/server\u0085")
	if got, want := ResolvePaths(root).BreezeServer, "\u0085/custom/server\u0085"; got != want {
		t.Fatalf("BreezeServer = %q, want %q (U+0085 must be preserved)", got, want)
	}
}
