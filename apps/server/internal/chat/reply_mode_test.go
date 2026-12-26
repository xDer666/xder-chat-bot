package chat

import (
	"context"
	"testing"

	"xder-chat-bot/server/internal/domain"
)

func TestParseStructuredReplyControlObject(t *testing.T) {
	tests := []struct {
		name  string
		raw   string
		ok    bool
		mode  string
		tone  string
		reply string
	}{
		{name: "voice header", raw: "{\"mode\":\"voice\",\"tone\":\"撒娇\"}", ok: true, mode: "voice", tone: "撒娇"},
		{name: "text header", raw: "{\"mode\":\"text\",\"tone\":\"\"}", ok: true, mode: "text"},
		{name: "chinese mode", raw: "{\"mode\":\"语音\",\"tone\":\"温柔\"}", ok: true, mode: "voice", tone: "温柔"},
		{name: "full envelope with escaped newline", raw: "{\"mode\":\"voice\",\"tone\":\"温柔\",\"reply\":\"你好\\n主人\"}", ok: true, mode: "voice", tone: "温柔", reply: "你好\n主人"},
		{name: "missing mode", raw: "{\"tone\":\"温柔\"}", ok: false},
		{name: "unknown mode", raw: "{\"mode\":\"video\",\"tone\":\"温柔\"}", ok: false},
		{name: "tone wrong type", raw: "{\"mode\":\"voice\",\"tone\":123}", ok: false},
		{name: "malformed json", raw: "{\"mode\":\"voice\",\"tone\":\"温柔\"", ok: false},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			parsed, ok := parseStructuredReply(test.raw)
			if ok != test.ok {
				t.Fatalf("parseStructuredReply ok = %v, want %v", ok, test.ok)
			}
			if !ok {
				return
			}
			if parsed.Mode != test.mode || parsed.Tone != test.tone || parsed.Reply != test.reply {
				t.Fatalf("parsed = %+v, want mode=%q tone=%q reply=%q", parsed, test.mode, test.tone, test.reply)
			}
		})
	}
}

func TestFindStructuredReplyHeaderEndIgnoresBracesInStrings(t *testing.T) {
	text := "  {\"mode\":\"voice\",\"tone\":\"温柔}带笑\\\"\"}  \n正文"
	end := findStructuredReplyHeaderEnd(text)
	if end < 0 {
		t.Fatal("complete JSON control object was not detected")
	}
	if text[end] != '}' {
		t.Fatalf("end points at %q, want closing brace", text[end])
	}
	var trailing string
	if end+1 < len(text) {
		trailing = text[end+1:]
	}
	if trailing != "  \n正文" {
		t.Fatalf("bytes after control object = %q", trailing)
	}
}

func TestRunStructuredReplyHeaderChoosesVoiceAndStreamsBody(t *testing.T) {
	store := newFakeStore()
	store.addSession("session-a")
	generations := newTestGenerations(store, nil, nil, nil, nil)
	t.Cleanup(generations.Shutdown)
	model := newFakeModel(func(state *fakeModelState, ctx context.Context, messages []domain.ModelMessage, emit func(string) error) error {
		for _, delta := range []string{"{\"mode\":\"vo", "ice\",\"tone\":\"撒娇\"}\n你", "好呀"} {
			if err := emit(delta); err != nil {
				return err
			}
		}
		return nil
	})
	prepared, err := generations.Prepare("session-a", domain.GenerationRequest{Content: "想我了吗", GenerationID: "gen-json-voice"}, model, "openai", domain.GenerationDiagnosticContext{})
	if err != nil {
		t.Fatalf("Prepare returned error: %v", err)
	}
	var events []domain.ChatEvent
	messages, err := prepared.Run(func(event domain.ChatEvent) error {
		events = append(events, event)
		return nil
	})
	if err != nil {
		t.Fatalf("Run returned error: %v", err)
	}
	wantTypes := []string{"start", "replyMode", "tone", "delta", "delta"}
	if len(events) != len(wantTypes) {
		t.Fatalf("events = %+v, want types %v", events, wantTypes)
	}
	for index, want := range wantTypes {
		if events[index].Type != want {
			t.Fatalf("event %d type = %q, want %q", index, events[index].Type, want)
		}
	}
	if events[1].Mode == nil || *events[1].Mode != "voice" {
		t.Fatalf("replyMode event = %+v, want voice", events[1])
	}
	if events[2].Instruction == nil || *events[2].Instruction != "撒娇" {
		t.Fatalf("tone event = %+v, want 撒娇", events[2])
	}
	if events[3].Text == nil || *events[3].Text != "你" || events[4].Text == nil || *events[4].Text != "好呀" {
		t.Fatalf("body deltas = %+v, want streaming 你 then 好呀", events[3:])
	}
	if len(messages) != 1 || messages[0].Content != "你好呀" {
		t.Fatalf("voice result = %+v, want one message with body only", messages)
	}
}
