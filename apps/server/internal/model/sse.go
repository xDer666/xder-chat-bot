package model

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"unicode/utf8"
)

// maxSSEEventBytes is the eventsource-parser maxBufferSize used by src/model.ts.
const maxSSEEventBytes = 1_000_000

// upstreamEventMaxChars bounds UpstreamEventError.UpstreamEvent.
const upstreamEventMaxChars = 2000

var (
	errSSEStreamDone         = errors.New("model: SSE stream done")
	errModelSSETooLarge      = errors.New("Model SSE event is too large")
	errModelSSEInvalidUTF8   = errors.New("Model SSE stream is not valid UTF-8")
	errModelStreamIncomplete = errors.New("Model stream ended before [DONE]")
	errInvalidModelSSEEvent  = errors.New("Invalid model SSE event")
)

// readSSEStream reads an OpenAI-style SSE stream without collecting usage.
func readSSEStream(ctx context.Context, body io.Reader, emit func(string) error) error {
	return readSSEStreamWithUsage(ctx, body, emit, nil)
}

// readSSEStreamWithUsage reads an OpenAI-style SSE stream until data: [DONE] and
// hands every usage frame to sink. It mirrors the eventsource-parser based loop
// in src/model.ts: a leading UTF-8 BOM is stripped, lines may end in CR, LF or
// CRLF, events are dispatched on blank lines, and the stream must contain [DONE]
// before EOF. UTF-8 is validated per line (a valid multi-byte sequence can never
// contain CR or LF).
func readSSEStreamWithUsage(ctx context.Context, body io.Reader, emit func(string) error, sink *usageSink) error {
	if ctx == nil {
		ctx = context.Background()
	}
	reader := bufio.NewReaderSize(body, 16*1024)
	if prefix, _ := reader.Peek(3); len(prefix) == 3 && prefix[0] == 0xEF && prefix[1] == 0xBB && prefix[2] == 0xBF {
		if _, err := reader.Discard(3); err != nil && !errors.Is(err, io.EOF) {
			return err
		}
	}
	parser := newSSEParser(func(eventType, data string) error {
		if eventType == "error" {
			return &UpstreamEventError{UpstreamEvent: truncateUTF16(data, upstreamEventMaxChars)}
		}
		if data == "[DONE]" {
			return errSSEStreamDone
		}
		// usage 帧先取走：开了 include_usage 之后，流末尾那一帧只有 usage、没有
		// choices，交给 delta schema 校验会被判成非法事件，而这一帧恰好是本轮唯一的
		// 真实用量。
		if sink != nil {
			if parsed, ok := parseUsageFrame(data); ok {
				sink.add(parsed.Usage)
				if parsed.OnlyUsage {
					return nil
				}
			}
		}
		return emitSSEData(data, emit)
	})
	buffer := make([]byte, 32*1024)
	for {
		if err := ctx.Err(); err != nil {
			return err
		}
		n, readErr := reader.Read(buffer)
		if n > 0 {
			if err := parser.feed(buffer[:n]); err != nil {
				if errors.Is(err, errSSEStreamDone) {
					return nil
				}
				return err
			}
		}
		if readErr != nil {
			if err := ctx.Err(); err != nil {
				return err
			}
			if errors.Is(readErr, io.EOF) {
				// Like eventsource-parser, an unterminated trailing line is not dispatched.
				return errModelStreamIncomplete
			}
			return readErr
		}
	}
}

// sseParser is a streaming Server-Sent Events parser equivalent to the subset
// of eventsource-parser used by the model client: event/data fields, comment
// lines, multi-line data values and CR/LF/CRLF line endings.
type sseParser struct {
	onEvent func(eventType, data string) error

	line      []byte
	data      []byte
	hasData   bool
	eventType string
	skipLF    bool
}

func newSSEParser(onEvent func(eventType, data string) error) *sseParser {
	return &sseParser{onEvent: onEvent}
}

