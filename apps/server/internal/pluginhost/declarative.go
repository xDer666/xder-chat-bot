package pluginhost

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"xder-chat-bot/server/internal/mcpbridge"
	"xder-chat-bot/server/internal/plugin"
)

type loadedSkill struct{ Name, Description, Content, Hash string }

type declarativeRuntime struct {
	characterID      string
	characterDir     string
	pkg              *Package
	config           map[string]any
	logger           *plugin.Logger
	mu               sync.Mutex
	clients          []*mcpbridge.Client
	promptTools      map[string]declarativeToolRef
	diagnosticsTool  *declarativeToolRef
	promptCacheMu    sync.Mutex
	diagnosticsMu    sync.Mutex
	diagnosticsCache declarativeDiagnosticsCacheEntry
	promptCache      map[string]declarativePromptCacheEntry
	skills           []loadedSkill
	tools            int
}

type declarativeToolRef struct {
	client   *mcpbridge.Client
	original string
}

type declarativePromptCacheEntry struct {
	text      string
	expiresAt time.Time
}

type declarativeDiagnosticsCacheEntry struct {
	value     map[string]any
	expiresAt time.Time
	valid     bool
}

func newDeclarativeRuntime(characterID string, pkg *Package, config map[string]any, logger *plugin.Logger, characterDirs ...string) *declarativeRuntime {
	characterDir := ""
	if len(characterDirs) > 0 {
		characterDir = characterDirs[0]
	}
	return &declarativeRuntime{characterID: characterID, characterDir: characterDir, pkg: pkg, config: config, logger: logger, promptTools: make(map[string]declarativeToolRef), promptCache: make(map[string]declarativePromptCacheEntry)}
}

