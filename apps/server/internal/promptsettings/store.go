// Package promptsettings stores optional, user-edited system prompts per character.
// Runtime protocols (reply JSON, speech, tools) stay in code and are not editable.
package promptsettings

import (
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"xder-chat-bot/server/internal/persona"
	"xder-chat-bot/server/internal/voiceprompts"
)

const (
	version          = 1
	MaxCoreRunes     = 8000
	MaxBubbleRunes   = 4000
	timestampLayout  = "2006-01-02T15:04:05.000Z"
)

type Defaults struct {
	CorePrompt   string `json:"corePrompt"`
	BubblePrompt string `json:"bubblePrompt"`
}

type Settings struct {
	CharacterID    string   `json:"characterId"`
	CorePrompt     string   `json:"corePrompt"`
	BubblePrompt   string   `json:"bubblePrompt"`
	Defaults       Defaults `json:"defaults"`
	Customized     bool     `json:"customized"`
	UpdatedAt      string   `json:"updatedAt,omitempty"`
	MaxCoreChars   int      `json:"maxCoreChars"`
	MaxBubbleChars int      `json:"maxBubbleChars"`
}

type storedFile struct {
	Version      int     `json:"version"`
	CorePrompt   *string `json:"corePrompt,omitempty"`
	BubblePrompt *string `json:"bubblePrompt,omitempty"`
	UpdatedAt    string  `json:"updatedAt,omitempty"`
}

type Store struct { dataDir string }

func New(dataDir string) *Store { return &Store{dataDir: dataDir} }

func DefaultValues() Defaults {
	return Defaults{CorePrompt: persona.CompanionPersona, BubblePrompt: voiceprompts.BubbleDelimiterGuidance}
}

func (s *Store) path(characterID string) string {
	return filepath.Join(s.dataDir, "characters", characterID, "system-prompts.json")
}

func (s *Store) load(characterID string) (*storedFile, error) {
	raw, err := os.ReadFile(s.path(characterID))
	if errors.Is(err, fs.ErrNotExist) { return nil, nil }
	if err != nil { return nil, err }
	var stored storedFile
	if err := json.Unmarshal(raw, &stored); err != nil { return nil, fmt.Errorf("parse system prompt settings: %w", err) }
	if stored.Version != version { return nil, fmt.Errorf("unsupported system prompt settings version %d", stored.Version) }
	return &stored, nil
}

// Get returns effective prompts, falling back per missing field to code defaults.
func (s *Store) Get(characterID string) (Settings, error) {
	defaults := DefaultValues()
	out := Settings{CharacterID: characterID, CorePrompt: defaults.CorePrompt, BubblePrompt: defaults.BubblePrompt, Defaults: defaults, MaxCoreChars: MaxCoreRunes, MaxBubbleChars: MaxBubbleRunes}
	stored, err := s.load(characterID)
	if err != nil || stored == nil { return out, err }
	if stored.CorePrompt != nil { out.CorePrompt = *stored.CorePrompt }
	if stored.BubblePrompt != nil { out.BubblePrompt = *stored.BubblePrompt }
	out.Customized = true
	out.UpdatedAt = stored.UpdatedAt
	return out, nil
}

func normalize(raw string, max int, label string) (string, error) {
	text := strings.ReplaceAll(raw, "\r\n", "\n")
	text = strings.ReplaceAll(text, "\r", "\n")
	text = strings.TrimSpace(text)
	for _, r := range text {
		if r != '\n' && r != '\t' && unicode.IsControl(r) { return "", fmt.Errorf("%s不能包含控制字符", label) }
	}
	if utf8.RuneCountInString(text) > max { return "", fmt.Errorf("%s最多 %d 个字符，当前 %d", label, max, utf8.RuneCountInString(text)) }
	return text, nil
}

func writeAtomic(path string, data []byte) error {
	temp := path + ".tmp"
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil { return err }
	_ = os.Remove(temp)
	file, err := os.OpenFile(temp, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600)
	if err != nil { return err }
	if _, err = file.Write(data); err != nil { _ = file.Close(); _ = os.Remove(temp); return err }
	if err = file.Sync(); err != nil { _ = file.Close(); _ = os.Remove(temp); return err }
	if err = file.Close(); err != nil { _ = os.Remove(temp); return err }
	if err = os.Rename(temp, path); err != nil { _ = os.Remove(temp); return err }
	return nil
}

// Update saves normalized prompts. Saving exactly both defaults removes the override.
func (s *Store) Update(characterID, core, bubble string) (Settings, error) {
	defaults := DefaultValues()
	cleanCore, err := normalize(core, MaxCoreRunes, "核心系统提示词")
	if err != nil { return Settings{}, err }
	cleanBubble, err := normalize(bubble, MaxBubbleRunes, "分条规则提示词")
	if err != nil { return Settings{}, err }
	path := s.path(characterID)
	if cleanCore == defaults.CorePrompt && cleanBubble == defaults.BubblePrompt {
		if err := os.Remove(path); err != nil && !errors.Is(err, fs.ErrNotExist) { return Settings{}, err }
		return s.Get(characterID)
	}
	stored := storedFile{Version: version, CorePrompt: &cleanCore, BubblePrompt: &cleanBubble, UpdatedAt: time.Now().UTC().Format(timestampLayout)}
	encoded, err := json.MarshalIndent(stored, "", "  ")
	if err != nil { return Settings{}, err }
	if err := writeAtomic(path, append(encoded, '\n')); err != nil { return Settings{}, err }
	return s.Get(characterID)
}