// feed consumes one chunk and returns the first error from onEvent (or from
// validation). Pending state is kept between calls.
func (p *sseParser) feed(chunk []byte) error {
	for index := 0; index < len(chunk); index++ {
		b := chunk[index]
		if p.skipLF {
			p.skipLF = false
			if b == '\n' {
				continue
			}
		}
		if b == '\r' || b == '\n' {
			if b == '\r' {
				p.skipLF = true
			}
			line := p.line
			err := p.processLine(line)
			p.line = p.line[:0]
			if err != nil {
				return err
			}
			continue
		}
		if len(p.line) >= maxSSEEventBytes {
			return errModelSSETooLarge
		}
		p.line = append(p.line, b)
	}
	return nil
}

// processLine interprets one complete line. The slice is only borrowed for
// the duration of the call.
func (p *sseParser) processLine(line []byte) error {
	if len(line) == 0 {
		return p.dispatch()
	}
	if !utf8.Valid(line) {
		return errModelSSEInvalidUTF8
	}
	if line[0] == ':' {
		return nil
	}
	field := line
	var value []byte
	if index := bytes.IndexByte(line, ':'); index >= 0 {
		field = line[:index]
		value = line[index+1:]
		if len(value) > 0 && value[0] == ' ' {
			value = value[1:]
		}
	}
	switch string(field) {
	case "event":
		p.eventType = string(value)
	case "data":
		if len(p.data)+len(value)+1 > maxSSEEventBytes {
			return errModelSSETooLarge
		}
		p.data = append(p.data, value...)
		p.data = append(p.data, '\n')
		p.hasData = true
	}
	return nil
}

// dispatch emits the accumulated event on a blank line. A block without any
// data field produces no event, but its event type is discarded.
func (p *sseParser) dispatch() error {
	if !p.hasData {
		p.eventType = ""
		p.data = p.data[:0]
		return nil
	}
	data := p.data
	if len(data) > 0 && data[len(data)-1] == '\n' {
		data = data[:len(data)-1]
	}
	payload := string(data)
	eventType := p.eventType
	p.eventType = ""
	p.data = p.data[:0]
	p.hasData = false
	return p.onEvent(eventType, payload)
}

// emitSSEData validates one delta event against the DeltaSchema of src/model.ts:
// choices must be an array of objects with index === 0 and an object delta
// whose optional content is a string or null. Extra properties are allowed.
// Empty or null content is skipped; every other content is emitted in order.
func emitSSEData(data string, emit func(string) error) error {
	var root map[string]json.RawMessage
	if err := json.Unmarshal([]byte(data), &root); err != nil {
		return fmt.Errorf("Invalid model SSE event: %w", err)
	}
	choicesRaw, ok := root["choices"]
	if !ok {
		return errInvalidModelSSEEvent
	}
	var choices []json.RawMessage
	if err := json.Unmarshal(choicesRaw, &choices); err != nil || choices == nil {
		return errInvalidModelSSEEvent
	}
	for _, rawChoice := range choices {
		var choice map[string]json.RawMessage
		if err := json.Unmarshal(rawChoice, &choice); err != nil || choice == nil {
			return errInvalidModelSSEEvent
		}
		indexRaw, ok := choice["index"]
		if !ok {
			return errInvalidModelSSEEvent
		}
		indexTrimmed := bytes.TrimSpace(indexRaw)
		if bytes.Equal(indexTrimmed, []byte("null")) {
			return errInvalidModelSSEEvent
		}
		var index float64
		if err := json.Unmarshal(indexRaw, &index); err != nil || index != 0 {
			return errInvalidModelSSEEvent
		}
		deltaRaw, ok := choice["delta"]
		if !ok {
			return errInvalidModelSSEEvent
		}
		var delta map[string]json.RawMessage
		if err := json.Unmarshal(deltaRaw, &delta); err != nil || delta == nil {
			return errInvalidModelSSEEvent
		}
		contentRaw, ok := delta["content"]
		if !ok {
			continue
		}
		if bytes.Equal(bytes.TrimSpace(contentRaw), []byte("null")) {
			continue
		}
		var content string
		if err := json.Unmarshal(contentRaw, &content); err != nil {
			return errInvalidModelSSEEvent
		}
		if content == "" {
			continue
		}
		if err := emit(content); err != nil {
			return err
		}
	}
	return nil
}
