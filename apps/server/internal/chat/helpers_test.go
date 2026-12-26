package chat

import (
	"bytes"
	"encoding/base64"
	"errors"
	"regexp"
	"strings"
	"testing"
	"time"

	"xder-chat-bot/server/internal/domain"
)

func TestNewUUIDFormat(t *testing.T) {
	pattern := regexp.MustCompile(`^[0-9a-f]{8}-[0-9a-f]{4}-4[0-9a-f]{3}-[89ab][0-9a-f]{3}-[0-9a-f]{12}$`)
	seen := make(map[string]bool)
	for index := 0; index < 32; index++ {
		id := newUUID()
		if !pattern.MatchString(id) {
			t.Fatalf("uuid %q has unexpected format", id)
		}
		if seen[id] {
			t.Fatalf("duplicate uuid %q", id)
		}
		seen[id] = true
	}
}

func TestUTF16LengthAndTail(t *testing.T) {
	if got := utf16Len("a🌍你"); got != 4 {
		t.Fatalf("utf16Len = %d, want 4", got)
	}
	if got := tailUTF16("hello", 10); got != "hello" {
		t.Fatalf("tailUTF16 short = %q", got)
	}
	if got := tailUTF16("hello", 0); got != "" {
		t.Fatalf("tailUTF16 zero limit = %q", got)
	}
	if got := tailUTF16("abcdef", 3); got != "def" {
		t.Fatalf("tailUTF16 ascii = %q", got)
	}
	if got := tailUTF16("你好世界", 2); got != "世界" {
		t.Fatalf("tailUTF16 han = %q", got)
	}
	if got := tailUTF16("a🌍b", 2); got != "b" {
		t.Fatalf("tailUTF16 must not start on a low surrogate: %q", got)
	}
}

func TestDecodeAudioPayloadAcceptsNodeLenientBase64(t *testing.T) {
	// 13 bytes encode with two '=' padding characters, so stripping them
	// exercises the unpadded path.
	wav := []byte("RIFF-voice-01")
	encoded := base64.StdEncoding.EncodeToString(wav)
	unpadded := strings.TrimRight(encoded, "=")
	if unpadded == encoded {
		t.Fatal("test payload must exercise missing padding")
	}
	cases := []struct {
		name string
		raw  string
		want []byte
	}{
		{"plain", encoded, wav},
		{"data url", "data:audio/wav;base64," + encoded, wav},
		{"trimmed", "  " + encoded + "  \n", wav},
		{"line breaks", encoded[:4] + "\n" + encoded[4:], wav},
		{"without padding", unpadded, wav},
		{"data url without padding", "data:audio/wav;base64," + unpadded, wav},
		{"invalid characters ignored", "Q!Q ", []byte("A")},
		{"url safe alphabet", "-__-", []byte{0xFB, 0xFF, 0xFE}},
		{"url safe with whitespace", " -_ \n_- ", []byte{0xFB, 0xFF, 0xFE}},
		{"truncated to two symbols", "QQ", []byte("A")},
		{"truncated to three symbols", "QUI", []byte("AB")},
		{"invalid tail ignored", "QUJ!", []byte("AB")},
		{"stops at padding", "QQ==QUJD", []byte("A")},
		{"unpadded text", "SGVsbG8", []byte("Hello")},
	}
	for _, testCase := range cases {
		got, err := decodeAudioPayload(testCase.raw)
		if err != nil {
			t.Fatalf("%s: unexpected error: %v", testCase.name, err)
		}
		if !bytes.Equal(got, testCase.want) {
			t.Fatalf("%s: got %q, want %q", testCase.name, got, testCase.want)
		}
	}
	for _, raw := range []string{"", "data:audio/wav;base64,", "!!!!", "====", "Q", " \uFEFF\n"} {
		got, err := decodeAudioPayload(raw)
		if err != nil {
			t.Fatalf("%q: decoding must succeed and leave validation to SaveWAV: %v", raw, err)
		}
		if len(got) != 0 {
			t.Fatalf("%q: got %q, want an empty byte slice", raw, got)
		}
	}
}

