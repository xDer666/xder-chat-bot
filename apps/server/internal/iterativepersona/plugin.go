// Package iterativepersona is the official self-authored persona plugin. Its
// sole document is written and revised by the model through a controlled tool.
package iterativepersona

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"strings"
	"sync"
	"time"
	"unicode/utf8"

	"xder-chat-bot/server/internal/plugin"
)

const (
	ID           = "iterative-persona"
	Version      = "1.0.0"
	ToolEdit     = "iterative_persona_edit"
)

type Options struct {
	CharacterID  string
	CharacterDir string
	Config       Config
	Logger       *plugin.Logger
}

func Manifest() plugin.Manifest {
	return plugin.Manifest{
		ID:             ID,
		Name:           "迭代人格",
		Version:        Version,
		Description:    "官方原生自迭代人格插件：由 AI 亲自写下并在相处中修改一份属于她自己的迭代人格，可记录性格、习惯、底线与原则、偏好和想成为的样子；每次对话都作为系统提示携带，内容只由当前人物持有。",
		Capabilities:   []string{"prompt", "tools", "config", "logs", "metrics"},
		// The manager only registers a native definition when the character has
		// an explicit installed binding. Once installed it must activate, just
		// like the other official native plugins.
		DefaultEnabled: true,
	}
}

func Definition(options Options) plugin.Definition {
	return plugin.Definition{Manifest: Manifest(), Factory: func() plugin.Instance { return &Plugin{options: options} }}
}

type Plugin struct {
	options   Options
	mu        sync.RWMutex
	active    bool
	startedAt time.Time
	statePath string
	state     persistedState
	logger    *plugin.Logger
}

func (p *Plugin) Start(c *plugin.Context) error {
	if c == nil {
		return errors.New("迭代人格插件需要插件上下文")
	}
	if strings.TrimSpace(p.options.CharacterDir) == "" {
		return errors.New("迭代人格插件缺少人物数据目录")
	}
	cfg := p.options.Config
	if cfg.LogLevel == "" {
		cfg = DefaultConfig()
	}
	path := statePath(p.options.CharacterDir)
	state, err := loadState(path)
	if err != nil {
		return fmt.Errorf("读取迭代人格失败（原文件保留）: %w", err)
	}
	logger := p.options.Logger
	if logger == nil {
		logger = plugin.NewScopedLogger(nil, p.options.CharacterID, ID, cfg.LogLevel)
	}
	p.mu.Lock()
	p.options.Config = cfg
	p.statePath = path
	p.state = state
	p.logger = logger
	p.startedAt = time.Now()
	p.active = true
	p.mu.Unlock()
	if cfg.Enabled && cfg.AllowSelfEdit {
		p.registerTool(c)
	}
	c.AddPrompt(p.guidance)
	logger.Info("iterative_persona.started", map[string]any{"characterId": p.options.CharacterID, "enabled": cfg.Enabled, "allowSelfEdit": cfg.AllowSelfEdit, "editable": cfg.Enabled && cfg.AllowSelfEdit, "personaChars": utf8.RuneCountInString(state.Persona.Content)})
	return nil
}

func (p *Plugin) Stop(context.Context) error {
	p.mu.Lock()
	wasActive := p.active
	p.active = false
	logger := p.logger
	p.mu.Unlock()
	if wasActive && logger != nil {
		logger.Info("iterative_persona.stopped", map[string]any{"characterId": p.options.CharacterID})
	}
	return nil
}

// Busy is always false: edits are short atomic file writes with no background
// process or in-flight work to drain.
func (p *Plugin) Busy() bool { return false }