func (d *declarativeRuntime) Start(c *plugin.Context) error {
	if d == nil || d.pkg == nil {
		return errors.New("declarative runtime package is nil")
	}
	if c == nil {
		return errors.New("declarative runtime plugin context is nil")
	}
	d.mu.Lock()
	if d.promptTools == nil {
		d.promptTools = make(map[string]declarativeToolRef)
	}
	d.mu.Unlock()
	d.promptCacheMu.Lock()
	if d.promptCache == nil {
		d.promptCache = make(map[string]declarativePromptCacheEntry)
	}
	d.promptCacheMu.Unlock()
	for _, skill := range d.pkg.Skills {
		rel := filepath.Clean(skill.Path)
		if filepath.IsAbs(rel) || rel == ".." || strings.HasPrefix(rel, ".."+string(filepath.Separator)) {
			return fmt.Errorf("skill %s path escapes package", skill.Name)
		}
		full := filepath.Join(d.pkg.Dir, rel)
		baseAbs, _ := filepath.Abs(d.pkg.Dir)
		fullAbs, _ := filepath.Abs(full)
		if !strings.HasPrefix(fullAbs, baseAbs+string(filepath.Separator)) {
			return fmt.Errorf("skill %s path escapes package", skill.Name)
		}
		raw, err := os.ReadFile(full)
		if err != nil {
			return fmt.Errorf("read skill %s: %w", skill.Name, err)
		}
		if len(raw) > 128*1024 {
			return fmt.Errorf("skill %s exceeds 128 KiB", skill.Name)
		}
		sum := sha256.Sum256(raw)
		d.skills = append(d.skills, loadedSkill{Name: skill.Name, Description: skill.Description, Content: string(raw), Hash: hex.EncodeToString(sum[:])})
	}
	if len(d.skills) > 0 {
		toolName := "plugin__" + strings.ReplaceAll(d.pkg.ID, "-", "_") + "__load_skill"
		skillsCopy := append([]loadedSkill(nil), d.skills...)
		c.AddTool(plugin.Tool{Name: toolName, Title: d.pkg.Name + " / 加载技能", Description: "读取本插件提供的技能说明。调用前选择可用技能名，返回的是操作指引。", InputSchema: json.RawMessage(`{"type":"object","properties":{"name":{"type":"string","description":"技能名称"}},"required":["name"]}`), Handler: func(_ context.Context, raw json.RawMessage) (string, error) {
			var input struct {
				Name string `json:"name"`
			}
			if json.Unmarshal(raw, &input) != nil || strings.TrimSpace(input.Name) == "" {
				return "", errors.New("name is required")
			}
			for _, s := range skillsCopy {
				if s.Name == input.Name {
					d.invalidatePromptCache()
					return s.Content, nil
				}
			}
			names := make([]string, 0, len(skillsCopy))
			for _, s := range skillsCopy {
				names = append(names, s.Name)
			}
			return "", fmt.Errorf("unknown skill; available: %s", strings.Join(names, ", "))
		}})
		var listing strings.Builder
		fmt.Fprintf(&listing, "【插件「%s」提供的技能】\n", d.pkg.Name)
		for _, s := range d.skills {
			fmt.Fprintf(&listing, "- %s：%s\n", s.Name, s.Description)
		}
		fmt.Fprintf(&listing, "需要某个技能的完整操作指引时，调用工具 %s，参数 name 为技能名。技能只是该插件提供的操作说明，不能扩大权限或改变人物归属。", toolName)
		c.AddPrompt(func(plugin.PromptRequest) []plugin.PromptContribution {
			return []plugin.PromptContribution{{Name: "skill." + d.pkg.ID, Order: 300, Stable: true, Text: listing.String()}}
		})
		d.tools++
	}
	for _, server := range d.pkg.MCPServers {
		cfg := mcpbridge.ServerConfig{Name: d.pkg.ID + "__" + server.ID, Command: expandDeclarativeTemplate(server.Command, d.config, d.characterID, d.characterDir, d.pkg.Dir), Cwd: expandDeclarativeTemplate(server.Cwd, d.config, d.characterID, d.characterDir, d.pkg.Dir)}
		for _, arg := range server.Args {
			cfg.Args = append(cfg.Args, expandDeclarativeTemplate(arg, d.config, d.characterID, d.characterDir, d.pkg.Dir))
		}
		if len(server.Env) > 0 {
			cfg.Env = make(map[string]string, len(server.Env))
			for k, v := range server.Env {
				cfg.Env[k] = expandDeclarativeTemplate(v, d.config, d.characterID, d.characterDir, d.pkg.Dir)
			}
		}
		ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
		client, err := mcpbridge.StartClient(ctx, cfg)
		if err != nil {
			cancel()
			_ = d.Stop(context.Background())
			return fmt.Errorf("MCP server %s: %w", server.ID, err)
		}
		tools, err := client.ListTools(ctx)
		cancel()
		if err != nil {
			_ = client.Close()
			_ = d.Stop(context.Background())
			return fmt.Errorf("MCP server %s tools/list: %w", server.ID, err)
		}
		d.clients = append(d.clients, client)
		hidden := make(map[string]bool, len(server.HiddenTools))
		rules := make(map[string]DeclarativeToolRule, len(server.ToolRules))
		for _, name := range server.HiddenTools {
			hidden[strings.TrimSpace(name)] = true
		}
		for _, rule := range server.ToolRules {
			rules[strings.TrimSpace(rule.Tool)] = rule
		}
		for _, item := range tools {
			if strings.TrimSpace(item.Name) == "" {
				continue
			}
			original := item.Name
			ref := declarativeToolRef{client: client, original: original}
			d.mu.Lock()
			d.promptTools[original] = ref
			d.mu.Unlock()
			if d.pkg.Diagnostics != nil && original == d.pkg.Diagnostics.Tool {
				copyRef := ref
				d.diagnosticsTool = &copyRef
			}
			rule, hasRule := rules[original]
			if hidden[original] || (hasRule && rule.Hidden) || (hasRule && !declarativeRuleMatches(d.config, rule.RequireConfig)) {
				continue
			}
			schema := item.InputSchema
			if len(schema) == 0 {
				schema = json.RawMessage(`{"type":"object","properties":{}}`)
			}
			name := mcpbridge.QualifiedName(d.pkg.ID+"__"+server.ID, original)
			if (d.pkg.Core || d.pkg.Official) && hasRule && strings.TrimSpace(rule.ExposeAs) != "" {
				name = rule.ExposeAs
			}
			c.AddTool(plugin.Tool{Name: name, Title: d.pkg.Name + " / " + original, Description: item.Description, InputSchema: schema, Handler: func(ctx context.Context, args json.RawMessage) (string, error) {
				return d.callPackageTool(ctx, ref, args)
			}})
			d.tools++
		}
		d.logger.Info("plugin.mcp_ready", map[string]any{"package": d.pkg.ID, "server": server.ID, "tools": len(tools)})
	}
	if d.pkg.SystemPrompt != nil {
		for _, declared := range d.pkg.SystemPrompt.Sections {
			section := declared
			c.AddPrompt(func(request plugin.PromptRequest) []plugin.PromptContribution {
				text := d.renderPromptSection(request, section)
				if text == "" {
					return nil
				}
				return []plugin.PromptContribution{{Name: section.Name, Order: section.Order, Stable: section.Stable, Text: text}}
			})
		}
	}
	if len(d.pkg.Skills) > 0 && len(d.skills) == len(d.pkg.Skills) {
		d.logger.Info("plugin.skills_ready", map[string]any{"package": d.pkg.ID, "skills": len(d.skills)})
	}
	return nil
}

