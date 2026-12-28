package chat

import (
	"context"
	"crypto/rand"
	"fmt"
	"math"
	"reflect"
	"regexp"
	"strconv"
	"strings"
	"time"
	"unicode/utf16"

	"xder-chat-bot/server/internal/domain"
	"xder-chat-bot/server/internal/history"
)

// memoryQueryLimit mirrors String.prototype.slice(-2_000) from src/generations.ts.
const memoryQueryLimit = 2000

var (
	// dataURLPrefix matches the optional "data:<media type>," prefix browsers add
	// to recorded audio.
	dataURLPrefix = regexp.MustCompile(`^data:[^,]*,`)
	// serviceTruncationPattern extracts "Showing N of M results" from memory text.
	serviceTruncationPattern = regexp.MustCompile(`(?i)Showing (\d+) of (\d+) results`)
)

// newUUID returns a random RFC 4122 version 4 UUID, like randomUUID() in Node.
func newUUID() string {
	var bytes [16]byte
	if _, err := rand.Read(bytes[:]); err != nil {
		// crypto/rand.Read is documented never to fail on supported platforms;
		// panic rather than emit a predictable message identifier.
		panic(fmt.Sprintf("chat: generate message id: %v", err))
	}
	bytes[6] = (bytes[6] & 0x0f) | 0x40
	bytes[8] = (bytes[8] & 0x3f) | 0x80
	return fmt.Sprintf("%x-%x-%x-%x-%x", bytes[0:4], bytes[4:6], bytes[6:8], bytes[8:10], bytes[10:16])
}

// utf16Len counts UTF-16 code units, matching JavaScript String.prototype.length.
func utf16Len(text string) int {
	units := 0
	for _, character := range text {
		if character > 0xFFFF {
			units += 2
		} else {
			units++
		}
	}
	return units
}

// tailUTF16 mirrors String.prototype.slice(-limit): the limit counts UTF-16 code
// units. If the cut would start on a low surrogate it advances one unit so the
// result is always valid UTF-8.
func tailUTF16(text string, limit int) string {
	if limit <= 0 {
		return ""
	}
	units := utf16.Encode([]rune(text))
	if len(units) <= limit {
		return text
	}
	cut := len(units) - limit
	if units[cut] >= 0xDC00 && units[cut] <= 0xDFFF {
		cut++
	}
	if cut >= len(units) {
		return ""
	}
	return string(utf16.Decode(units[cut:]))
}

// isNilService reports whether an optional dependency is absent, including a
// typed nil pointer stored in an interface. Optional dependencies follow the TS
// optional chain: absent means disabled and must never panic.
func isNilService(value any) bool {
	if value == nil {
		return true
	}
	reflected := reflect.ValueOf(value)
	switch reflected.Kind() {
	case reflect.Chan, reflect.Func, reflect.Interface, reflect.Map, reflect.Pointer, reflect.Slice:
		return reflected.IsNil()
	}
	return false
}

// isJSSpace reports whether character is ECMAScript WhiteSpace or
// LineTerminator, the set trimmed by String.prototype.trim(). It includes
// U+FEFF but deliberately excludes U+0085 (NEL) and U+180E, unlike Go's
// unicode.IsSpace.
func isJSSpace(character rune) bool {
	switch character {
	case '\t', '\n', '\v', '\f', '\r', ' ',
		'\u00A0', '\u1680',
		'\u2000', '\u2001', '\u2002', '\u2003', '\u2004',
		'\u2005', '\u2006', '\u2007', '\u2008', '\u2009', '\u200A',
		'\u2028', '\u2029', '\u202F', '\u205F', '\u3000', '\uFEFF':
		return true
	}
	return false
}

// trimJSSpace mirrors String.prototype.trim(): only the ECMAScript whitespace
// set is removed, so a lone U+0085 (NEL) remains a non-blank value.
func trimJSSpace(value string) string {
	return strings.TrimFunc(value, isJSSpace)
}

