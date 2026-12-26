package pluginhost

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"

	"xder-chat-bot/server/internal/hostplugin"
	"xder-chat-bot/server/internal/iterativepersona"
	"xder-chat-bot/server/internal/plugin"
	"xder-chat-bot/server/internal/proactiveplugin"
	"xder-chat-bot/server/internal/voiceplugin"
)

// DeclarativeMCPServer is one stdio MCP process declared by a plugin package.
type DeclarativeMCPServer struct {
	ID      string            `json:"id"`
	Command string            `json:"command"`
	Args    []string          `json:"args,omitempty"`
	Env     map[string]string `json:"env,omitempty"`
	Cwd     string            `json:"cwd,omitempty"`
}

// DeclarativeSkill is a bundled SKILL.md instruction file.
type DeclarativeSkill struct {
	Name        string `json:"name"`
	Description string `json:"description"`
	Path        string `json:"path"`
}

// PackageUI is an optional static web interface bundled with a plugin package.
// It is served from the package directory and rendered by the host inside a
// sandboxed iframe without same-origin privileges.
type PackageUI struct {
	Entry       string   `json:"entry"`
	Title       string   `json:"title,omitempty"`
	Description string   `json:"description,omitempty"`
	Slots       []string `json:"slots,omitempty"`
}

// Package is the read-only catalog record of a plugin. Native packages ship
// compiled Go code; declarative packages contain MCP declarations and skills.
type Package struct {
	ID          string `json:"id"`
	Name        string `json:"name"`
	Version     string `json:"version"`
	Description string `json:"description"`
	Kind        string `json:"kind"`
	Official    bool   `json:"official"`
	Native      bool   `json:"native"`
	// Core marks a built-in official plugin. 程序本身只提供界面，核心插件才是基础能力
	// 的提供者：它们随每个（含新建的）人物自动安装、不能卸载也不能停用，见
	// Manager.ensureCorePlugins / Manager.Uninstall / Manager.SetEnabled。
	// 只由 builtinPackages 设置；磁盘上的声明式插件包永远是 false。
	Core       bool                   `json:"-"`
	Config     []plugin.ConfigField   `json:"config,omitempty"`
	MCPServers []DeclarativeMCPServer `json:"mcpServers,omitempty"`
	Skills     []DeclarativeSkill     `json:"skills,omitempty"`
	UI         *PackageUI             `json:"ui,omitempty"`
	Dir        string                 `json:"-"`
}

var packageIDPattern = regexp.MustCompile(`^[a-z][a-z0-9_-]{1,31}$`)

func builtinPackages() map[string]*Package {
	packages := map[string]*Package{
		"voice":             {ID: "voice", Name: "语音消息、通话与声纹", Version: "2.1.0", Description: "官方语音原生插件：语音条、实时通话、声纹、模型可调用的声纹人物信息更新、共享引擎租约与独立数据管理。", Kind: "native", Official: true, Native: true, Config: voiceplugin.ConfigFields()},
		"terminal":          {ID: hostplugin.ID, Name: "宿主状态与时间", Version: hostplugin.Version, Description: "官方只读工具插件：向当前人物提供运行 XDerChatBot 的宿主机的当前时间、系统配置、CPU/内存负载与运行时长；不再提供任意终端或文件访问。", Kind: "native", Official: true, Native: true, Config: hostplugin.ConfigFields()},
		"proactive":         {ID: proactiveplugin.ID, Name: proactiveplugin.Manifest().Name, Version: proactiveplugin.Version, Description: proactiveplugin.Manifest().Description, Kind: "native", Official: true, Native: true, Config: proactiveplugin.ConfigFields()},
		iterativepersona.ID: {ID: iterativepersona.ID, Name: iterativepersona.Manifest().Name, Version: iterativepersona.Version, Description: iterativepersona.Manifest().Description, Kind: "native", Official: true, Native: true, Config: iterativepersona.ConfigFields()},
		// 「基础对话」没有独立的 Go 运行时，也不声明 ConfigFields：它承载的是宿主本来就有的
		// 三项设置——人物级模型接入（/api/v1/model-settings）、人物级核心系统提示词与分条规则
		// （/api/v1/characters/:cid/system-prompts）、会话级上下文窗口（/api/v1/sessions/:id/settings）。
		// 它是核心插件：程序本身只提供界面，没有它这个人物就连文字对话都发不出去。
		// 面板见 apps/web/src/plugins/panels/CoreChatPanel.tsx。
		"core-chat": {ID: "core-chat", Name: "基础对话", Version: "1.0.0", Description: "官方内置插件：提供基础的语言交互与文字行为，包括核心系统提示词、分条规则与上下文窗口。", Kind: "native", Official: true, Native: true},
		// 「角色立绘」同样是只声明槽位的原生插件：界面内容不走沙箱 iframe，而是由前端的命名
		// 槽位渲染（apps/web/src/plugins/live2d/slot.tsx）。所以 UI 只写 Slots、不写 Entry——
		// Entry 为空正是「没有界面文件、只有槽位」的表达。它没有独立的 Go 运行时，因此也
		// 不声明 Config：立绘怎么画完全归插件自己，宿主只把槽位摆好。
		"live2d": {ID: "live2d", Name: "角色立绘", Version: "1.0.0", Description: "官方内置插件：在聊天页呈现角色立绘（Live2D）。宽屏显示在左栏舞台，窄屏降级为消息区背景水印；模型不可用时回退静态头像。", Kind: "native", Official: true, Native: true, UI: &PackageUI{Title: "角色立绘", Slots: []string{"chat.stage", "chat.background"}}},
	}
	// 内置的官方插件全部是核心插件：界面由程序提供，能力由它们提供。缺了核心插件
	// 就没有对应的基础能力（尤其 core-chat：没有它就连文字对话都发不出去）。
	for _, pkg := range packages {
		pkg.Core = true
	}
	return packages
}

