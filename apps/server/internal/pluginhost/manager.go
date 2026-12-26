// Package pluginhost owns the read-only plugin package catalog and builds one
// isolated plugin runtime per character. Native plugins and declarative MCP/
// skill packages enter through the same install/enable/config surface.
package pluginhost

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"time"

	"xder-chat-bot/server/internal/approval"
	"xder-chat-bot/server/internal/chat"
	"xder-chat-bot/server/internal/config"
	"xder-chat-bot/server/internal/diagnostics"
	"xder-chat-bot/server/internal/domain"
	"xder-chat-bot/server/internal/hostplugin"
	"xder-chat-bot/server/internal/iterativepersona"
	"xder-chat-bot/server/internal/plugin"
	"xder-chat-bot/server/internal/proactiveplugin"
	"xder-chat-bot/server/internal/store"
	"xder-chat-bot/server/internal/voiceplugin"
)

var (
	ErrPluginNotInstalled = errors.New("plugin is not installed for this character")
	ErrPluginBusy         = errors.New("plugin is busy")
)

// coreUninstallError / coreDisableError 是核心插件的统一拒绝文案。程序本身只提供界面，
// 核心插件是基础能力的提供者：卸载它等于让界面后面没有实现，停用同样会让人没法聊天。
func coreUninstallError() error {
	return domain.NewRequestError(http.StatusConflict, "这是官方核心插件，不能卸载；核心能力随人物自带，停用也会被拒绝。")
}

func coreDisableError() error {
	return domain.NewRequestError(http.StatusConflict, "核心插件不能停用：程序本身只提供界面，关掉它就没有基础聊天能力。")
}

type Options struct {
	DataDir     string
	VoiceRoot   string
	WarmVoice   bool
	Store       *store.Store
	Generations *chat.Generations
	Diagnostics *diagnostics.Diagnostics
	GetModel    func(characterID string) (domain.ModelStream, string)
	Approvals   *approval.Broker
	// DisableCorePlugins turns off the automatic install/enable of core packages for
	// existing and new characters. Only host-focused tests set it, so their prompt
	// assertions stay about the host and not about plugin contributions. Production
	// always leaves it false: 核心插件必须随人物自带。
	DisableCorePlugins bool
}

type Manager struct {
	opts     Options
	logs     *LogStore
	pool     *voiceplugin.EnginePool
	mu       sync.RWMutex
	packages map[string]*Package
	runtimes map[string]*plugin.Registry
}

type CatalogEntry struct {
	ID          string `json:"id"`
	Name        string `json:"name"`
	Version     string `json:"version"`
	Description string `json:"description"`
	Kind        string `json:"kind"`
	Official    bool   `json:"official"`
	// Core tells the UI this package is a built-in provider of baseline ability:
	// no uninstall entry, no disable switch. 见 Package.Core。
	Core         bool                 `json:"core"`
	Installed    bool                 `json:"installed"`
	Enabled      bool                 `json:"enabled"`
	State        string               `json:"state"`
	Error        string               `json:"error,omitempty"`
	InstalledAt  string               `json:"installedAt,omitempty"`
	UpdatedAt    string               `json:"updatedAt,omitempty"`
	ConfigSchema []plugin.ConfigField `json:"configSchema"`
	Config       map[string]any       `json:"config"`
	UI           *PackageUI           `json:"ui,omitempty"`
	Diagnostics  any                  `json:"diagnostics,omitempty"`
}
type Catalog struct {
	CharacterID string         `json:"characterId"`
	Plugins     []CatalogEntry `json:"plugins"`
}
type LogRecord = plugin.LogEntry

func New(options Options) (*Manager, error) {
	if options.Store == nil || options.Generations == nil {
		return nil, errors.New("plugin host dependencies are incomplete")
	}
	packages, err := loadPackages(options.DataDir)
	if err != nil {
		return nil, err
	}
	voiceRoot := options.VoiceRoot
	if voiceRoot == "" {
		voiceRoot = config.DefaultVoiceRoot(options.DataDir)
	}
	m := &Manager{opts: options, logs: NewLogStore(options.DataDir), pool: voiceplugin.NewEnginePool(voiceRoot), packages: packages, runtimes: make(map[string]*plugin.Registry)}
	m.migrateLegacyDefaultAssets()
	chars, err := options.Store.ListCharacters()
	if err != nil {
		return nil, err
	}
	for _, character := range chars {
		// 老库可能缺核心插件绑定（或被人为停用），启动时先补齐再建运行时。
		if !options.DisableCorePlugins {
			if err := m.ensureCorePlugins(character.ID); err != nil {
				return nil, fmt.Errorf("ensure core plugins for %s: %w", character.ID, err)
			}
		}
		runtime, err := m.buildRuntime(character.ID)
		if err != nil {
			return nil, fmt.Errorf("build plugin runtime for %s: %w", character.ID, err)
		}
		m.runtimes[character.ID] = runtime
	}
	return m, nil
}

