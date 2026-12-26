package proactiveplugin

import (
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"math"
	"os"
	"path/filepath"
	"strings"
	"time"
)

const (
	stateVersion       = 1
	maxEntries         = 100
	maxRecentRecords   = 80
	maxSentRecords     = 100
	maxSpokenTexts     = 12
	maxProactiveSpeech = 600
	maxDiaryRunes      = 3000
	maxNoteRunes       = 600
	maxReasonRunes     = 180
)

type Entry struct {
	At   string `json:"at"`
	Kind string `json:"kind"`
	Text string `json:"text"`
}

type RunRecord struct {
	At         string `json:"at"`
	Outcome    string `json:"outcome"`
	Reason     string `json:"reason,omitempty"`
	MessageID  string `json:"messageId,omitempty"`
	Chars      int    `json:"chars,omitempty"`
	DurationMs int64  `json:"durationMs,omitempty"`
}

type SentRecord struct {
	At        string `json:"at"`
	MessageID string `json:"messageId"`
	SessionID string `json:"sessionId"`
}

type persistedState struct {
	Version           int          `json:"version"`
	Drive             float64      `json:"drive"`
	LastDriveAt       string       `json:"lastDriveAt,omitempty"`
	LastWakeAt        string       `json:"lastWakeAt,omitempty"`
	LastWakeKind      string       `json:"lastWakeKind,omitempty"`
	LastOutcome       string       `json:"lastOutcome,omitempty"`
	LastSpokeAt       string       `json:"lastSpokeAt,omitempty"`
	ObservedUserAt    string       `json:"observedUserAt,omitempty"`
	ConsecutiveSilent int          `json:"consecutiveSilent"`
	FailureStreak     int          `json:"failureStreak"`
	Day               string       `json:"day,omitempty"`
	SpokenToday       int          `json:"spokenToday"`
	QuietToday        int          `json:"quietToday"`
	TotalSpoken       int          `json:"totalSpoken"`
	TotalSilent       int          `json:"totalSilent"`
	TotalActions      int          `json:"totalActions"`
	TotalFailures     int          `json:"totalFailures"`
	Entries           []Entry      `json:"entries,omitempty"`
	Recent            []RunRecord  `json:"recent,omitempty"`
	Sent              []SentRecord `json:"sent,omitempty"`
	SpokenTexts       []string     `json:"spokenTexts,omitempty"`
	LastGateReason    string       `json:"lastGateReason,omitempty"`
	LastGateAt        string       `json:"lastGateAt,omitempty"`
	Seeded            bool         `json:"seeded,omitempty"`
}

func newState() persistedState {
	return persistedState{Version: stateVersion, Entries: []Entry{}, Recent: []RunRecord{}, Sent: []SentRecord{}, SpokenTexts: []string{}}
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

func parseStoredTime(value string) time.Time {
	if strings.TrimSpace(value) == "" {
		return time.Time{}
	}
	parsed, err := time.Parse(time.RFC3339Nano, value)
	if err != nil {
		return time.Time{}
	}
	return parsed
}

func timeText(t time.Time) string {
	if t.IsZero() {
		return ""
	}
	return t.UTC().Format(time.RFC3339Nano)
}

func ensureDay(state *persistedState, now time.Time) {
	day := now.Format("2006-01-02")
	if state.Day == day {
		return
	}
	state.Day = day
	state.SpokenToday = 0
	state.QuietToday = 0
}

func appendLimited[T any](values []T, item T, limit int) []T {
	values = append(values, item)
	if len(values) > limit {
		values = append([]T(nil), values[len(values)-limit:]...)
	}
	return values
}

func roundDrive(v float64) float64 {
	v = math.Max(0, math.Min(1, v))
	return math.Round(v*1000) / 1000
}

func cleanReason(value string) string {
	value = strings.Join(strings.Fields(value), " ")
	runes := []rune(value)
	if len(runes) > maxReasonRunes {
		value = string(runes[:maxReasonRunes])
	}
	return value
}
