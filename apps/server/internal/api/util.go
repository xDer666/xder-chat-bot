package api

import (
	"math"
	"strings"
	"time"
	"unicode"
)

const (
	defaultJSONBodyLimit int64 = 1 << 20
	generationBodyLimit  int64 = 5 << 20 // 3 MiB of images in base64 plus text and JSON
	voiceCloneBodyLimit  int64 = 16 << 20
	voiceBodyLimit       int64 = 8 << 20
)

// trimJS matches String.prototype.trim for the whitespace set relevant to
// request text. Go's unicode.IsSpace additionally treats U+0085 as space; the
// ECMAScript set does not, so spell it out like config.ts.
func trimJS(value string) string {
	return strings.TrimFunc(value, func(character rune) bool {
		switch character {
		case '\t', '\n', '\v', '\f', '\r', ' ', '\u00a0', '\ufeff', '\u2028', '\u2029':
			return true
		}
		return unicode.Is(unicode.Zs, character)
	})
}

// elapsedMs mirrors elapsedMs in diagnostics.ts: milliseconds rounded to 0.1.
func elapsedMs(started time.Time) float64 {
	return math.Round(float64(time.Since(started))/float64(time.Millisecond)*10) / 10
}