func (m *Manager) Close(ctx context.Context) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	var errs []error
	for id, runtime := range m.runtimes {
		if err := runtime.Close(ctx); err != nil {
			errs = append(errs, err)
		}
		delete(m.runtimes, id)
	}
	return errors.Join(errs...)
}

// Runtime implements plugin.Resolver and returns the immutable current runtime pointer.
func (m *Manager) Runtime(characterID string) *plugin.Registry {
	m.mu.RLock()
	defer m.mu.RUnlock()
	if r := m.runtimes[characterID]; r != nil {
		return r
	}
	return m.runtimes[domain.DefaultCharacterID]
}

func (m *Manager) characterDir(characterID string) string {
	return filepath.Join(m.opts.DataDir, "characters", characterID)
}

func (m *Manager) buildRuntime(characterID string) (*plugin.Registry, error) {
	charDir := m.characterDir(characterID)
	runtime := plugin.NewRegistry(charDir)
	runtime.ConfigureScope(plugin.ScopeOptions{CharacterID: characterID})
	bindings, err := m.opts.Store.ListCharacterPlugins(characterID)
	if err != nil {
		return nil, err
	}
	for _, binding := range bindings {
		if !binding.Enabled {
			continue
		}
		pkg := m.packages[binding.PluginID]
		if pkg == nil {
			continue
		}
		normalized, err := normalizedConfig(pkg, binding.ConfigJSON)
		if err != nil {
			_ = runtime.Close(context.Background())
			return nil, fmt.Errorf("plugin %s config: %w", pkg.ID, err)
		}
		if pkg.Native && pkg.ID == hostplugin.ID {
			cfg, err := hostplugin.ParseConfig(normalized)
			if err != nil {
				_ = runtime.Close(context.Background())
				return nil, err
			}
			logger := plugin.NewScopedLogger(m.logs, characterID, pkg.ID, cfg.LogLevel)
			def := hostplugin.Definition(hostplugin.Options{CharacterID: characterID, Config: cfg, Logger: logger})
			if err := runtime.Register(def); err != nil {
				return nil, err
			}
			continue
		}
		if pkg.Native && pkg.ID == voiceplugin.ID {
			cfg, err := voiceplugin.ParseConfig(normalized)
			if err != nil {
				_ = runtime.Close(context.Background())
				return nil, err
			}
			cfg.WarmOnStart = cfg.WarmOnStart && m.opts.WarmVoice
			logger := plugin.NewScopedLogger(m.logs, characterID, pkg.ID, cfg.LogLevel)
			def := voiceplugin.Definition(voiceplugin.Options{CharacterID: characterID, DataDir: charDir, Store: m.opts.Store, Generations: m.opts.Generations, Diagnostics: m.opts.Diagnostics, Logger: logger, Pool: m.pool, Config: cfg, GetModel: m.opts.GetModel})
			if err := runtime.Register(def); err != nil {
				return nil, err
			}
			continue
		}
		if pkg.Native && pkg.ID == proactiveplugin.ID {
			cfg, err := proactiveplugin.ParseConfig(normalized)
			if err != nil {
				_ = runtime.Close(context.Background())
				return nil, err
			}
			logger := plugin.NewScopedLogger(m.logs, characterID, pkg.ID, cfg.LogLevel)
			def := proactiveplugin.Definition(proactiveplugin.Options{CharacterID: characterID, CharacterDir: charDir, Config: cfg, Logger: logger, Store: m.opts.Store, GetModel: m.opts.GetModel})
			if err := runtime.Register(def); err != nil {
				return nil, err
			}
			continue
		}
		if pkg.Native && pkg.ID == iterativepersona.ID {
			cfg, err := iterativepersona.ParseConfig(normalized)
			if err != nil {
				_ = runtime.Close(context.Background())
				return nil, err
			}
			logger := plugin.NewScopedLogger(m.logs, characterID, pkg.ID, cfg.LogLevel)
			def := iterativepersona.Definition(iterativepersona.Options{CharacterID: characterID, CharacterDir: charDir, Config: cfg, Logger: logger})
			if err := runtime.Register(def); err != nil {
				return nil, err
			}
			continue
		}
		logger := plugin.NewScopedLogger(m.logs, characterID, pkg.ID, "info")
		configCopy := configMaps(normalized)
		packageCopy := pkg
		def := plugin.Definition{Manifest: plugin.Manifest{ID: pkg.ID, Name: pkg.Name, Version: pkg.Version, Description: pkg.Description, Capabilities: declarativeCapabilities(pkg), DefaultEnabled: true}, Factory: func() plugin.Instance {
			return newDeclarativeRuntime(characterID, packageCopy, cloneMap(configCopy), logger)
		}}
		if err := runtime.Register(def); err != nil {
			return nil, err
		}
	}
	if err := runtime.StartEnabled(context.Background()); err != nil {
		m.opts.Diagnostics.Warn("plugin.runtime_partial_start", diagnostics.Fields{"characterId": characterID, "error": err})
	}
	return runtime, nil
}