func loadPackages(dataDir string) (map[string]*Package, error) {
	packages := builtinPackages()
	root := filepath.Join(dataDir, "plugin-packages")
	entries, err := os.ReadDir(root)
	if errors.Is(err, os.ErrNotExist) {
		return packages, nil
	}
	if err != nil {
		return nil, fmt.Errorf("read plugin packages: %w", err)
	}
	for _, entry := range entries {
		if !entry.IsDir() {
			continue
		}
		dir := filepath.Join(root, entry.Name())
		raw, err := os.ReadFile(filepath.Join(dir, "plugin.json"))
		if err != nil {
			return nil, fmt.Errorf("read plugin package %s: %w", entry.Name(), err)
		}
		var pkg Package
		decoder := json.NewDecoder(strings.NewReader(string(raw)))
		decoder.DisallowUnknownFields()
		if err := decoder.Decode(&pkg); err != nil {
			return nil, fmt.Errorf("parse plugin package %s: %w", entry.Name(), err)
		}
		pkg.Dir = dir
		pkg.Native = false
		pkg.Official = false
		for i := range pkg.Config {
			field := &pkg.Config[i]
			if field.Type == "secret" {
				field.Type = "string"
				field.Secret = true
			}
		}
		if err := validateDeclarative(&pkg); err != nil {
			return nil, fmt.Errorf("plugin package %s: %w", entry.Name(), err)
		}
		if _, exists := packages[pkg.ID]; exists {
			return nil, fmt.Errorf("plugin package id %q is duplicated", pkg.ID)
		}
		packages[pkg.ID] = &pkg
	}
	return packages, nil
}

func validateDeclarative(pkg *Package) error {
	if !packageIDPattern.MatchString(pkg.ID) || pkg.ID == "voice" || pkg.ID == "mcp-bridge" {
		return errors.New("invalid or reserved plugin id")
	}
	if strings.TrimSpace(pkg.Name) == "" {
		pkg.Name = pkg.ID
	}
	if strings.TrimSpace(pkg.Version) == "" {
		return errors.New("version is required")
	}
	if len(pkg.MCPServers) == 0 && len(pkg.Skills) == 0 && pkg.UI == nil {
		return errors.New("package must declare mcpServers, skills or ui")
	}
	if pkg.UI != nil {
		entry := strings.TrimSpace(pkg.UI.Entry)
		if entry == "" {
			return errors.New("ui.entry is required when ui is declared")
		}
		pkg.UI.Entry = filepath.ToSlash(filepath.Clean(entry))
		if filepath.IsAbs(entry) || strings.HasPrefix(pkg.UI.Entry, "../") || pkg.UI.Entry == ".." {
			return errors.New("ui.entry must stay inside the package")
		}
		if filepath.Ext(pkg.UI.Entry) != ".html" {
			return errors.New("ui.entry must be an .html file")
		}
		info, err := os.Stat(filepath.Join(pkg.Dir, filepath.FromSlash(pkg.UI.Entry)))
		if err != nil {
			return fmt.Errorf("ui.entry not readable: %w", err)
		}
		if info.IsDir() {
			return errors.New("ui.entry must be a file")
		}
	}
	seenServers := map[string]bool{}
	for i := range pkg.MCPServers {
		srv := &pkg.MCPServers[i]
		if srv.ID == "" || seenServers[srv.ID] {
			return errors.New("MCP server ids must be unique and non-empty")
		}
		seenServers[srv.ID] = true
		if strings.TrimSpace(srv.Command) == "" {
			return fmt.Errorf("MCP server %s has no command", srv.ID)
		}
	}
	seenSkills := map[string]bool{}
	for _, skill := range pkg.Skills {
		if skill.Name == "" || seenSkills[skill.Name] {
			return errors.New("skill names must be unique and non-empty")
		}
		seenSkills[skill.Name] = true
		if skill.Path == "" || filepath.IsAbs(skill.Path) {
			return fmt.Errorf("skill %s path must be relative", skill.Name)
		}
	}
	if pkg.Kind == "" {
		if len(pkg.MCPServers) > 0 && len(pkg.Skills) > 0 {
			pkg.Kind = "bundle"
		} else if len(pkg.MCPServers) > 0 {
			pkg.Kind = "mcp"
		} else {
			pkg.Kind = "skills"
		}
	}
	if pkg.Kind != "mcp" && pkg.Kind != "skills" && pkg.Kind != "bundle" {
		return fmt.Errorf("invalid package kind %q", pkg.Kind)
	}
	return nil
}

func sortedPackages(packages map[string]*Package) []*Package {
	out := make([]*Package, 0, len(packages))
	for _, p := range packages {
		out = append(out, p)
	}
	sort.SliceStable(out, func(i, j int) bool {
		if out[i].Official != out[j].Official {
			return out[i].Official
		}
		return out[i].Name < out[j].Name
	})
	return out
}