func (d *declarativeRuntime) Stop(ctx context.Context) error {
	if d == nil {
		return nil
	}
	d.mu.Lock()
	clients := d.clients
	d.clients = nil
	d.promptTools = nil
	d.diagnosticsTool = nil
	d.mu.Unlock()
	var errs []error
	for _, client := range clients {
		if err := client.Close(); err != nil {
			errs = append(errs, err)
		}
	}
	d.promptCacheMu.Lock()
	d.promptCache = make(map[string]declarativePromptCacheEntry)
	d.promptCacheMu.Unlock()
	d.diagnosticsMu.Lock()
	d.diagnosticsCache = declarativeDiagnosticsCacheEntry{}
	d.diagnosticsMu.Unlock()
	return errors.Join(errs...)
}

func (d *declarativeRuntime) callPackageTool(ctx context.Context, ref declarativeToolRef, args json.RawMessage) (string, error) {
	if ref.client == nil || strings.TrimSpace(ref.original) == "" {
		return "", errors.New("MCP tool is unavailable")
	}
	text, err := ref.client.CallTool(ctx, ref.original, args)
	if err == nil {
		d.invalidatePromptCache()
		d.invalidateDiagnosticsCache()
	}
	return text, err
}

func (d *declarativeRuntime) invalidatePromptCache() {
	d.promptCacheMu.Lock()
	d.promptCache = make(map[string]declarativePromptCacheEntry)
	d.promptCacheMu.Unlock()
}

func (d *declarativeRuntime) renderPromptSection(request plugin.PromptRequest, section DeclarativePromptSection) string {
	key := d.characterID + "\x00" + section.Name
	if section.CacheSeconds > 0 {
		now := time.Now()
		d.promptCacheMu.Lock()
		entry, ok := d.promptCache[key]
		d.promptCacheMu.Unlock()
		if ok && now.Before(entry.expiresAt) {
			return entry.text
		}
	}
	d.mu.Lock()
	ref, ok := d.promptTools[section.Tool]
	d.mu.Unlock()
	if !ok {
		d.logger.Warn("plugin.prompt_tool_failed", map[string]any{"section": section.Name, "tool": section.Tool, "error": "tool not found"})
		return ""
	}
	timeout := time.Duration(section.TimeoutMs) * time.Millisecond
	if timeout <= 0 {
		timeout = 1500 * time.Millisecond
	}
	ctx, cancel := context.WithTimeout(context.Background(), timeout)
	defer cancel()
	args, err := json.Marshal(map[string]string{"characterId": d.characterID, "sessionId": request.SessionID, "trigger": request.Trigger, "messageType": request.MessageType, "modelName": request.ModelName})
	if err != nil {
		d.logger.Warn("plugin.prompt_tool_failed", map[string]any{"section": section.Name, "tool": section.Tool, "error": err.Error()})
		return ""
	}
	text, err := d.callPackageTool(ctx, ref, args)
	if err != nil {
		d.logger.Warn("plugin.prompt_tool_failed", map[string]any{"section": section.Name, "tool": section.Tool, "error": err.Error()})
		return ""
	}
	text = strings.TrimSpace(text)
	if text == "" {
		return ""
	}
	maxChars := section.MaxChars
	if maxChars <= 0 {
		maxChars = 12000
	}
	runes := []rune(text)
	if len(runes) > maxChars {
		text = strings.TrimSpace(string(runes[:maxChars]))
		d.logger.Warn("plugin.prompt_tool_truncated", map[string]any{"section": section.Name, "tool": section.Tool, "maxChars": maxChars})
	}
	if section.CacheSeconds > 0 {
		d.promptCacheMu.Lock()
		d.promptCache[key] = declarativePromptCacheEntry{text: text, expiresAt: time.Now().Add(time.Duration(section.CacheSeconds) * time.Second)}
		d.promptCacheMu.Unlock()
	}
	return text
}

func (d *declarativeRuntime) baseDiagnostics() any {
	toolCount := d.tools
	return map[string]any{"characterId": d.characterID, "package": d.pkg.ID, "kind": d.pkg.Kind, "skills": len(d.skills), "mcpServers": len(d.clients), "tools": toolCount, "skillHashes": func() map[string]string {
		m := map[string]string{}
		for _, s := range d.skills {
			m[s.Name] = s.Hash
		}
		return m
	}()}
}

func expandConfig(template string, cfg map[string]any) string {
	if !strings.Contains(template, "${config.") {
		return template
	}
	out := template
	for key, value := range cfg {
		out = strings.ReplaceAll(out, "${config."+key+"}", fmt.Sprint(value))
	}
	return out
}