func TestTrimJSSpaceMatchesECMAScript(t *testing.T) {
	whitespace := "\u0009\u000A\u000B\u000C\u000D\u0020\u00A0\u1680" +
		"\u2000\u2001\u2002\u2003\u2004\u2005\u2006\u2007\u2008\u2009\u200A" +
		"\u2028\u2029\u202F\u205F\u3000\uFEFF"
	if got := trimJSSpace(whitespace + "value" + whitespace); got != "value" {
		t.Fatalf("trimJSSpace = %q, want value", got)
	}
	for _, retained := range []string{"\u0085", "\u180E", "\u200B"} {
		if got := trimJSSpace(retained); got != retained {
			t.Fatalf("trimJSSpace(%q) = %q, must not trim non-ECMAScript whitespace", retained, got)
		}
	}
	if got := trimJSSpace("\u0085 x \u0085"); got != "\u0085 x \u0085" {
		t.Fatalf("U+0085 must stop trimming: %q", got)
	}
	if got := trimJSSpace("\uFEFF\u0085x\u00A0"); got != "\u0085x" {
		t.Fatalf("trimJSSpace around U+0085 = %q, want \u0085x", got)
	}
}

func TestServiceTruncation(t *testing.T) {
	value := serviceTruncation("prefix Showing 3 of 10 results suffix")
	object, ok := value.(map[string]any)
	if !ok {
		t.Fatalf("serviceTruncation = %#v, want an object", value)
	}
	if object["shown"] != 3 || object["matched"] != 10 {
		t.Fatalf("serviceTruncation = %#v", object)
	}
	if serviceTruncation("nothing here") != nil {
		t.Fatal("serviceTruncation without a notice must be nil")
	}
	if value := serviceTruncation("showing 12 of 20 RESULTS"); value == nil {
		t.Fatal("serviceTruncation must match case-insensitively")
	}
}

func TestMemoryUserText(t *testing.T) {
	if got := memoryUserText(domain.Message{Content: "你好"}); got != "你好" {
		t.Fatalf("plain user text = %q", got)
	}
	if got := memoryUserText(domain.Message{Content: "你好", SpeakerID: "user-1", SpeakerName: "小明"}); got != "[用户一（小明）] 你好" {
		t.Fatalf("named speaker text = %q", got)
	}
	if got := memoryUserText(domain.Message{Content: "你好", SpeakerID: "user-2"}); got != "[用户二] 你好" {
		t.Fatalf("unnamed speaker text = %q", got)
	}
}

func TestFormatUTC(t *testing.T) {
	location := time.FixedZone("UTC+8", 8*3600)
	stamp := time.Date(2026, 12, 24, 14, 18, 27, 528_000_000, location)
	if got := formatUTC(stamp); got != "2026-12-24T06:18:27.528Z" {
		t.Fatalf("formatUTC = %q", got)
	}
}

func TestCompactionEventFields(t *testing.T) {
	boundary := 7
	summaryTokens := 42
	finished := compactionEventFields(domain.ContextCompactionEvent{
		Type:          "finished",
		SessionID:     "s",
		GenerationID:  "g",
		Changed:       true,
		Reason:        "compacted",
		Passes:        2,
		DurationMs:    12.5,
		Boundary:      &boundary,
		SummaryTokens: &summaryTokens,
	})
	if finished["phase"] != "finished" || finished["sessionId"] != "s" || finished["generationId"] != "g" {
		t.Errorf("finished identity = %v", finished)
	}
	if finished["changed"] != true || finished["reason"] != "compacted" || finished["passes"] != 2 || finished["durationMs"] != 12.5 || finished["boundary"] != 7 || finished["summaryTokens"] != 42 {
		t.Errorf("finished details = %v", finished)
	}
	for _, absent := range []string{"modelName", "error"} {
		if _, exists := finished[absent]; exists {
			t.Errorf("finished unexpectedly contains %s: %v", absent, finished)
		}
	}

	started := compactionEventFields(domain.ContextCompactionEvent{Type: "started", SessionID: "s", GenerationID: "g", ModelName: "m"})
	if started["phase"] != "started" || started["modelName"] != "m" {
		t.Errorf("started details = %v", started)
	}
	if _, exists := started["boundary"]; exists {
		t.Errorf("started unexpectedly contains boundary: %v", started)
	}

	failedEvent := compactionEventFields(domain.ContextCompactionEvent{Type: "failed", SessionID: "s", GenerationID: "g", DurationMs: 1.5, Error: errors.New("boom")})
	if failedEvent["phase"] != "failed" || failedEvent["durationMs"] != 1.5 || failedEvent["error"] == nil {
		t.Errorf("failed details = %v", failedEvent)
	}
	if value, exists := failedEvent["boundary"]; !exists || value != nil {
		t.Errorf("failed boundary = %v (exists=%v), want explicit nil", value, exists)
	}
}
