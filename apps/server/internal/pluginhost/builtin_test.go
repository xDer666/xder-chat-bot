package pluginhost

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestReleaseBuiltinIterativePersona(t *testing.T) {
	dataDir := t.TempDir()
	dir, err := releaseBuiltinIterativePersona(dataDir)
	if err != nil {
		t.Fatalf("releaseBuiltinIterativePersona() = %v", err)
	}
	wantRoot := filepath.Join(dataDir, "builtin-plugins", "iterative-persona")
	if dir != wantRoot {
		t.Fatalf("released directory = %q, want %q", dir, wantRoot)
	}
	for _, rel := range []string{
		"plugin.json",
		"mcp/server.mjs",
		"mcp/state.mjs",
		"mcp/prompt.mjs",
		"mcp/tools.mjs",
	} {
		info, err := os.Stat(filepath.Join(dir, rel))
		if err != nil {
			t.Fatalf("released %s: %v", rel, err)
		}
		if info.IsDir() {
			t.Fatalf("released %s is a directory", rel)
		}
	}

	manifest, err := readBuiltinIterativePersonaManifest(dir)
	if err != nil {
		t.Fatalf("readBuiltinIterativePersonaManifest() = %v", err)
	}
	if manifest.ID != "iterative-persona" || manifest.Kind != "mcp" {
		t.Fatalf("manifest identity = %q/%q, want iterative-persona/mcp", manifest.ID, manifest.Kind)
	}
	if !manifest.Official || !manifest.Core || manifest.Native {
		t.Fatalf("manifest flags = official=%v core=%v native=%v, want true/true/false", manifest.Official, manifest.Core, manifest.Native)
	}
	if manifest.Dir != dir {
		t.Fatalf("manifest dir = %q, want %q", manifest.Dir, dir)
	}

	// A later release must overwrite edits instead of trusting stale files.
	manifestPath := filepath.Join(dir, "plugin.json")
	if err := os.WriteFile(manifestPath, []byte(`{"id":"tampered"}`), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := releaseBuiltinIterativePersona(dataDir); err != nil {
		t.Fatalf("second release = %v", err)
	}
	raw, err := os.ReadFile(manifestPath)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(raw), `"id": "iterative-persona"`) {
		t.Fatalf("second release did not restore manifest: %s", raw)
	}
}
