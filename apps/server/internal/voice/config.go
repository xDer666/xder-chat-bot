// Package voice implements the local voice services and audio utilities used by the server.
package voice

import (
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"unicode"
)

const (
	DefaultVoiceID      = "dafeiyu"
	DefaultVoiceRefText = "你好呀，我是大肥鱼。今天也想和你好好说说话，不管说什么都可以。"
	// SpeechSplitChars keeps one Breeze request in charge of sentence-level
	// splitting so later pieces stay conditioned on the first piece's voice.
	SpeechSplitChars = 300
)

// Defaults are sent when the client does not override tone or sampling.
var Defaults = struct {
	Instruction string
	Seed        int
}{
	Instruction: "Speak clearly and naturally.",
	Seed:        42,
}

// Paths holds the resolved local model and executable locations.
type Paths struct {
	Root         string
	BreezeServer string
	BreezeModel  string
	BreezeVoices string
	BreezeLog    string
	ASRModel     string
	ASRTokens    string
}

// isECMAScriptWhitespace matches the whitespace removed by String.prototype.trim
// in the TypeScript implementation. It includes U+FEFF and excludes U+0085.
func isECMAScriptWhitespace(r rune) bool {
	switch r {
	case '\t', '\n', '\v', '\f', '\r', ' ', '\u00a0', '\ufeff', '\u2028', '\u2029':
		return true
	}
	return unicode.Is(unicode.Zs, r)
}

func trimJS(value string) string {
	return strings.TrimFunc(value, isECMAScriptWhitespace)
}

// ResolveActiveVoiceID reads XDER_VOICE_ID, accepting only safe voice identifiers.
func ResolveActiveVoiceID() string {
	value := trimJS(os.Getenv("XDER_VOICE_ID"))
	if !validVoiceID(value) {
		return DefaultVoiceID
	}
	return value
}

func validVoiceID(value string) bool {
	if len(value) < 1 || len(value) > 64 {
		return false
	}
	for i := 0; i < len(value); i++ {
		c := value[i]
		if (c >= 'a' && c <= 'z') || (c >= 'A' && c <= 'Z') || (c >= '0' && c <= '9') || c == '_' || c == '-' {
			continue
		}
		return false
	}
	return true
}

// ResolvePaths mirrors resolveVoicePaths in src/voice/config.ts.
func ResolvePaths(root string) Paths {
	breezeServer := trimJS(os.Getenv("XDER_BREEZE_SERVER"))
	if breezeServer == "" {
		executable := "breeze-server"
		if runtime.GOOS == "windows" {
			executable += ".exe"
		}
		breezeServer = filepath.Join(root, "breeze", "server", executable)
	}
	breezeModel := trimJS(os.Getenv("XDER_BREEZE_MODEL"))
	if breezeModel == "" {
		breezeModel = filepath.Join(root, "breeze", "models", "breeze-tts-2-q8_0.gguf")
	}
	breezeVoices := trimJS(os.Getenv("XDER_BREEZE_VOICES"))
	if breezeVoices == "" {
		breezeVoices = filepath.Join(root, "breeze", "voices")
	}
	asrDirectory := trimJS(os.Getenv("XDER_ASR_MODEL_DIR"))
	if asrDirectory == "" {
		asrDirectory = filepath.Join(root, "asr", "sherpa-onnx-sense-voice-zh-en-ja-ko-yue-int8-2025-09-09")
	}
	return Paths{
		Root:         root,
		BreezeServer: breezeServer,
		BreezeModel:  breezeModel,
		BreezeVoices: breezeVoices,
		BreezeLog:    filepath.Join(root, "breeze", "breeze-server.log"),
		ASRModel:     filepath.Join(asrDirectory, "model.int8.onnx"),
		ASRTokens:    filepath.Join(asrDirectory, "tokens.txt"),
	}
}
