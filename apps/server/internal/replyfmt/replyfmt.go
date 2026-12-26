// Package replyfmt handles explicit reply bubble separation only.
// Punctuation, spacing and line breaks written by the model are left untouched.
package replyfmt

import "strings"

// JavaScript whitespace for trim and \s: WhiteSpace plus LineTerminator.
// It includes U+FEFF but excludes U+0085, so it cannot be replaced by unicode.IsSpace.
func isJSSpace(r rune) bool {
	switch r {
	case 0x0009, 0x000a, 0x000b, 0x000c, 0x000d, 0x0020, 0x00a0, 0x1680, 0x2028, 0x2029, 0x202f, 0x205f, 0x3000, 0xfeff:
		return true
	}
	return r >= 0x2000 && r <= 0x200a
}

func trimJS(s string) string {
	return strings.TrimFunc(s, isJSSpace)
}

// parseOpeningFence implements /^ {0,3}(`{3,}|~{3,})/.
func parseOpeningFence(line string) (marker byte, length int, ok bool) {
	i := 0
	for i < len(line) && i < 3 && line[i] == ' ' {
		i++
	}
	if i >= len(line) {
		return 0, 0, false
	}
	ch := line[i]
	if ch != '`' && ch != '~' {
		return 0, 0, false
	}
	start := i
	for i < len(line) && line[i] == ch {
		i++
	}
	if i-start < 3 {
		return 0, 0, false
	}
	return ch, i - start, true
}

// parseClosingFence implements /^ {0,3}(`{3,}|~{3,})[ \t]*(?=\|\||｜｜|$)/.
// consumed is the byte length of the matched prefix up to (not including) the lookahead.
func parseClosingFence(line string) (marker byte, length int, consumed int, ok bool) {
	i := 0
	for i < len(line) && i < 3 && line[i] == ' ' {
		i++
	}
	if i >= len(line) {
		return 0, 0, 0, false
	}
	ch := line[i]
	if ch != '`' && ch != '~' {
		return 0, 0, 0, false
	}
	start := i
	for i < len(line) && line[i] == ch {
		i++
	}
	runLength := i - start
	if runLength < 3 {
		return 0, 0, 0, false
	}
	for i < len(line) && (line[i] == ' ' || line[i] == '\t') {
		i++
	}
	if i != len(line) && !strings.HasPrefix(line[i:], "||") && !strings.HasPrefix(line[i:], "｜｜") {
		return 0, 0, 0, false
	}
	return ch, runLength, i, true
}

// markFencedCode protects complete fenced code blocks, including the opening and
// closing fence lines. An unclosed fence protects through the end of the reply.
func markFencedCode(raw string, protected []bool) {
	var openChar byte
	openLength := 0
	openStart := 0
	hasOpen := false
	lineStart := 0
	for lineStart <= len(raw) {
		rel := strings.IndexByte(raw[lineStart:], '\n')
		lineEnd := len(raw)
		if rel >= 0 {
			lineEnd = lineStart + rel
		}
		line := raw[lineStart:lineEnd]
		if strings.HasSuffix(line, "\r") {
			line = line[:len(line)-1]
		}
		if hasOpen {
			if ch, length, consumed, ok := parseClosingFence(line); ok && ch == openChar && length >= openLength {
				end := lineStart + consumed
				for i := openStart; i < end; i++ {
					protected[i] = true
				}
				hasOpen = false
			}
		} else if ch, length, ok := parseOpeningFence(line); ok {
			openChar = ch
			openLength = length
			openStart = lineStart
			hasOpen = true
		}
		if rel < 0 {
			break
		}
		lineStart = lineEnd + 1
	}
	if hasOpen {
		for i := openStart; i < len(raw); i++ {
			protected[i] = true
		}
	}
}

// markInlineCode protects backtick spans whose closing run has exactly the same width.
// Fenced regions are already protected and are skipped. Unmatched runs are left alone.
func markInlineCode(raw string, protected []bool) {
	index := 0
	for index < len(raw) {
		if protected[index] || raw[index] != '`' {
			index++
			continue
		}
		openingEnd := index
		for openingEnd < len(raw) && raw[openingEnd] == '`' {
			openingEnd++
		}
		width := openingEnd - index
		cursor := openingEnd
		closingEnd := -1
		for cursor < len(raw) {
			if protected[cursor] {
				cursor++
				continue
			}
			if raw[cursor] != '`' {
				cursor++
				continue
			}
			runEnd := cursor
			for runEnd < len(raw) && raw[runEnd] == '`' {
				runEnd++
			}
			if runEnd-cursor == width {
				closingEnd = runEnd
				break
			}
			cursor = runEnd
		}
		if closingEnd == -1 {
			index = openingEnd
			continue
		}
		for i := index; i < closingEnd; i++ {
			protected[i] = true
		}
		index = closingEnd
	}
}

// SplitReplySegments splits an assistant reply into separate chat messages on
// double ASCII or full-width vertical bars. Separators inside fenced or inline code
// are ignored; without a top-level delimiter the original reply is returned unchanged.
func SplitReplySegments(raw string) []string {
	if raw == "" {
		return []string{}
	}
	protected := make([]bool, len(raw))
	markFencedCode(raw, protected)
	markInlineCode(raw, protected)
	segments := make([]string, 0)
	start := 0
	sawDelimiter := false
	for index := 0; index < len(raw); {
		if protected[index] {
			index++
			continue
		}
		marker := ""
		switch {
		case raw[index] == '|':
			marker = "|"
		case strings.HasPrefix(raw[index:], "｜"):
			marker = "｜"
		default:
			index++
			continue
		}
		end := index + len(marker)
		count := 1
		for end < len(raw) && !protected[end] && strings.HasPrefix(raw[end:], marker) {
			end += len(marker)
			count++
		}
		if count < 2 {
			index = end
			continue
		}
		sawDelimiter = true
		if segment := trimJS(raw[start:index]); segment != "" {
			segments = append(segments, segment)
		}
		start = end
		index = end
	}
	if !sawDelimiter {
		return []string{raw}
	}
	if tail := trimJS(raw[start:]); tail != "" {
		segments = append(segments, tail)
	}
	return segments
}
