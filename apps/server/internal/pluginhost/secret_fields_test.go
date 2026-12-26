package pluginhost

import (
	"encoding/json"
	"os"
	"path/filepath"
	"testing"

	"xder-chat-bot/server/internal/domain"
	"xder-chat-bot/server/internal/plugin"
	"xder-chat-bot/server/internal/store"
)

func TestCatalogSecretFields(t *testing.T) {
	dir := t.TempDir()
	value := t.Name()
	pkg := Package{
		ID: "sample", Version: "1.0.0",
		Skills: []DeclarativeSkill{{Name: "sample", Path: "sample.md"}},
		Config: []plugin.ConfigField{
			{Key: "alias", Type: "secret", Default: value},
			{Key: "flag", Type: "string", Secret: true, Default: value},
			{Key: "plain", Type: "string", Default: "visible"},
		},
	}
	manifest, err := json.Marshal(pkg)
	if err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(dir, "plugin-packages", pkg.ID)
	if err := os.MkdirAll(path, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(path, "plugin.json"), manifest, 0o600); err != nil {
		t.Fatal(err)
	}

	db, err := store.Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	m := &Manager{opts: Options{DataDir: dir, Store: db}}
	checkCatalog := func(installed bool) {
		t.Helper()
		catalog, err := m.Catalog(domain.DefaultCharacterID)
		if err != nil {
			t.Fatal(err)
		}
		for _, entry := range catalog.Plugins {
			if entry.ID != pkg.ID {
				continue
			}
			if entry.Installed != installed || len(entry.ConfigSchema) != 3 || entry.Config["plain"] != "visible" || entry.ConfigSchema[2].Default != "visible" {
				t.Fatal("unexpected catalog state or public defaults")
			}
			for i, key := range []string{"alias", "flag"} {
				f := entry.ConfigSchema[i]
				if f.Type != "string" || !f.Secret || f.Default != nil || entry.Config[key] != "********" {
					t.Fatalf("field %s was not redacted (installed=%v)", key, installed)
				}
				if m.packages[pkg.ID].Config[i].Default != value {
					t.Fatalf("catalog changed runtime default for %s", key)
				}
			}
			return
		}
		t.Fatal("missing sample package")
	}
	checkCatalog(false)

	saved := value + "-saved"
	previous := map[string]any{"alias": saved, "flag": saved}
	input := map[string]any{"alias": "", "flag": ""}
	config, err := plugin.NormalizeConfig(m.packages[pkg.ID].Config, input, previous)
	if err != nil || config["alias"] != saved || config["flag"] != saved {
		t.Fatalf("empty input did not preserve saved values: %v", err)
	}
	raw, err := json.Marshal(config)
	if err != nil {
		t.Fatal(err)
	}
	binding := domain.CharacterPluginBinding{CharacterID: domain.DefaultCharacterID, PluginID: pkg.ID, Version: pkg.Version, ConfigJSON: string(raw)}
	if err := db.InstallCharacterPlugin(binding); err != nil {
		t.Fatal(err)
	}
	checkCatalog(true)
}