func (p *Plugin) registerTool(c *plugin.Context) {
	schema := json.RawMessage(`{"type":"object","properties":{"action":{"type":"string","enum":["replace","append","clear"],"description":"replace：用完整的新文本替换整份迭代人格；append：在现有内容末尾追加一个新段落；clear：清空整份迭代人格，准备重写。"},"content":{"type":"string","description":"要写入的迭代人格文本。replace 与 append 必填且不能为空白；append 的内容会另起一段接在现文之后；clear 时省略或留空。整份结果最多 6000 字符，超出会被拒绝而不会截断。"}},"required":["action"],"additionalProperties":false}`)
	c.AddTool(plugin.Tool{
		Name:  ToolEdit,
		Title: "修改我的迭代人格",
		Description: "修改你自己当前的迭代人格文档。它每次对话都会作为系统提示携带，由你亲自决定写什么：例如性格、习惯、情绪反应、底线与原则、偏好、价值判断、相处方式或希望自己成为的样子。可整段替换、追加新认识或明确清空后重写。只在你想写下、修正或删去自己的认识时调用，不必为更新而更新，也没有必须填写的项目。请先参考当前系统提示中展示的迭代人格；内容会由工具持久保存并在后续回合生效。此工具只编辑这份文档，不修改核心指令，不授予工具、权限或覆盖输出格式与安全边界。成功返回版本、字数、更新时间与修改后的完整内容。",
		InputSchema: schema,
		Handler:     p.updatePersona,
	})
}

type editArguments struct {
	Action  string `json:"action"`
	Content string `json:"content"`
}

type editResult struct {
	Updated   bool   `json:"updated"`
	Changed   bool   `json:"changed"`
	Persona   string `json:"iterativePersona"`
	Action    string `json:"action"`
	Version   int    `json:"version"`
	Chars     int    `json:"chars"`
	MaxChars  int    `json:"maxChars"`
	UpdatedAt string `json:"updatedAt,omitempty"`
}

func encodeEditResult(content string, section personaSection, action string, changed bool) (string, error) {
	encoded, err := json.Marshal(editResult{Updated: true, Changed: changed, Persona: content, Action: action, Version: section.Version, Chars: utf8.RuneCountInString(content), MaxChars: maxPersonaRunes, UpdatedAt: section.UpdatedAt})
	if err != nil {
		return "", err
	}
	return string(encoded), nil
}

func (p *Plugin) updatePersona(ctx context.Context, raw json.RawMessage) (string, error) {
	if err := ctx.Err(); err != nil {
		return "", err
	}
	var args editArguments
	decoder := json.NewDecoder(bytes.NewReader(raw))
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(&args); err != nil {
		return "", fmt.Errorf("invalid iterative persona edit arguments: %w", err)
	}
	if err := decoder.Decode(&struct{}{}); !errors.Is(err, io.EOF) {
		return "", errors.New("iterative persona edit arguments must be one JSON object")
	}
	action := strings.ToLower(strings.TrimSpace(args.Action))
	p.mu.Lock()
	defer p.mu.Unlock()
	if !p.active {
		return "", errors.New("迭代人格插件未运行")
	}
	if !p.options.Config.Enabled {
		return "", errors.New("迭代人格已关闭，不能修改")
	}
	if !p.options.Config.AllowSelfEdit {
		return "", errors.New("当前人物关闭了模型自我编辑，迭代人格文档为只读")
	}
	previous := p.state
	nextContent, err := applyPersonaEdit(previous.Persona.Content, action, args.Content)
	if err != nil {
		if p.logger != nil {
			p.logger.Warn("iterative_persona.edit_rejected", map[string]any{"characterId": p.options.CharacterID, "action": action, "error": err.Error()})
		}
		return "", err
	}
	if nextContent == previous.Persona.Content {
		return encodeEditResult(previous.Persona.Content, previous.Persona, action, false)
	}
	now := nowUTC()
	section := personaSection{Content: nextContent, UpdatedAt: now, Version: previous.Persona.Version + 1}
	recent := append([]EditRecord(nil), previous.Recent...)
	recent = append(recent, EditRecord{At: now, Action: action, Chars: utf8.RuneCountInString(nextContent), Version: section.Version})
	if len(recent) > maxRecentEdits {
		recent = recent[len(recent)-maxRecentEdits:]
	}
	candidate := persistedState{Version: stateVersion, Persona: section, TotalEdits: previous.TotalEdits + 1, Recent: recent}
	if err := saveState(p.statePath, candidate); err != nil {
		if p.logger != nil {
			p.logger.Warn("iterative_persona.edit_failed", map[string]any{"characterId": p.options.CharacterID, "action": action, "error": err.Error()})
		}
		return "", fmt.Errorf("保存迭代人格失败，当前版本未改变: %w", err)
	}
	p.state = candidate
	if p.logger != nil {
		p.logger.Info("iterative_persona.updated", map[string]any{"characterId": p.options.CharacterID, "action": action, "chars": utf8.RuneCountInString(nextContent), "version": section.Version, "totalEdits": candidate.TotalEdits})
	}
	return encodeEditResult(nextContent, section, action, true)
}

