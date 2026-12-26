package iterativepersona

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
)

const (
	stateVersion       = 1
	maxPersonaRunes    = 6000
	maxRecentEdits     = 40
	timestampLayout    = "2006-01-02T15:04:05.000Z"
	actionReplace      = "replace"
	actionAppend       = "append"
	actionClear        = "clear"
)

type personaSection struct {
	Content   string `json:"content,omitempty"`
	UpdatedAt string `json:"updatedAt,omitempty"`
	Version   int    `json:"version,omitempty"`
}

// EditRecord is the non-sensitive audit ledger entry. It records shape and
// size, never the persona text or the model's private reasoning.
type EditRecord struct {
	At      string `json:"at"`
	Action  string `json:"action"`
	Chars   int    `json:"chars"`
	Version int    `json:"version"`
}

type persistedState struct {
	Version    int            `json:"version"`
	Persona    personaSection `json:"persona"`
	TotalEdits int            `json:"totalEdits,omitempty"`
	Recent     []EditRecord   `json:"recent,omitempty"`
}

func nowUTC() string { return time.Now().UTC().Format(timestampLayout) }

func newState() persistedState {
	return persistedState{Version: stateVersion, Recent: []EditRecord{}}
}

func statePath(characterDir string) string {
	return filepath.Join(characterDir, "plugins", ID, "state.json")
}

func loadState(path string) (persistedState, error) {
	raw, err := os.ReadFile(path)
	if errors.Is(err, fs.ErrNotExist) {
		return newState(), nil
	}
	if err != nil {
		return newState(), err
	}
	state := persistedState{}
	if err := json.Unmarshal(raw, &state); err != nil {
		return newState(), fmt.Errorf("parse state: %w", err)
	}
	if state.Version != stateVersion {
		return newState(), fmt.Errorf("unsupported state version %d", state.Version)
	}
	if utf8.RuneCountInString(state.Persona.Content) > maxPersonaRunes {
		return newState(), fmt.Errorf("stored persona exceeds %d characters", maxPersonaRunes)
	}
	if state.Persona.Version < 0 || state.TotalEdits < 0 {
		return newState(), errors.New("negative state counter")
	}
	if state.Recent == nil {
		state.Recent = []EditRecord{}
	}
	return state, nil
}

func writeAtomic(path string, data []byte) error {
	temp := path + ".tmp"
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return err
	}
	_ = os.Remove(temp)
	file, err := os.OpenFile(temp, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600)
	if err != nil {
		return err
	}
	closed := false
	cleanup := func() {
		if !closed {
			_ = file.Close()
			closed = true
		}
		_ = os.Remove(temp)
	}
	if _, err := file.Write(data); err != nil {
		cleanup()
		return err
	}
	if err := file.Sync(); err != nil {
		cleanup()
		return err
	}
	if err := file.Close(); err != nil {
		closed = true
		_ = os.Remove(temp)
		return err
	}
	closed = true
	if err := os.Rename(temp, path); err != nil {
		_ = os.Remove(temp)
		return err
	}
	return nil
}

func saveState(path string, state persistedState) error {
	state.Version = stateVersion
	encoded, err := json.MarshalIndent(state, "", "  ")
	if err != nil {
		return err
	}
	return writeAtomic(path, append(encoded, '\n'))
}

func normalizePersonaText(raw string) (string, error) {
	raw = strings.ReplaceAll(raw, "\r\n", "\n")
	raw = strings.ReplaceAll(raw, "\r", "\n")
	text := strings.TrimSpace(raw)
	if text == "" {
		return "", errors.New("迭代人格内容不能为空；如确实想清空，请使用 clear")
	}
	for _, r := range text {
		if r != '\n' && r != '\t' && unicode.IsControl(r) {
			return "", errors.New("迭代人格不能包含控制字符")
		}
	}
	if utf8.RuneCountInString(text) > maxPersonaRunes {
		return "", fmt.Errorf("迭代人格最多 %d 个字符，当前 %d；请自己压缩或分段重写，内容未被截断", maxPersonaRunes, utf8.RuneCountInString(text))
	}
	return text, nil
}

func applyPersonaEdit(current, action, raw string) (string, error) {
	switch strings.ToLower(strings.TrimSpace(action)) {
	case actionClear:
		if strings.TrimSpace(raw) != "" {
			return "", errors.New("clear 不需要 content；若要写入新内容请使用 replace 或 append")
		}
		return "", nil
	case actionReplace:
		return normalizePersonaText(raw)
	case actionAppend:
		addition, err := normalizePersonaText(raw)
		if err != nil {
			return "", err
		}
		candidate := addition
		if strings.TrimSpace(current) != "" {
			candidate = current + "\n\n" + addition
		}
		if utf8.RuneCountInString(candidate) > maxPersonaRunes {
			return "", fmt.Errorf("追加后迭代人格将有 %d 个字符，超过上限 %d；请改用 replace 合并或精简，内容未被截断", utf8.RuneCountInString(candidate), maxPersonaRunes)
		}
		return candidate, nil
	default:
		return "", errors.New("action 只能是 replace、append 或 clear")
	}
}
