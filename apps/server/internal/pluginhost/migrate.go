package pluginhost

import (
	"encoding/json"
	"io"
	"os"
	"path/filepath"

	"xder-chat-bot/server/internal/domain"
)

// migrateLegacyDefaultAssets copies (never moves) first-version global voice
// data into the default character namespace. Copying keeps rollback safe.
func (m *Manager) migrateLegacyDefaultAssets() {
	root := m.opts.DataDir
	marker := filepath.Join(root, "plugins", ".character-migration-v1")
	if _, err := os.Stat(marker); err == nil {
		return
	}
	characterID := domain.DefaultCharacterID
	// Honor the previous global voice enable preference once on upgrade.
	if existing, err := m.opts.Store.GetCharacterPlugin(characterID, "voice"); err == nil && existing != nil {
		legacy := filepath.Join(root, "plugins", "state.json")
		if raw, readErr := os.ReadFile(legacy); readErr == nil {
			var state struct {
				Enabled map[string]bool `json:"enabled"`
			}
			if json.Unmarshal(raw, &state) == nil {
				if enabled, ok := state.Enabled["voice"]; ok && existing.Enabled != enabled {
					_, _ = m.opts.Store.SetCharacterPluginEnabled(characterID, "voice", enabled)
				}
			}
		}
	}
	legacyProfile := filepath.Join(root, "voice", "speaker", "profiles.json")
	newProfile := filepath.Join(root, "characters", characterID, "plugins", "voice", "speaker", "profiles.json")
	copyIfMissing(legacyProfile, newProfile)
	legacyAudio := filepath.Join(root, "voice-messages")
	newAudio := filepath.Join(root, "characters", characterID, "voice-messages")
	entries, err := os.ReadDir(legacyAudio)
	if err == nil {
		for _, entry := range entries {
			if entry.IsDir() || filepath.Ext(entry.Name()) != ".wav" {
				continue
			}
			copyIfMissing(filepath.Join(legacyAudio, entry.Name()), filepath.Join(newAudio, entry.Name()))
		}
	}
	_ = os.MkdirAll(filepath.Dir(marker), 0o700)
	_ = os.WriteFile(marker, []byte("1\n"), 0o600)
}

func copyIfMissing(src, dst string) bool {
	if _, err := os.Stat(dst); err == nil {
		return false
	}
	in, err := os.Open(src)
	if err != nil {
		return false
	}
	defer in.Close()
	if err := os.MkdirAll(filepath.Dir(dst), 0o700); err != nil {
		return false
	}
	out, err := os.OpenFile(dst, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o600)
	if err != nil {
		return false
	}
	_, copyErr := io.Copy(out, in)
	closeErr := out.Close()
	if copyErr != nil || closeErr != nil {
		_ = os.Remove(dst)
		return false
	}
	return true
}