// MatchRoute dispatches a plugin HTTP request using only that character's runtime.
func (m *Manager) MatchRoute(characterID, method, path string) *plugin.RouteMatch {
	runtime := m.Runtime(characterID)
	if runtime == nil {
		return nil
	}
	return runtime.MatchRoute(method, path)
}

func declarativeCapabilities(pkg *Package) []string {
	caps := []string{"config", "logs"}
	if len(pkg.MCPServers) > 0 {
		caps = append(caps, "tools", "mcp")
	}
	if len(pkg.Skills) > 0 {
		caps = append(caps, "skills", "prompt")
	}
	return caps
}
func normalizedConfig(pkg *Package, raw string) (json.RawMessage, error) {
	input := map[string]any{}
	if strings.TrimSpace(raw) != "" && raw != "null" {
		if err := json.Unmarshal([]byte(raw), &input); err != nil {
			return nil, err
		}
	}
	out, err := plugin.NormalizeConfig(pkg.Config, input, nil)
	if err != nil {
		return nil, err
	}
	b, err := json.Marshal(out)
	return b, err
}
func cloneMap(in map[string]any) map[string]any {
	out := make(map[string]any, len(in))
	for k, v := range in {
		out[k] = v
	}
	return out
}
func configMaps(raw json.RawMessage) map[string]any {
	out := map[string]any{}
	_ = json.Unmarshal(raw, &out)
	return out
}

func (m *Manager) reloadPackagesLocked() error {
	packages, err := loadPackages(m.opts.DataDir)
	if err != nil {
		return err
	}
	m.packages = packages
	return nil
}

