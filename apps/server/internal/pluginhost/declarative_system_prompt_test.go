package pluginhost

import (
	"bufio"
	"context"
	"encoding/json"
	"fmt"
	"os"
	"strings"
	"testing"

	"xder-chat-bot/server/internal/plugin"
)

// TestPromptMCPHelper is re-executed as a tiny stdio MCP server; it keeps
// dynamic prompt tests independent of Node or an external MCP executable.
func TestPromptMCPHelper(t *testing.T) {
	if os.Getenv("XDER_PROMPT_MCP_HELPER") != "1" {
		return
	}
	scanner := bufio.NewScanner(os.Stdin)
	encoder := json.NewEncoder(os.Stdout)
	for scanner.Scan() {
		var request struct {
			ID     json.RawMessage `json:"id"`
			Method string          `json:"method"`
			Params json.RawMessage `json:"params"`
		}
		if json.Unmarshal(scanner.Bytes(), &request) != nil || len(request.ID) == 0 || request.Method == "notifications/initialized" {
			continue
		}
		result := map[string]any{}
		switch request.Method {
		case "initialize":
			result = map[string]any{"protocolVersion": "2025-06-18", "capabilities": map[string]any{}, "serverInfo": map[string]string{"name": "go-test-helper", "version": "1"}}
		case "tools/list":
			result = map[string]any{"tools": []any{map[string]any{"name": "render_prompt", "description": "dynamic prompt", "inputSchema": map[string]any{"type": "object"}}, map[string]any{"name": "echo", "description": "echo", "inputSchema": map[string]any{"type": "object"}}}}
		case "tools/call":
			var params struct {
				Name      string            `json:"name"`
				Arguments map[string]string `json:"arguments"`
			}
			_ = json.Unmarshal(request.Params, &params)
			if params.Name == "render_prompt" {
				result = map[string]any{"content": []any{map[string]string{"type": "text", "text": fmt.Sprintf("dynamic:%s:%s:%s", params.Arguments["characterId"], params.Arguments["sessionId"], params.Arguments["modelName"])}}}
			} else {
				result = map[string]any{"content": []any{map[string]string{"type": "text", "text": "echo"}}}
			}
		default:
			result = map[string]any{}
		}
		_ = encoder.Encode(map[string]any{"jsonrpc": "2.0", "id": json.RawMessage(request.ID), "result": result})
	}
}

func TestDeclarativeSystemPromptSections(t *testing.T) {
	pkg := &Package{
		ID: "prompt-test", Name: "Prompt test", Version: "1.0.0", Dir: t.TempDir(),
		MCPServers:   []DeclarativeMCPServer{{ID: "helper", Command: os.Args[0], Args: []string{"-test.run=TestPromptMCPHelper"}, Env: map[string]string{"XDER_PROMPT_MCP_HELPER": "1"}, HiddenTools: []string{"render_prompt"}}},
		SystemPrompt: &DeclarativeSystemPrompt{Sections: []DeclarativePromptSection{{Name: "test.dynamic", Order: 60, Tool: "render_prompt", TimeoutMs: 2000, MaxChars: 200, CacheSeconds: 10}}},
	}
	runtime := plugin.NewRegistry(t.TempDir())
	runtime.ConfigureScope(plugin.ScopeOptions{CharacterID: "char-1"})
	if err := runtime.Register(plugin.Definition{Manifest: plugin.Manifest{ID: pkg.ID, Name: pkg.Name, Version: pkg.Version, DefaultEnabled: true}, Factory: func() plugin.Instance { return newDeclarativeRuntime("char-1", pkg, map[string]any{}, nil) }}); err != nil {
		t.Fatal(err)
	}
	if err := runtime.StartEnabled(context.Background()); err != nil {
		t.Fatal(err)
	}
	defer runtime.Close(context.Background())
	if got := runtime.Tools(); len(got) != 1 {
		t.Fatalf("hidden prompt tool leaked into model tools: %d", len(got))
	}
	sections := runtime.PromptSections(plugin.PromptRequest{SessionID: "session-1", Trigger: "chat", MessageType: "text", ModelName: "model-test"})
	if len(sections) != 1 {
		t.Fatalf("sections = %+v", sections)
	}
	if sections[0].Name != "test.dynamic" || sections[0].Order != 60 || sections[0].Text != "dynamic:char-1:session-1:model-test" {
		t.Fatalf("unexpected section = %+v", sections[0])
	}
	if strings.TrimSpace(sections[0].Text) == "" {
		t.Fatal("dynamic text unexpectedly empty")
	}
}
