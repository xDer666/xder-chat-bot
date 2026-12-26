package model

import (
	"context"
	"errors"
	"strings"
	"testing"
)

type parsedSSEEvent struct {
	eventType string
	data      string
}

func parseAllEvents(t *testing.T, input string, chunkSize int) []parsedSSEEvent {
	t.Helper()
	var events []parsedSSEEvent
	parser := newSSEParser(func(eventType, data string) error {
		events = append(events, parsedSSEEvent{eventType: eventType, data: data})
		return nil
	})
	for start := 0; start < len(input); start += chunkSize {
		end := start + chunkSize
		if end > len(input) {
			end = len(input)
		}
		if err := parser.feed([]byte(input[start:end])); err != nil {
			t.Fatalf("feed failed at chunk %d: %v", start, err)
		}
	}
	return events
}

func TestSSEParserHandlesFramesAcrossChunks(t *testing.T) {
	input := ": keep-alive\n" +
		"event: custom\ndata: first\ndata: second\n\n" +
		"data:no-space\n\n" +
		"data:  two-spaces\n\n" +
		"data: crlf\r\n\r\n" +
		"data: cr\r\r" +
		"event: orphan\n\n" +
		"data: unterminated"
	want := []parsedSSEEvent{
		{"custom", "first\nsecond"},
		{"", "no-space"},
		{"", " two-spaces"},
		{"", "crlf"},
		{"", "cr"},
	}
	for _, chunkSize := range []int{1, 2, 3, 7, len(input)} {
		events := parseAllEvents(t, input, chunkSize)
		if len(events) != len(want) {
			t.Fatalf("chunk size %d: events = %+v, want %+v", chunkSize, events, want)
		}
		for index := range want {
			if events[index] != want[index] {
				t.Fatalf("chunk size %d: event %d = %+v, want %+v", chunkSize, index, events[index], want[index])
			}
		}
	}
}

func TestSSEParserKeepsMultibyteRunesAcrossChunks(t *testing.T) {
	events := parseAllEvents(t, "data: 你好🌍\n\n", 1)
	if len(events) != 1 || events[0].data != "你好🌍" {
		t.Fatalf("events = %+v", events)
	}
}

func TestEmitSSEDataValidShapes(t *testing.T) {
	cases := []struct {
		name string
		data string
		want []string
	}{
		{"missing content", `{"choices":[{"index":0,"delta":{}}]}`, nil},
		{"null content", `{"choices":[{"index":0,"delta":{"content":null}}]}`, nil},
		{"empty content", `{"choices":[{"index":0,"delta":{"content":""}}]}`, nil},
		{"empty choices", `{"choices":[]}`, nil},
		{"two choices", `{"choices":[{"index":0,"delta":{"content":"a"}},{"index":0,"delta":{"content":"b"}}]}`, []string{"a", "b"}},
		{"extra properties", `{"id":"x","choices":[{"index":0,"extra":true,"delta":{"role":"assistant","content":"x"}}]}`, []string{"x"}},
		{"zero as float", `{"choices":[{"index":0.0,"delta":{"content":"f"}}]}`, []string{"f"}},
	}
	for _, testCase := range cases {
		t.Run(testCase.name, func(t *testing.T) {
			var deltas []string
			err := emitSSEData(testCase.data, func(delta string) error {
				deltas = append(deltas, delta)
				return nil
			})
			if err != nil {
				t.Fatalf("unexpected error: %v", err)
			}
			if len(deltas) != len(testCase.want) {
				t.Fatalf("deltas = %q, want %q", deltas, testCase.want)
			}
			for index := range deltas {
				if deltas[index] != testCase.want[index] {
					t.Fatalf("deltas = %q, want %q", deltas, testCase.want)
				}
			}
		})
	}
}

func TestEmitSSEDataRejectsInvalidShapes(t *testing.T) {
	cases := map[string]string{
		"not json":            "not-json",
		"empty data":          "",
		"top-level null":      "null",
		"top-level array":     "[]",
		"missing choices":     `{}`,
		"null choices":        `{"choices":null}`,
		"object choices":      `{"choices":{}}`,
		"null choice":         `{"choices":[null]}`,
		"missing index":       `{"choices":[{"delta":{"content":"x"}}]}`,
		"non-zero index":      `{"choices":[{"index":1,"delta":{"content":"x"}}]}`,
		"string index":        `{"choices":[{"index":"0","delta":{"content":"x"}}]}`,
		"null index":          `{"choices":[{"index":null,"delta":{"content":"x"}}]}`,
		"missing delta":       `{"choices":[{"index":0}]}`,
		"null delta":          `{"choices":[{"index":0,"delta":null}]}`,
		"numeric content":     `{"choices":[{"index":0,"delta":{"content":5}}]}`,
		"object content":      `{"choices":[{"index":0,"delta":{"content":{}}}]}`,
	}
	for name, data := range cases {
		t.Run(name, func(t *testing.T) {
			var deltas []string
			err := emitSSEData(data, func(delta string) error {
				deltas = append(deltas, delta)
				return nil
			})
			if err == nil || !strings.Contains(err.Error(), "Invalid model SSE event") {
				t.Fatalf("want Invalid model SSE event, got %v", err)
			}
			if len(deltas) != 0 {
				t.Fatalf("unexpected deltas: %q", deltas)
			}
		})
	}
}