func (m *Manager) ListCharacters() ([]domain.Character, error) { return m.opts.Store.ListCharacters() }
func (m *Manager) CreateCharacter(name, slug string) (domain.Character, error) {
	c, err := m.opts.Store.CreateCharacter(name, slug)
	if err != nil {
		return c, err
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	// 新人物和默认人物一样自带全部核心插件：没有这一步，新建的人物连对话都发不出去。
	if !m.opts.DisableCorePlugins {
		if err := m.ensureCorePlugins(c.ID); err != nil {
			return c, err
		}
	}
	runtime, err := m.buildRuntime(c.ID)
	if err == nil {
		m.runtimes[c.ID] = runtime
	}
	return c, err
}

// ensureCorePlugins installs every core package for one character and repairs a
// disabled core binding. Core plugins are the providers of baseline ability, so
// a character must always have them installed and enabled:
//
//   - missing binding -> installed with enabled=true and the default config "{}";
//   - existing but disabled -> re-enabled, keeping the user's config_json intact;
//   - existing and enabled -> untouched, no write at all.
//
// Repeated calls are therefore idempotent: a healthy character causes zero
// writes, and nothing here invents or overwrites user configuration. A stored
// config that no longer matches the package schema is reset to defaults before
// enabling, so one stale row cannot break startup.
func (m *Manager) ensureCorePlugins(characterID string) error {
	bindings, err := m.opts.Store.ListCharacterPlugins(characterID)
	if err != nil {
		return err
	}
	installed := make(map[string]domain.CharacterPluginBinding, len(bindings))
	for _, binding := range bindings {
		installed[binding.PluginID] = binding
	}
	ids := make([]string, 0, len(m.packages))
	for id := range m.packages {
		ids = append(ids, id)
	}
	sort.Strings(ids)
	for _, id := range ids {
		pkg := m.packages[id]
		if !pkg.Core {
			continue
		}
		existing, ok := installed[id]
		if !ok {
			if err := m.opts.Store.InstallCharacterPlugin(domain.CharacterPluginBinding{
				CharacterID: characterID,
				PluginID:    id,
				Version:     pkg.Version,
				Enabled:     true,
				ConfigJSON:  "{}",
			}); err != nil {
				return fmt.Errorf("install core plugin %s: %w", id, err)
			}
			continue
		}
		if existing.Enabled {
			continue
		}
		if normalized, err := normalizedConfig(pkg, existing.ConfigJSON); err != nil {
			_ = normalized
			if _, err := m.opts.Store.UpdateCharacterPluginConfig(characterID, id, "{}"); err != nil {
				return fmt.Errorf("reset core plugin %s config: %w", id, err)
			}
		}
		if _, err := m.opts.Store.SetCharacterPluginEnabled(characterID, id, true); err != nil {
			return fmt.Errorf("enable core plugin %s: %w", id, err)
		}
	}
	return nil
}

// PackageUIEntry reports the absolute directory of a declarative package's
// bundled web interface together with its manifest, or (nil, nil) when the
// package declares none. The caller resolves and validates file paths.
func (m *Manager) PackageUIEntry(characterID, pluginID string) (string, *PackageUI, error) {
	m.mu.RLock()
	pkg := m.packages[pluginID]
	m.mu.RUnlock()
	if pkg == nil || pkg.Native || pkg.UI == nil {
		return "", nil, nil
	}
	if characterID != "" {
		character, err := m.opts.Store.GetCharacter(characterID)
		if err != nil {
			return "", nil, err
		}
		if character == nil {
			return "", nil, domain.NewRequestError(404, "Character not found")
		}
	}
	return pkg.Dir, pkg.UI, nil
}

func (m *Manager) Catalog(characterID string) (Catalog, error) {
	m.mu.Lock()
	err := m.reloadPackagesLocked()
	m.mu.Unlock()
	if err != nil {
		return Catalog{}, err
	}
	character, err := m.opts.Store.GetCharacter(characterID)
	if err != nil {
		return Catalog{}, err
	}
	if character == nil {
		return Catalog{}, domain.NewRequestError(404, "Character not found")
	}
	bindings, err := m.opts.Store.ListCharacterPlugins(characterID)
	if err != nil {
		return Catalog{}, err
	}
	byID := map[string]domain.CharacterPluginBinding{}
	for _, b := range bindings {
		byID[b.PluginID] = b
	}
	runtime := m.Runtime(characterID)
	states := map[string]plugin.Snapshot{}
	if runtime != nil {
		for _, s := range runtime.Snapshots() {
			states[s.ID] = s
		}
	}
	m.mu.RLock()
	pkgs := sortedPackages(m.packages)
	m.mu.RUnlock()
	out := Catalog{CharacterID: characterID, Plugins: make([]CatalogEntry, 0, len(pkgs))}
	for _, pkg := range pkgs {
		e := CatalogEntry{ID: pkg.ID, Name: pkg.Name, Version: pkg.Version, Description: pkg.Description, Kind: pkg.Kind, Official: pkg.Official, Core: pkg.Core, ConfigSchema: append([]plugin.ConfigField{}, pkg.Config...), State: "available", Config: plugin.DefaultConfig(pkg.Config), UI: pkg.UI}
		for i := range e.ConfigSchema {
			if e.ConfigSchema[i].Secret {
				e.ConfigSchema[i].Default = nil
			}
		}
		if b, ok := byID[pkg.ID]; ok {
			e.Installed = true
			e.Enabled = b.Enabled
			e.InstalledAt = b.InstalledAt
			e.UpdatedAt = b.UpdatedAt
			e.State = "disabled"
			if normalized, err := normalizedConfig(pkg, b.ConfigJSON); err == nil {
				e.Config = configMaps(normalized)
			}
			if b.Enabled {
				if snap, ok := states[pkg.ID]; ok {
					e.State = string(snap.State)
					e.Error = snap.Error
				}
				e.Diagnostics = runtime.PluginDiagnostics(pkg.ID)
			}
		}
		e.Config = plugin.RedactConfig(pkg.Config, e.Config)
		out.Plugins = append(out.Plugins, e)
	}
	return out, nil
}

func (m *Manager) requirePackageLocked(id string) (*Package, error) {
	_ = m.reloadPackagesLocked()
	p := m.packages[id]
	if p == nil {
		return nil, domain.NewRequestError(404, "Plugin package not found")
	}
	return p, nil
}

func (m *Manager) rebuildLocked(characterID string) error {
	fresh, err := m.buildRuntime(characterID)
	if err != nil {
		return err
	}
	old := m.runtimes[characterID]
	m.runtimes[characterID] = fresh
	if old != nil {
		ctx, cancel := context.WithTimeout(context.Background(), 8*time.Second)
		err = old.Close(ctx)
		cancel()
	}
	return err
}

func (m *Manager) Install(characterID, pluginID string) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	pkg, err := m.requirePackageLocked(pluginID)
	if err != nil {
		return err
	}
	if character, err := m.opts.Store.GetCharacter(characterID); err != nil {
		return err
	} else if character == nil {
		return domain.NewRequestError(404, "Character not found")
	}
	config := "{}"
	enabled := true
	if existing, _ := m.opts.Store.GetCharacterPlugin(characterID, pluginID); existing != nil {
		config = existing.ConfigJSON
		enabled = existing.Enabled
	}
	if pkg.Core {
		// 核心插件总是启用状态；重复安装只是补齐绑定，不会把它关掉。
		enabled = true
	}
	if err := m.opts.Store.InstallCharacterPlugin(domain.CharacterPluginBinding{CharacterID: characterID, PluginID: pluginID, Version: pkg.Version, Enabled: enabled, ConfigJSON: config}); err != nil {
		return err
	}
	return m.rebuildLocked(characterID)
}