// formatUTC renders a timestamp like Date.prototype.toISOString(): UTC with
// millisecond precision.
func formatUTC(value time.Time) string {
	return value.UTC().Format("2006-01-02T15:04:05.000Z")
}

// elapsedMs returns the milliseconds elapsed since started, rounded to 0.1ms
// like the elapsedMs helper in src/diagnostics.ts.
func elapsedMs(started time.Time) float64 {
	return math.Round(float64(time.Since(started))/float64(time.Millisecond)*10) / 10
}

// contextError prefers the cancellation cause attached with WithCancelCause and
// falls back to the plain context error.
func contextError(ctx context.Context) error {
	if cause := context.Cause(ctx); cause != nil {
		return cause
	}
	return ctx.Err()
}

// decodeLenientBase64 mirrors Node's Buffer.from(value, "base64"): the standard
// and URL-safe alphabets are interchangeable, padding is optional, decoding
// stops at the first '=', and every character outside the alphabet (whitespace,
// punctuation, non-ASCII bytes) is ignored. Incomplete trailing bits are dropped
// rather than rejected, just as Node accepts truncated input. Decoded bytes are
// still validated as WAV by VoiceAudioStorage.SaveWAV.
func decodeLenientBase64(value string) []byte {
	decoded := make([]byte, 0, len(value)*3/4)
	var accumulator uint32
	bits := 0
	for index := 0; index < len(value); index++ {
		character := value[index]
		if character == '=' {
			break
		}
		sextet := base64Sextet(character)
		if sextet < 0 {
			continue
		}
		accumulator = accumulator<<6 | uint32(sextet)
		bits += 6
		if bits >= 8 {
			bits -= 8
			decoded = append(decoded, byte(accumulator>>uint(bits)))
			accumulator &= (uint32(1) << uint(bits)) - 1
		}
	}
	return decoded
}

// base64Sextet maps one byte to its 6-bit value in either the standard or the
// URL-safe base64 alphabet, or -1 when the byte is not a base64 symbol.
func base64Sextet(character byte) int {
	switch {
	case character >= 'A' && character <= 'Z':
		return int(character - 'A')
	case character >= 'a' && character <= 'z':
		return int(character-'a') + 26
	case character >= '0' && character <= '9':
		return int(character-'0') + 52
	case character == '+' || character == '-':
		return 62
	case character == '/' || character == '_':
		return 63
	default:
		return -1
	}
}

// decodeAudioPayload strips an optional data URL prefix and decodes the payload
// with Node's lenient base64 rules. The decoded bytes — even an empty result —
// go on to VoiceAudioStorage.SaveWAV, which validates the WAV itself, so
// malformed audio fails with the store's WAV error ("不是有效的 WAV 音频" for
// empty input) exactly like Buffer.from(...) followed by voiceAudio.save in TS.
func decodeAudioPayload(raw string) ([]byte, error) {
	encoded := trimJSSpace(dataURLPrefix.ReplaceAllString(raw, ""))
	return decodeLenientBase64(encoded), nil
}

// serviceTruncation extracts the memory service's "Showing N of M results"
// notice, returning nil when the text carries no such notice.
func serviceTruncation(text string) any {
	match := serviceTruncationPattern.FindStringSubmatch(text)
	if match == nil {
		return nil
	}
	shown, shownErr := strconv.Atoi(match[1])
	matched, matchedErr := strconv.Atoi(match[2])
	if shownErr != nil || matchedErr != nil {
		return nil
	}
	return map[string]any{"shown": shown, "matched": matched}
}

// memoryUserText builds the user side of a remembered turn: speaker-attributed
// messages carry the same label format used in model history.
func memoryUserText(user domain.Message) string {
	user.Content = history.UserText(user.Content, len(user.Images))
	if user.SpeakerID == "" {
		return user.Content
	}
	prefix := "[" + domain.SpeakerLabel(user.SpeakerID)
	if user.SpeakerName != "" {
		prefix += "（" + user.SpeakerName + "）"
	}
	return prefix + "] " + user.Content
}

func nullableNonEmpty(value string) any {
	if value == "" {
		return nil
	}
	return value
}
