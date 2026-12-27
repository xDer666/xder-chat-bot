package api

import (
	"encoding/json"
	"net/http"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"testing"

	"xder-chat-bot/server/internal/domain"
	"xder-chat-bot/server/internal/pluginhost"
)

// corePluginIDs 是 builtinPackages 里登记的全部官方核心插件。程序本身只提供界面，
// 这些包提供基础能力，所以它们必须随每个（含新建的）人物自带、启用、且不可卸载/停用。
var corePluginIDs = []string{"core-chat", "iterative-persona", "live2d", "proactive", "terminal", "voice"}

func catalogByID(t *testing.T, a *testApp, characterID string) map[string]pluginhost.CatalogEntry {
	t.Helper()
	header := make(http.Header)
	if characterID != "" {
		header.Set("X-Xder-Character-Id", characterID)
	}
	response := a.api(t, http.MethodGet, "/characters/"+characterIDOr(characterID)+"/plugins", nil, header)
	if response.StatusCode != http.StatusOK {
		body := readTestBody(t, response)
		t.Fatalf("catalog status = %d, body = %s", response.StatusCode, body)
	}
	catalog := decodeTestJSON[pluginhost.Catalog](t, response)
	out := make(map[string]pluginhost.CatalogEntry, len(catalog.Plugins))
	for _, entry := range catalog.Plugins {
		out[entry.ID] = entry
	}
	return out
}

func characterIDOr(characterID string) string {
	if characterID == "" {
		return domain.DefaultCharacterID
	}
	return characterID
}

func TestAppAutoInstallsCorePluginsForEveryCharacter(t *testing.T) {
	dataDir := t.TempDir()
	a := startTestApp(t, dataDir, func(options *Options) {
		options.DisableCorePlugins = false
	})

	// 默认人物：六个官方插件全部已安装并启用，并且都带 core 标记。
	installed := catalogByID(t, a, "")
	for _, id := range corePluginIDs {
		entry, ok := installed[id]
		if !ok {
			t.Fatalf("catalog has no %q entry", id)
		}
		if !entry.Core || !entry.Installed || !entry.Enabled {
			t.Fatalf("%s entry = %+v, want core+installed+enabled", id, entry)
		}
	}
	baseChat := installed["core-chat"]
	if baseChat.Name != "基础对话" || baseChat.Version != "1.0.0" {
		t.Fatalf("core-chat entry = %+v, want 基础对话 v1.0.0", baseChat)
	}
	// live2d 是只声明槽位的内置插件：没有独立的 Go 运行时，界面内容由前端槽位
	// （apps/web/src/plugins/live2d）提供。ui.entry 必须留空——非空会被前端当成沙箱 iframe
	// 页面加载，而内置包并没有那套文件；ui.slots 必须把舞台与水印两个槽位都声明出来，
	// 否则前端不知道该把这个插件的立绘放进哪一栏。
	live2d := installed["live2d"]
	if live2d.UI == nil {
		t.Fatalf("live2d entry has no ui block: %+v", live2d)
	}
	if live2d.UI.Entry != "" {
		t.Fatalf("live2d ui.entry = %q, want empty (builtin slot-only plugin)", live2d.UI.Entry)
	}
	if got, want := strings.Join(live2d.UI.Slots, ","), "chat.stage,chat.background"; got != want {
		t.Fatalf("live2d ui.slots = %q, want %q", got, want)
	}
	// Kind 描述包形态，不等于 Native（是否有编译进宿主的 Go 运行时）。
	if live2d.Kind != "builtin" {
		t.Fatalf("live2d kind = %q, want builtin", live2d.Kind)
	}
	if coreChat := installed["core-chat"]; coreChat.Kind != "builtin" {
		t.Fatalf("core-chat kind = %q, want builtin", coreChat.Kind)
	}
	for _, id := range []string{"voice", "terminal", "proactive"} {
		if entry := installed[id]; entry.Kind != "native" {
			t.Fatalf("%s kind = %q, want native", id, entry.Kind)
		}
	}
	if entry := installed["iterative-persona"]; entry.Kind != "mcp" {
		t.Fatalf("iterative-persona kind = %q, want mcp", entry.Kind)
	}

	// 新建人物同样自带全部核心插件。
	created := a.requestJSON(t, http.MethodPost, "/characters", map[string]any{"name": "第二个人物", "slug": "second-character"})
	if created.StatusCode != http.StatusCreated {
		body := readTestBody(t, created)
		t.Fatalf("create character status = %d, body = %s", created.StatusCode, body)
	}
	second := decodeTestJSON[domain.Character](t, created)
	secondCatalog := catalogByID(t, a, second.ID)
	for _, id := range corePluginIDs {
		entry, ok := secondCatalog[id]
		if !ok || !entry.Installed || !entry.Enabled {
			t.Fatalf("second character %s entry = %+v (want installed+enabled)", id, entry)
		}
	}

	// 用户改过的配置不会被自动安装覆盖。
	voiceConfig := a.requestJSON(t, http.MethodPut, "/characters/"+domain.DefaultCharacterID+"/plugins/voice/config", map[string]any{"config": map[string]any{"messagesEnabled": false}})
	if voiceConfig.StatusCode != http.StatusOK {
		body := readTestBody(t, voiceConfig)
		t.Fatalf("update voice config status = %d, body = %s", voiceConfig.StatusCode, body)
	}

	// 重启后不重复安装，配置保留，仍然启用（幂等）。
	a.close()
	restarted := startTestApp(t, dataDir, func(options *Options) {
		options.DisableCorePlugins = false
	})
	reinstalled := catalogByID(t, restarted, "")
	for _, id := range corePluginIDs {
		if entry := reinstalled[id]; !entry.Installed || !entry.Enabled {
			t.Fatalf("after restart %s entry = %+v, want installed+enabled", id, entry)
		}
	}
	if got := reinstalled["voice"].Config["messagesEnabled"]; got != false {
		t.Fatalf("voice messagesEnabled after restart = %v, want false (user config kept)", got)
	}
	bindings, err := restarted.app.store.ListCharacterPlugins(domain.DefaultCharacterID)
	if err != nil {
		t.Fatalf("ListCharacterPlugins() = %v", err)
	}
	ids := make([]string, 0, len(bindings))
	for _, binding := range bindings {
		ids = append(ids, binding.PluginID)
	}
	sort.Strings(ids)
	want := append([]string(nil), corePluginIDs...)
	sort.Strings(want)
	if strings.Join(ids, ",") != strings.Join(want, ",") {
		t.Fatalf("default character bindings = %v, want exactly %v", ids, want)
	}
}

