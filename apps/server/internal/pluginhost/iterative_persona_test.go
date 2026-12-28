package pluginhost

import (
	"context"
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"xder-chat-bot/server/internal/plugin"
)

func TestIterativePersonaDeclarativeHostIntegration(t *testing.T) {
	if _, err := exec.LookPath("node"); err != nil {
		t.Skipf("node not found; skipping iterative-persona host integration: %v", err)
	}

	dataDir := t.TempDir()
	packages, err := loadPackages(dataDir)
	if err != nil {
		t.Fatalf("loadPackages() = %v", err)
	}
	pkg := packages["iterative-persona"]
	if pkg == nil {
		t.Fatal("iterative-persona package missing")
	}
	characterID := "char-integration"
	characterDir := filepath.Join(dataDir, "characters", characterID)
	registry := plugin.NewRegistry(filepath.Join(dataDir, "registry"))
	registry.ConfigureScope(plugin.ScopeOptions{CharacterID: characterID})
	config := plugin.DefaultConfig(pkg.Config)
	if err := registry.Register(plugin.Definition{
		Manifest: plugin.Manifest{ID: pkg.ID, Name: pkg.Name, Version: pkg.Version, DefaultEnabled: true},
		Factory: func() plugin.Instance {
			return newDeclarativeRuntime(characterID, pkg, cloneMap(config), nil, characterDir)
		},
	}); err != nil {
		t.Fatalf("register iterative-persona = %v", err)
	}
	if err := registry.StartEnabled(context.Background()); err != nil {
		t.Fatalf("start iterative-persona = %v", err)
	}

	tools := registry.Tools()
	byName := make(map[string]plugin.Tool, len(tools))
	for _, tool := range tools {
		byName[tool.Name] = tool
	}
	if len(tools) != 2 || byName["iterative_persona_edit"].Name == "" || byName["iterative_persona_aliases"].Name == "" {
		t.Fatalf("model tools = %+v, want iterative_persona_edit and iterative_persona_aliases", tools)
	}
	var schema map[string]any
	if err := json.Unmarshal(byName["iterative_persona_edit"].InputSchema, &schema); err != nil {
		t.Fatalf("decode edit schema = %v", err)
	}
	if schema["additionalProperties"] != false {
		t.Fatalf("edit schema additionalProperties = %v, want false", schema["additionalProperties"])
	}

	result, err := registry.CallTool(context.Background(), "iterative_persona_edit", json.RawMessage(`{"action":"replace","content":"我喜欢诚实。"}`))
	if err != nil {
		t.Fatalf("edit_persona = %v", err)
	}
	var receipt map[string]any
	if err := json.Unmarshal([]byte(result), &receipt); err != nil {
		t.Fatalf("decode edit receipt = %v", err)
	}
	if receipt["updated"] != true || receipt["changed"] != true || receipt["iterativePersona"] != "我喜欢诚实。" || receipt["version"] != float64(1) {
		t.Fatalf("edit receipt = %+v", receipt)
	}

	statePath := filepath.Join(characterDir, "plugins", "iterative-persona", "state.json")
	raw, err := os.ReadFile(statePath)
	if err != nil {
		t.Fatalf("read persisted state = %v", err)
	}
	if !strings.HasSuffix(string(raw), "\n") || !strings.Contains(string(raw), `"content": "我喜欢诚实。"`) {
		t.Fatalf("persisted state is not expected JSON: %s", raw)
	}

	sections := registry.PromptSections(plugin.PromptRequest{SessionID: "session-1", Trigger: "chat", MessageType: "text", ModelName: "model-test"})
	if len(sections) != 1 || sections[0].Name != "iterative-persona.document" || sections[0].Order != 60 || !strings.Contains(sections[0].Text, "我喜欢诚实。") || !strings.Contains(sections[0].Text, "当前版本 v1") {
		t.Fatalf("prompt sections = %+v", sections)
	}

	diagnostics, ok := registry.PluginDiagnostics("iterative-persona").(map[string]any)
	if !ok {
		t.Fatalf("diagnostics type = %T", registry.PluginDiagnostics("iterative-persona"))
	}
	if diagnostics["characterId"] != characterID || diagnostics["enabled"] != true || diagnostics["allowSelfEdit"] != true {
		t.Fatalf("diagnostics flags = %+v", diagnostics)
	}
	if !strings.Contains(string(mustJSON(t, diagnostics["tools"])), "iterative_persona_edit") {
		t.Fatalf("diagnostics tools = %v", diagnostics["tools"])
	}
	if err := registry.Close(context.Background()); err != nil {
		t.Fatalf("close first runtime = %v", err)
	}

	// A fresh registry must read the same state file and expose version 1.
	restarted := plugin.NewRegistry(filepath.Join(dataDir, "registry-restarted"))
	restarted.ConfigureScope(plugin.ScopeOptions{CharacterID: characterID})
	if err := restarted.Register(plugin.Definition{
		Manifest: plugin.Manifest{ID: pkg.ID, Name: pkg.Name, Version: pkg.Version, DefaultEnabled: true},
		Factory: func() plugin.Instance {
			return newDeclarativeRuntime(characterID, pkg, cloneMap(config), nil, characterDir)
		},
	}); err != nil {
		t.Fatalf("register restarted iterative-persona = %v", err)
	}
	if err := restarted.StartEnabled(context.Background()); err != nil {
		t.Fatalf("start restarted iterative-persona = %v", err)
	}
	defer restarted.Close(context.Background())
	restartedSections := restarted.PromptSections(plugin.PromptRequest{})
	if len(restartedSections) != 1 || !strings.Contains(restartedSections[0].Text, "我喜欢诚实。") || !strings.Contains(restartedSections[0].Text, "当前版本 v1") {
		t.Fatalf("restarted prompt sections = %+v", restartedSections)
	}
}

func mustJSON(t *testing.T, value any) []byte {
	t.Helper()
	raw, err := json.Marshal(value)
	if err != nil {
		t.Fatalf("marshal value = %v", err)
	}
	return raw
}
