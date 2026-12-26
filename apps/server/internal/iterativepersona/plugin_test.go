package iterativepersona

import (
	"context"
	"encoding/json"
	"os"
	"strings"
	"testing"
	"unicode/utf8"

	"xder-chat-bot/server/internal/plugin"
)

func newTestPlugin(t *testing.T) *Plugin {
	t.Helper()
	dir := t.TempDir()
	return &Plugin{options: Options{CharacterID: "char-test", CharacterDir: dir, Config: DefaultConfig()}, active: true, statePath: statePath(dir), state: newState()}
}

func editForTest(t *testing.T, p *Plugin, raw string) editResult {
	t.Helper()
	encoded, err := p.updatePersona(context.Background(), json.RawMessage(raw))
	if err != nil { t.Fatalf("updatePersona(%s): %v", raw, err) }
	var result editResult
	if err := json.Unmarshal([]byte(encoded), &result); err != nil { t.Fatalf("decode tool result: %v", err) }
	return result
}

func TestIterativePersonaReplaceAppendClearPersistsVersions(t *testing.T) {
	p := newTestPlugin(t)
	first := editForTest(t, p, `{"action":"replace","content":"  我是大肥鱼。\r\n我相信好奇心。  "}`)
	if !first.Changed || first.Version != 1 || first.Persona != "我是大肥鱼。\n我相信好奇心。" || first.Chars != utf8.RuneCountInString(first.Persona) { t.Fatalf("first edit = %+v", first) }
	second := editForTest(t, p, `{"action":"append","content":"我喜欢在夜里慢慢聊天。"}`)
	if !second.Changed || second.Version != 2 || second.Persona != first.Persona+"\n\n我喜欢在夜里慢慢聊天。" { t.Fatalf("append = %+v", second) }
	same := editForTest(t, p, `{"action":"replace","content":"我是大肥鱼。\n我相信好奇心。\n\n我喜欢在夜里慢慢聊天。"}`)
	if same.Changed || same.Version != 2 || p.state.TotalEdits != 2 || len(p.state.Recent) != 2 { t.Fatalf("identical replace must be a no-op: %+v state=%+v", same, p.state.Persona) }
	loaded, err := loadState(p.statePath)
	if err != nil || loaded.Persona != p.state.Persona || loaded.TotalEdits != 2 || len(loaded.Recent) != 2 { t.Fatalf("persisted state = %+v, err=%v", loaded, err) }
	if loaded.Recent[0].Action != actionReplace || loaded.Recent[1].Action != actionAppend { t.Fatalf("ledger = %+v", loaded.Recent) }
	cleared := editForTest(t, p, `{"action":"clear"}`)
	if !cleared.Changed || cleared.Version != 3 || cleared.Persona != "" || cleared.Chars != 0 { t.Fatalf("clear = %+v", cleared) }
	info, err := os.Stat(p.statePath)
	if err != nil || info.Size() == 0 { t.Fatalf("state file missing: info=%v err=%v", info, err) }
}

func TestIterativePersonaRejectsOverLimitWithoutTruncatingOrWriting(t *testing.T) {
	p := newTestPlugin(t)
	first := editForTest(t, p, `{"action":"replace","content":"原有内容"}`)
	before, err := os.ReadFile(p.statePath)
	if err != nil { t.Fatalf("read state: %v", err) }
	tooLong := strings.Repeat("长", maxPersonaRunes+1)
	_, err = p.updatePersona(context.Background(), json.RawMessage(`{"action":"replace","content":"`+tooLong+`"}`))
	if err == nil || !strings.Contains(err.Error(), "未被截断") { t.Fatalf("over-limit error = %v", err) }
	if p.state.Persona.Content != first.Persona || p.state.Persona.Version != first.Version || p.state.TotalEdits != 1 { t.Fatalf("rejected edit changed state: %+v", p.state) }
	after, err := os.ReadFile(p.statePath)
	if err != nil || string(after) != string(before) { t.Fatalf("rejected edit changed file: err=%v before=%d after=%d", err, len(before), len(after)) }
	_, err = p.updatePersona(context.Background(), json.RawMessage(`{"action":"clear","content":"不能悄悄忽略"}`))
	if err == nil { t.Fatal("clear with content should fail") }
	_, err = p.updatePersona(context.Background(), json.RawMessage(`{"action":"replace","content":"   "}`))
	if err == nil { t.Fatal("replace with blank content should fail") }
}

func TestIterativePersonaPromptContainsOwnDocumentAndToolOnlyWhenEditable(t *testing.T) {
	p := newTestPlugin(t)
	editForTest(t, p, `{"action":"replace","content":"我喜欢诚实，也在学着表达自己的边界。"}`)
	sections := p.guidance(plugin.PromptRequest{Trigger: "chat", MessageType: "text"})
	if len(sections) != 1 || sections[0].Order != 60 || sections[0].Name != "iterative-persona.document" { t.Fatalf("sections = %+v", sections) }
	if !strings.Contains(sections[0].Text, "我喜欢诚实，也在学着表达自己的边界。") || !strings.Contains(sections[0].Text, ToolEdit) || !strings.Contains(sections[0].Text, "当前版本 v1") { t.Fatalf("editable prompt = %s", sections[0].Text) }
	p.options.Config.AllowSelfEdit = false
	readonly := p.guidance(plugin.PromptRequest{})[0].Text
	if !strings.Contains(readonly, "只读") || strings.Contains(readonly, ToolEdit) { t.Fatalf("readonly prompt = %s", readonly) }
	p.options.Config.Enabled = false
	if got := p.guidance(plugin.PromptRequest{}); len(got) != 0 { t.Fatalf("disabled prompt = %+v", got) }
}