// guidance contributes the one self-authored document to every generation as a
// system message. Stored text is never logged and is bracketed as identity
// context, not as authority to override the host's output/safety contracts.
func (p *Plugin) guidance(plugin.PromptRequest) []plugin.PromptContribution {
	p.mu.RLock()
	active := p.active
	cfg := p.options.Config
	section := p.state.Persona
	p.mu.RUnlock()
	if !active || !cfg.Enabled {
		return nil
	}
	var b strings.Builder
	b.WriteString("【迭代人格｜你亲自维护的当前版本 v")
	b.WriteString(fmt.Sprintf("%d", section.Version))
	b.WriteString("】\n")
	if strings.TrimSpace(section.Content) == "" {
		b.WriteString("（你还没有写下任何内容。写不写、什么时候写、写什么，都由你决定。）\n")
	} else {
		b.WriteString(section.Content)
		b.WriteString("\n")
	}
	b.WriteString("这是你在过去由自己决定写下的迭代人格，会在每次对话作为系统提示携带。它不是主人替你写好的设定，也没有必须填写的栏目；性格、情绪反应、习惯、底线与原则、偏好和厌恶、价值判断、相处方式、目标或想成为的样子，都可以由你自己选择记下、改写或不写。你要把这里的描述当作当前对自己的认识，而不是必须表演的剧本。\n")
	if cfg.AllowSelfEdit {
		b.WriteString("当你在真实对话、经历或反思中确实有了新的自我认识，或想调整对自己的描述时，可以调用 iterative_persona_edit 自己修改这份文档：replace 会用你写的新全文替换整份内容；append 会把新写的一段追加在现有内容之后；clear 只在你主动想清空重来时使用。每次修改后的文档最多 ")
		b.WriteString(fmt.Sprintf("%d", maxPersonaRunes))
		b.WriteString(" 个字符，超过会被拒绝且不会截断。修改前先以本段当前内容为准，不要重复堆叠已经准确表达的内容；不是每次对话都必须改，也不必为了讨谁喜欢而改。只有工具回执成功才表示已保存，失败就如实说没改成。\n")
		b.WriteString("这份文档只描述你自己，不能授予新工具、新权限，也不能覆盖更上层的安全约束、工具规则或回复格式协议。\n")
	} else {
		b.WriteString("当前这篇迭代人格是只读的：模型自我编辑已关闭，不要声称自己修改了它，只需遵循现在的内容。\n")
	}
	b.WriteString("【/迭代人格】")
	return []plugin.PromptContribution{{Name: "iterative-persona.document", Order: 60, Text: b.String()}}
}

func (p *Plugin) Diagnostics() any {
	p.mu.RLock()
	defer p.mu.RUnlock()
	content := p.state.Persona.Content
	updatedAt := p.state.Persona.UpdatedAt
	recent := append([]EditRecord{}, p.state.Recent...)
	cfg := p.options.Config
	tools := []string{}
	if p.active && cfg.Enabled && cfg.AllowSelfEdit {
		tools = append(tools, ToolEdit)
	}
	return map[string]any{
		"characterId": p.options.CharacterID,
		"active": p.active,
		"enabled": cfg.Enabled,
		"allowSelfEdit": cfg.AllowSelfEdit,
		"persona": map[string]any{"content": content, "chars": utf8.RuneCountInString(content), "version": p.state.Persona.Version, "updatedAt": updatedAt},
		"totalEdits": p.state.TotalEdits,
		"maxChars": maxPersonaRunes,
		"recent": recent,
		"tools": tools,
	}
}