func collectSSE(t *testing.T, input string) ([]string, error) {
	t.Helper()
	var deltas []string
	err := readSSEStream(context.Background(), strings.NewReader(input), func(delta string) error {
		deltas = append(deltas, delta)
		return nil
	})
	return deltas, err
}

const deltaFrame = "data: {\"choices\":[{\"index\":0,\"delta\":{\"content\":\"hi\"}}]}\n\n"

func TestReadSSEStreamCompletesOnDone(t *testing.T) {
	deltas, err := collectSSE(t, "\uFEFF"+deltaFrame+"data: [DONE]\n\n")
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if len(deltas) != 1 || deltas[0] != "hi" {
		t.Fatalf("deltas = %q", deltas)
	}

	deltas, err = collectSSE(t, "data: [DONE]\n\n")
	if err != nil || len(deltas) != 0 {
		t.Fatalf("done-only stream: deltas=%q err=%v", deltas, err)
	}

	deltas, err = collectSSE(t, "data: {\"choices\":[{\"index\":0,\ndata: \"delta\":{\"content\":\"split\"}}]}\n\ndata: [DONE]\n\n")
	if err != nil || len(deltas) != 1 || deltas[0] != "split" {
		t.Fatalf("multi-line data: deltas=%q err=%v", deltas, err)
	}
}

func TestReadSSEStreamRequiresDone(t *testing.T) {
	if _, err := collectSSE(t, deltaFrame); !errors.Is(err, errModelStreamIncomplete) {
		t.Fatalf("missing DONE: want errModelStreamIncomplete, got %v", err)
	}
	if _, err := collectSSE(t, "data: [DONE]"); !errors.Is(err, errModelStreamIncomplete) {
		t.Fatalf("unterminated DONE line: want errModelStreamIncomplete, got %v", err)
	}
}

func TestReadSSEStreamErrorEvent(t *testing.T) {
	_, err := collectSSE(t, "event: error\ndata: {\"message\":\"bad\"}\n\n")
	var eventErr *UpstreamEventError
	if !errors.As(err, &eventErr) {
		t.Fatalf("want *UpstreamEventError, got %T: %v", err, err)
	}
	if eventErr.Error() != "Model returned an error event" {
		t.Errorf("message = %q", eventErr.Error())
	}
	if eventErr.UpstreamEvent != `{"message":"bad"}` {
		t.Errorf("upstreamEvent = %q", eventErr.UpstreamEvent)
	}
	if eventErr.DiagnosticName() != "Error" {
		t.Errorf("diagnostic name = %q", eventErr.DiagnosticName())
	}
	if eventErr.DiagnosticFields()["upstreamEvent"] != eventErr.UpstreamEvent {
		t.Errorf("diagnostic fields = %v", eventErr.DiagnosticFields())
	}

	long := strings.Repeat("x", 2500)
	_, err = collectSSE(t, "event: error\ndata: "+long+"\n\n")
	var longErr *UpstreamEventError
	if !errors.As(err, &longErr) {
		t.Fatalf("want *UpstreamEventError for long data, got %v", err)
	}
	if len(longErr.UpstreamEvent) != 2000 {
		t.Fatalf("upstreamEvent length = %d, want 2000", len(longErr.UpstreamEvent))
	}
}

func TestReadSSEStreamRejectsInvalidContent(t *testing.T) {
	_, err := collectSSE(t, "data: not-json\n\n")
	if err == nil || !strings.Contains(err.Error(), "Invalid model SSE event") {
		t.Fatalf("invalid JSON: got %v", err)
	}

	invalidUTF8 := string(append(append([]byte("data: "), 0xff), []byte("\n\n")...))
	if _, err := collectSSE(t, invalidUTF8); !errors.Is(err, errModelSSEInvalidUTF8) {
		t.Fatalf("invalid UTF-8: want errModelSSEInvalidUTF8, got %v", err)
	}

	oversizedLine := "data: " + strings.Repeat("a", maxSSEEventBytes) + "\n\n"
	_, err = collectSSE(t, oversizedLine)
	if !errors.Is(err, errModelSSETooLarge) || err.Error() != "Model SSE event is too large" {
		t.Fatalf("oversized line: want Model SSE event is too large, got %v", err)
	}

	oversizedEvent := "data: " + strings.Repeat("a", 600000) + "\n" + "data: " + strings.Repeat("b", 600000) + "\n\n"
	if _, err := collectSSE(t, oversizedEvent); !errors.Is(err, errModelSSETooLarge) {
		t.Fatalf("oversized event: want errModelSSETooLarge, got %v", err)
	}
}

func TestReadSSEStreamPropagatesEmitError(t *testing.T) {
	stop := errors.New("emit failed")
	calls := 0
	err := readSSEStream(context.Background(), strings.NewReader(deltaFrame+deltaFrame+"data: [DONE]\n\n"), func(string) error {
		calls++
		return stop
	})
	if !errors.Is(err, stop) {
		t.Fatalf("want emit failed, got %v", err)
	}
	if calls != 1 {
		t.Fatalf("emit calls = %d, want 1", calls)
	}
}
