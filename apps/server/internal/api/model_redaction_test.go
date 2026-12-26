package api

import (
	"bytes"
	"os"
	"path/filepath"
	"testing"

	"xder-chat-bot/server/internal/diagnostics"
	"xder-chat-bot/server/internal/domain"
	"xder-chat-bot/server/internal/store"
)

func TestResolveModelRedactsStoredValue(t *testing.T) {
	dir := t.TempDir()
	db, err := store.Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()

	value := t.Name()
	settings := domain.ModelSettingsRequest{Mode: domain.ModelModeOpenAI, BaseURL: "https://example.invalid/v1", Model: "test", APIKey: &value}
	if err := db.SaveModelSettings(domain.DefaultCharacterID, settings); err != nil {
		t.Fatal(err)
	}
	s := &Server{store: db, diag: diagnostics.NewWithOptions(dir, diagnostics.Options{RetentionDays: 1})}
	if s.resolveModel(domain.DefaultCharacterID).config.APIKey != value {
		t.Fatal("stored model value was not restored")
	}

	s.diag.Info("probe", diagnostics.Fields{"message": "echo: " + value})
	files, err := filepath.Glob(filepath.Join(s.diag.RuntimeDir, "*.jsonl"))
	if err != nil || len(files) != 1 {
		t.Fatalf("expected one temporary diagnostic file, got %d: %v", len(files), err)
	}
	data, err := os.ReadFile(files[0])
	if err != nil {
		t.Fatal(err)
	}
	if bytes.Contains(data, []byte(value)) || !bytes.Contains(data, []byte("echo: [REDACTED]")) {
		t.Fatal("restored model value was not redacted in diagnostics")
	}
}
