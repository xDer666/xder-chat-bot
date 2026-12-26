package chat

import (
	"strings"
	"unicode"
	"unicode/utf8"
)

// voiceDirectiveExtractor peels optional leading directives off a streamed
// reply: a reply-mode tag (【回复：文字】/【回复：语音】) and, for spoken
// replies, a tone tag (【语气：…】). It buffers only until the first
// non-directive text appears, then passes the rest through incrementally.
type voiceDirectiveExtractor struct {
	textStarted bool
	buffer      string
}

type voiceDirectiveResult struct {
	Text      string
	ReplyMode string
	Tone      string
}

// Push adds one raw delta and returns cleaned text plus any directives found.
func (e *voiceDirectiveExtractor) Push(delta string) voiceDirectiveResult {
	if e.textStarted {
		return voiceDirectiveResult{Text: delta}
	}
	e.buffer += delta
	result := voiceDirectiveResult{}
	for {
		trimmed := strings.TrimLeftFunc(e.buffer, unicode.IsSpace)
		if trimmed == "" {
			e.buffer = ""
			return result
		}
		opener, closer := "", ""
		switch {
		case strings.HasPrefix(trimmed, "【"):
			opener, closer = "【", "】"
		case strings.HasPrefix(trimmed, "["):
			opener, closer = "[", "]"
		}
		if opener == "" {
			e.textStarted = true
			result.Text = trimmed
			e.buffer = ""
			return result
		}
		end := strings.Index(trimmed, closer)
		if end < 0 {
			// Do not hold onto an apparent directive that never closes.
			if utf8.RuneCountInString(trimmed) > 80 {
				e.textStarted = true
				result.Text = trimmed
				e.buffer = ""
				return result
			}
			e.buffer = trimmed
			return result
		}
		inner := trimmed[len(opener):end]
		rest := strings.TrimLeftFunc(trimmed[end+len(closer):], unicode.IsSpace)
		if mode, ok := parseReplyModeLabel(inner); ok {
			if result.ReplyMode == "" {
				result.ReplyMode = mode
			}
			e.buffer = rest
			continue
		}
		if tone, ok := parseToneLabel(inner); ok {
			if result.Tone == "" {
				result.Tone = tone
			}
			e.buffer = rest
			continue
		}
		// Unknown bracket text is real reply content, not a directive.
		e.textStarted = true
		result.Text = trimmed
		e.buffer = ""
		return result
	}
}

// Flush returns undecided buffered text when the stream ends early.
func (e *voiceDirectiveExtractor) Flush() string {
	if e.textStarted {
		return ""
	}
	e.textStarted = true
	out := e.buffer
	e.buffer = ""
	return out
}

func parseReplyModeLabel(inner string) (string, bool) {
	s := strings.TrimSpace(inner)
	idx := strings.IndexAny(s, ":：")
	if idx < 0 {
		return "", false
	}
	key := strings.TrimSpace(s[:idx])
	switch key {
	case "回复", "回复方式", "回复类型", "回复模式", "消息类型":
	default:
		return "", false
	}
	_, colonBytes := utf8.DecodeRuneInString(s[idx:])
	value := strings.ToLower(strings.TrimSpace(s[idx+colonBytes:]))
	switch {
	case value == "text" || strings.Contains(value, "文字"):
		return "text", true
	case value == "voice" || strings.Contains(value, "语音"):
		return "voice", true
	default:
		return "", false
	}
}

func parseToneLabel(inner string) (string, bool) {
	s := strings.TrimSpace(inner)
	lower := strings.ToLower(s)
	rest := ""
	switch {
	case strings.HasPrefix(s, "语气"):
		rest = s[len("语气"):]
	case strings.HasPrefix(lower, "tone"):
		rest = s[len("tone"):]
	default:
		return "", false
	}
	rest = strings.TrimSpace(rest)
	if !strings.HasPrefix(rest, ":") && !strings.HasPrefix(rest, "：") {
		return "", false
	}
	_, colonBytes := utf8.DecodeRuneInString(rest)
	rest = rest[colonBytes:]
	tone := strings.TrimSpace(rest)
	if tone == "" || utf8.RuneCountInString(tone) > 80 {
		return "", false
	}
	return tone, true
}