func (m *Manager) SetEnabled(characterID, pluginID string, enabled bool) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	// 停用核心插件等于把基础能力从界面后面抽走，直接拒绝；启用永远允许。
	if !enabled {
		if pkg := m.packages[pluginID]; pkg != nil && pkg.Core {
			return coreDisableError()
		}
	}
	binding, err := m.opts.Store.GetCharacterPlugin(characterID, pluginID)
	if err != nil {
		return err
	}
	if binding == nil {
		return ErrPluginNotInstalled
	}
	if !enabled && m.runtimes[characterID] != nil && m.runtimes[characterID].PluginBusy(pluginID) {
		return ErrPluginBusy
	}
	found, err := m.opts.Store.SetCharacterPluginEnabled(characterID, pluginID, enabled)
	if err != nil {
		return err
	}
	if !found {
		return ErrPluginNotInstalled
	}
	return m.rebuildLocked(characterID)
}

func (m *Manager) UpdateConfig(characterID, pluginID string, input map[string]any) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	binding, err := m.opts.Store.GetCharacterPlugin(characterID, pluginID)
	if err != nil {
		return err
	}
	if binding == nil {
		return ErrPluginNotInstalled
	}
	pkg, err := m.requirePackageLocked(pluginID)
	if err != nil {
		return err
	}
	if m.runtimes[characterID] != nil && m.runtimes[characterID].PluginBusy(pluginID) {
		return ErrPluginBusy
	}
	previous := configMaps([]byte(binding.ConfigJSON))
	normalized, err := plugin.NormalizeConfig(pkg.Config, input, previous)
	if err != nil {
		return domain.NewRequestError(400, err.Error())
	}
	raw, err := json.Marshal(normalized)
	if err != nil {
		return err
	}
	if _, err := m.opts.Store.UpdateCharacterPluginConfig(characterID, pluginID, string(raw)); err != nil {
		return err
	}
	return m.rebuildLocked(characterID)
}

func (m *Manager) Uninstall(characterID, pluginID string) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	if pkg := m.packages[pluginID]; pkg != nil && pkg.Core {
		return coreUninstallError()
	}
	binding, err := m.opts.Store.GetCharacterPlugin(characterID, pluginID)
	if err != nil {
		return err
	}
	if binding == nil {
		return ErrPluginNotInstalled
	}
	if m.runtimes[characterID] != nil && m.runtimes[characterID].PluginBusy(pluginID) {
		return ErrPluginBusy
	}
	if _, err := m.opts.Store.UninstallCharacterPlugin(characterID, pluginID); err != nil {
		return err
	}
	return m.rebuildLocked(characterID)
}

func (m *Manager) Logs(characterID, pluginID string, limit int) ([]LogRecord, error) {
	binding, err := m.opts.Store.GetCharacterPlugin(characterID, pluginID)
	if err != nil {
		return nil, err
	}
	if binding == nil {
		return nil, ErrPluginNotInstalled
	}
	return m.logs.Logs(characterID, pluginID, limit), nil
}
