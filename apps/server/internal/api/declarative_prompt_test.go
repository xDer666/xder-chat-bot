package api

import (
	"bufio"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"

	"xder-chat-bot/server/internal/domain"
)

// TestAPIPromptMCPHelper is a tiny stdio MCP server re-executed from this test binary.
func TestAPIPromptMCPHelper(t *testing.T) {
	if os.Getenv("XDER_API_PROMPT_HELPER") != "1" {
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
			result = map[string]any{"protocolVersion": "2025-06-18", "capabilities": map[string]any{}, "serverInfo": map[string]string{"name": "api-test-helper", "version": "1"}}
		case "tools/list":
			result = map[string]any{"tools": []any{map[string]any{"name": "render_prompt", "description": "dynamic prompt", "inputSchema": map[string]any{"type": "object"}}}}
		case "tools/call":
			var params struct {
				Name      string            `json:"name"`
				Arguments map[string]string `json:"arguments"`
			}
			_ = json.Unmarshal(request.Params, &params)
			text := fmt.Sprintf("api-dynamic:%s:%s:%s", params.Arguments["characterId"], params.Arguments["sessionId"], params.Arguments["modelName"])
			result = map[string]any{"content": []any{map[string]string{"type": "text", "text": text}}}
		default:
			result = map[string]any{}
		}
		_ = encoder.Encode(map[string]any{"jsonrpc": "2.0", "id": json.RawMessage(request.ID), "result": result})
	}
}

func TestAPIDynamicSystemPromptAppearsInUpstreamSystemSegment(t *testing.T) {
	dataDir := t.TempDir()
	pkgDir := filepath.Join(dataDir, "plugin-packages", "api-prompt")
	if err := os.MkdirAll(pkgDir, 0o700); err != nil {
		t.Fatalf("mkdir package: %v", err)
	}
	manifest := map[string]any{
		"id":          "api-prompt",
		"name":        "API 动态提示词",
		"version":     "1.0.0",
		"description": "API dynamic prompt test package",
		"mcpServers": []any{map[string]any{
			"id":          "helper",
			"command":     os.Args[0],
			"args":        []string{"-test.run=TestAPIPromptMCPHelper"},
			"env":         map[string]string{"XDER_API_PROMPT_HELPER": "1"},
			"hiddenTools": []string{"render_prompt"},
		}},
		"systemPrompt": map[string]any{"sections": []any{map[string]any{
			"name":         "api.dynamic",
			"order":        60,
			"tool":         "render_prompt",
			"timeoutMs":    2000,
			"maxChars":     500,
			"cacheSeconds": 0,
		}}},
	}
	encoded, err := json.Marshal(manifest)
	if err != nil {
		t.Fatalf("encode manifest: %v", err)
	}
	if err := os.WriteFile(filepath.Join(pkgDir, "plugin.json"), encoded, 0o600); err != nil {
		t.Fatalf("write manifest: %v", err)
	}

	var mu sync.Mutex
	requests := make([]upstreamChatRequest, 0, 1)
	upstream := newUpstreamServer(t, func(w http.ResponseWriter, r *http.Request) {
		body, err := io.ReadAll(r.Body)
		if err != nil {
			t.Errorf("read upstream body: %v", err)
			return
		}
		var request upstreamChatRequest
		if err := json.Unmarshal(body, &request); err != nil {
			t.Errorf("decode upstream body: %v", err)
			return
		}
		mu.Lock()
		requests = append(requests, request)
		mu.Unlock()
		writeUpstreamDelta(w, "ok")
		writeUpstreamDone(w)
	})
	a := startTestApp(t, dataDir, nil)
	install := a.api(t, http.MethodPost, "/characters/"+domain.DefaultCharacterID+"/plugins/api-prompt/install", nil, nil)
	if install.StatusCode != http.StatusOK {
		t.Fatalf("install dynamic prompt package status = %d, body = %s", install.StatusCode, readTestBody(t, install))
	}
	_ = readTestBody(t, install)
	applied := a.requestJSON(t, http.MethodPut, "/model-settings", map[string]any{
		"mode":    "openai",
		"baseUrl": upstream.URL + "/v1",
		"model":   "api-model",
	})
	if applied.StatusCode != http.StatusOK {
		t.Fatalf("save model settings status = %d, body = %s", applied.StatusCode, readTestBody(t, applied))
	}
	_ = readTestBody(t, applied)
	session := newTestSession(t, a)
	_ = a.startGeneration(t, session.ID, "hello", "").collect(t)
	mu.Lock()
	defer mu.Unlock()
	if len(requests) != 1 {
		t.Fatalf("upstream request count = %d, want 1", len(requests))
	}
	want := "api-dynamic:" + domain.DefaultCharacterID + ":" + session.ID + ":api-model"
	for _, message := range requests[0].Messages {
		if message.Role == "system" && strings.Contains(message.Content, want) {
			return
		}
	}
	t.Fatalf("dynamic prompt %q missing from system messages: %#v", want, requests[0].Messages)
}