func TestAppRejectsUninstallingAndDisablingCorePlugins(t *testing.T) {
	a := startTestApp(t, t.TempDir(), func(options *Options) {
		options.DisableCorePlugins = false
	})
	base := "/characters/" + domain.DefaultCharacterID + "/plugins/"

	uninstall := a.api(t, http.MethodPost, base+"core-chat/uninstall", nil, nil)
	if uninstall.StatusCode != http.StatusConflict {
		body := readTestBody(t, uninstall)
		t.Fatalf("uninstall status = %d, body = %s, want 409", uninstall.StatusCode, body)
	}
	if message := errorMessage(t, uninstall); !strings.Contains(message, "不能卸载") {
		t.Fatalf("uninstall error = %q, want 不能卸载", message)
	}

	disable := a.requestJSON(t, http.MethodPut, base+"core-chat/enabled", map[string]any{"enabled": false})
	if disable.StatusCode != http.StatusConflict {
		body := readTestBody(t, disable)
		t.Fatalf("disable status = %d, body = %s, want 409", disable.StatusCode, body)
	}
	if message := errorMessage(t, disable); !strings.Contains(message, "核心插件不能停用") {
		t.Fatalf("disable error = %q, want 核心插件不能停用", message)
	}

	// 启用永远允许（重启一个挂掉的运行时也走这条路）。
	enable := a.requestJSON(t, http.MethodPut, base+"core-chat/enabled", map[string]any{"enabled": true})
	if enable.StatusCode != http.StatusOK {
		body := readTestBody(t, enable)
		t.Fatalf("enable status = %d, body = %s", enable.StatusCode, body)
	}
	_ = readTestBody(t, enable)

	// 核心插件仍然在清单里，且没有掉成未安装。
	if entry := catalogByID(t, a, "")["core-chat"]; !entry.Installed || !entry.Enabled || !entry.Core {
		t.Fatalf("core-chat entry after rejected calls = %+v", entry)
	}
}

// 声明式插件包永远不是核心插件：没有 core 标记、不会被自动安装、可以正常卸载。
func TestAppKeepsDeclarativePackagesOutOfCorePlugins(t *testing.T) {
	dataDir := t.TempDir()
	pkgDir := filepath.Join(dataDir, "plugin-packages", "demo-skills")
	if err := os.MkdirAll(pkgDir, 0o700); err != nil {
		t.Fatalf("mkdir package: %v", err)
	}
	manifest := map[string]any{
		"id":          "demo-skills",
		"name":        "演示技能",
		"version":     "0.1.0",
		"description": "测试用的声明式插件包",
		"kind":        "skills",
		"skills": []any{map[string]any{
			"name":        "demo",
			"description": "演示技能",
			"path":        "SKILL.md",
		}},
	}
	encoded, err := json.Marshal(manifest)
	if err != nil {
		t.Fatalf("encode manifest: %v", err)
	}
	if err := os.WriteFile(filepath.Join(pkgDir, "plugin.json"), encoded, 0o600); err != nil {
		t.Fatalf("write manifest: %v", err)
	}
	if err := os.WriteFile(filepath.Join(pkgDir, "SKILL.md"), []byte("# demo\n"), 0o600); err != nil {
		t.Fatalf("write skill: %v", err)
	}

	a := startTestApp(t, dataDir, func(options *Options) {
		options.DisableCorePlugins = false
	})
	entry := catalogByID(t, a, "")["demo-skills"]
	if entry.ID != "demo-skills" {
		t.Fatalf("declarative package missing from catalog: %+v", entry)
	}
	if entry.Core {
		t.Fatalf("declarative package marked core: %+v", entry)
	}
	if entry.Installed {
		t.Fatalf("declarative package was auto-installed: %+v", entry)
	}
	base := "/characters/" + domain.DefaultCharacterID + "/plugins/demo-skills"
	if install := a.api(t, http.MethodPost, base+"/install", nil, nil); install.StatusCode != http.StatusOK {
		body := readTestBody(t, install)
		t.Fatalf("install declarative package status = %d, body = %s", install.StatusCode, body)
	}
	uninstall := a.api(t, http.MethodPost, base+"/uninstall", nil, nil)
	if uninstall.StatusCode != http.StatusOK {
		body := readTestBody(t, uninstall)
		t.Fatalf("uninstall declarative package status = %d, body = %s, want 200", uninstall.StatusCode, body)
	}
	_ = readTestBody(t, uninstall)
}
