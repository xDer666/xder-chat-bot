package chat

import (
	"encoding/json"
	"strings"
)

// structuredReply is the validated control object at the start of a reply.
// Reply is optional: current prompts put it in the streaming body after the
// JSON header, while a legacy full envelope {"mode","tone","reply"} is still
// accepted. Mode and tone never leak into SSE, persistence, memory or TTS.
type structuredReply struct {
	Mode  string
	Tone  string
	Reply string
}

func normalizeStructuredReplyMode(value string) string {
	switch strings.ToLower(strings.TrimSpace(value)) {
	case "text", "文字", "文本", "文字回复":
		return "text"
	case "voice", "语音", "语音条", "语音回复", "voice_message", "voice-message":
		return "voice"
	default:
		return ""
	}
}

// findStructuredReplyHeaderEnd returns the byte index of the closing brace of
// the first complete JSON object, or -1 while it is still arriving. Braces and
// escaped quotes inside strings do not affect nesting depth.
func findStructuredReplyHeaderEnd(text string) int {
	start := strings.IndexByte(text, '{')
	if start < 0 {
		return -1
	}
	depth := 0
	inString := false
	escaped := false
	for index := start; index < len(text); index++ {
		current := text[index]
		if inString {
			if escaped {
				escaped = false
				continue
			}
			switch current {
			case '\\':
				escaped = true
			case '"':
				inString = false
			}
			continue
		}
		switch current {
		case '"':
			inString = true
		case '{':
			depth++
		case '}':
			depth--
			if depth == 0 {
				return index
			}
			if depth < 0 {
				return -1
			}
		}
	}
	return -1
}

// parseStructuredReply validates one complete JSON control object starting at
// its opening brace. It tolerates field aliases but requires a valid mode, a
// string tone and a string reply when present. Malformed JSON is rejected so
// the caller can fall back to legacy directive tags or plain text.
func parseStructuredReply(raw string) (structuredReply, bool) {
	text := strings.TrimSpace(raw)
	start := strings.IndexByte(text, '{')
	end := strings.LastIndexByte(text, '}')
	if start < 0 || end <= start {
		return structuredReply{}, false
	}
	var fields map[string]json.RawMessage
	if err := json.Unmarshal([]byte(text[start:end+1]), &fields); err != nil || fields == nil {
		return structuredReply{}, false
	}
	stringField := func(keys ...string) (string, bool) {
		for _, key := range keys {
			for actual, raw := range fields {
				if !strings.EqualFold(actual, key) {
					continue
				}
				var value string
				if err := json.Unmarshal(raw, &value); err != nil {
					return "", false
				}
				if trimmed := trimJSSpace(value); trimmed != "" {
					return trimmed, true
				}
			}
		}
		return "", true
	}
	modeValue, ok := stringField("mode", "replyMode", "reply_mode", "回复形态", "回复类型")
	if !ok {
		return structuredReply{}, false
	}
	mode := normalizeStructuredReplyMode(modeValue)
	if mode == "" {
		return structuredReply{}, false
	}
	tone, ok := stringField("tone", "语气")
	if !ok {
		return structuredReply{}, false
	}
	reply, ok := stringField("reply", "content", "text")
	if !ok {
		return structuredReply{}, false
	}
	result := structuredReply{Mode: mode, Tone: tone}
	if reply != "" {
		// Tolerate a model that still slips legacy directives into a full
		// envelope's reply. The envelope's mode field stays authoritative.
		extractor := &voiceDirectiveExtractor{}
		directive := extractor.Push(reply)
		cleaned := trimJSSpace(directive.Text + extractor.Flush())
		if cleaned == "" {
			return structuredReply{}, false
		}
		result.Reply = cleaned
		if tone == "" {
			result.Tone = trimJSSpace(directive.Tone)
		}
	}
	return result, true
}
