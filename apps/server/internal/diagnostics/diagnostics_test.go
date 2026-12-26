package diagnostics

import (
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"math/big"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"
)

type panicMarshaler struct {
	Value string
}

func (panicMarshaler) MarshalJSON() ([]byte, error) { panic("boom") }

func readJSONLines(t *testing.T, filename string) []map[string]any {
	t.Helper()
	data, err := os.ReadFile(filename)
	if err != nil {
		t.Fatalf("read %s: %v", filename, err)
	}
	records := make([]map[string]any, 0)
	for _, line := range strings.Split(string(data), "\n") {
		if strings.TrimSpace(line) == "" {
			continue
		}
		var record map[string]any
		if err := json.Unmarshal([]byte(line), &record); err != nil {
			t.Fatalf("invalid JSON line %q: %v", line, err)
		}
		records = append(records, record)
	}
	return records
}

func TestDiagnosticsRedactsRotatesAndPrunes(t *testing.T) {
	dir := t.TempDir()
	now := time.Date(2026, 12, 24, 12, 0, 0, 0, time.Local)
	diagnostics := NewWithOptions(dir, Options{
		RetentionDays: 7,
		Now:           func() time.Time { return now },
	})
	secret := fmt.Sprintf("registered-%d", len(t.Name()))
	fieldValue := fmt.Sprintf("field-%d", len(t.Name()))
	diagnostics.RegisterSecret(secret)
	diagnostics.Info("probe", Fields{
		"apiKey": fieldValue,
		"text":   "provider echoed " + secret,
		"nested": map[string]any{
			"authorization": "Bearer " + fieldValue,
			"normal":        "kept",
		},
	})
	first := filepath.Join(diagnostics.RuntimeDir, localDayKey(now)+".jsonl")
	raw, err := os.ReadFile(first)
	if err != nil {
		t.Fatalf("read first runtime log: %v", err)
	}
	text := string(raw)
	if strings.Contains(text, secret) {
		t.Fatal("registered value leaked into runtime log")
	}
	if strings.Contains(text, fieldValue) {
		t.Fatal("sensitive field value leaked into runtime log")
	}
	records := readJSONLines(t, first)
	if len(records) != 1 {
		t.Fatalf("records = %d, want 1", len(records))
	}
	record := records[0]
	if record["v"] != float64(1) || record["level"] != "info" || record["event"] != "probe" {
		t.Fatalf("reserved fields mismatch: %#v", record)
	}
	if record["apiKey"] != "[REDACTED]" {
		t.Fatal("API key was not redacted")
	}
	if record["text"] != "provider echoed [REDACTED]" {
		t.Fatalf("text = %v", record["text"])
	}
	nested, ok := record["nested"].(map[string]any)
	if !ok {
		t.Fatalf("nested = %#v", record["nested"])
	}
	if nested["authorization"] != "[REDACTED]" || nested["normal"] != "kept" {
		t.Fatal("nested authorization was not redacted or unrelated field changed")
	}
	if _, err := time.Parse(time.RFC3339Nano, record["ts"].(string)); err != nil {
		t.Fatalf("ts is not RFC3339: %v", record["ts"])
	}
	diagnostics.BeginTurn("gen-prune", "session-1").Append("turn_started", Fields{})
	oldTurnDir := filepath.Join(diagnostics.TurnsDir, localDayKey(now))
	if _, err := os.Stat(filepath.Join(oldTurnDir, "gen-prune.jsonl")); err != nil {
		t.Fatalf("turn journal was not written: %v", err)
	}
	if runtime.GOOS != "windows" {
		dirInfo, err := os.Stat(diagnostics.RuntimeDir)
		if err != nil {
			t.Fatalf("stat runtime dir: %v", err)
		}
		if dirInfo.Mode().Perm() != 0o700 {
			t.Fatalf("runtime dir mode = %o, want 700", dirInfo.Mode().Perm())
		}
		fileInfo, err := os.Stat(first)
		if err != nil {
			t.Fatalf("stat runtime file: %v", err)
		}
		if fileInfo.Mode().Perm() != 0o600 {
			t.Fatalf("runtime file mode = %o, want 600", fileInfo.Mode().Perm())
		}
	}

	now = now.Add(8 * 24 * time.Hour)
	diagnostics.Info("rotated", Fields{})
	second := filepath.Join(diagnostics.RuntimeDir, localDayKey(now)+".jsonl")
	if _, err := os.Stat(first); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("expired runtime log still exists: %v", err)
	}
	rotated := readJSONLines(t, second)
	if len(rotated) != 1 || rotated[0]["event"] != "rotated" {
		t.Fatalf("rotated records = %#v", rotated)
	}
	if _, err := os.Stat(oldTurnDir); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("expired turn directory still exists: %v", err)
	}
}

func TestDiagnosticsNeverPanicsWhenDestinationCannotBeCreated(t *testing.T) {
	dir := t.TempDir()
	blocker := filepath.Join(dir, "not-a-directory")
	if err := os.WriteFile(blocker, []byte("blocker"), 0o600); err != nil {
		t.Fatalf("write blocker: %v", err)
	}
	diagnostics := NewWithOptions(blocker, Options{RetentionDays: 1})
	diagnostics.Info("probe", Fields{})
	diagnostics.BeginTurn("gen-1", "session-1").Append("turn_started", Fields{})
	diagnostics.Warn("still-alive", Fields{"ok": true})
}

func TestTurnJournalRedactsStructuredErrorsAndUnsafeValues(t *testing.T) {
	dir := t.TempDir()
	now := time.Date(2026, 12, 24, 23, 59, 59, 0, time.Local)
	diagnostics := NewWithOptions(dir, Options{
		RetentionDays: 30,
		Now:           func() time.Time { return now },
	})
	shortSecret := fmt.Sprintf("stub-%d", len(t.Name()))
	longSecret := shortSecret + "-extended"
	diagnostics.RegisterSecret(shortSecret)
	diagnostics.RegisterSecret("  " + longSecret + "  ")
	diagnostics.RegisterSecret(longSecret)
	diagnostics.RegisterSecret("abc")

	cycle := map[string]any{}
	cycle["self"] = cycle
	rootError := &testDiagnosticError{
		msg:    "provider echoed " + longSecret,
		code:   503,
		apiKey: longSecret,
		stack:  "saved-stack",
	}
	fields := Fields{
		"v":            99,
		"type":         "spoofed",
		"ts":           "spoofed",
		"generationId": "spoofed",
		"sessionId":    "spoofed",
		"error":        rootError,
		"cycle":        cycle,
		"nan":          math.NaN(),
		"inf":          math.Inf(1),
		"big":          big.NewInt(1234567890123456789),
		"channel":      make(chan int),
		"function":     func() {},
		"badNumber":    json.Number("01"),
		"panicValue":   panicMarshaler{Value: longSecret},
		"nested": map[string]any{
			"Set-Cookie": fmt.Sprintf("field-%d", len(t.Name())),
			"normal":     longSecret,
		},
		"count": 2,
	}
	generationID := "bad/id 空格"
	diagnostics.BeginTurn(generationID, "session-1").Append("turn_started", fields)

	filename := filepath.Join(
		diagnostics.TurnsDir,
		localDayKey(now),
		"invalid-"+hex.EncodeToString([]byte(generationID))+".jsonl",
	)
	raw, err := os.ReadFile(filename)
	if err != nil {
		t.Fatalf("read turn log %s: %v", filename, err)
	}
	text := string(raw)
	if strings.Contains(text, longSecret) || strings.Contains(text, shortSecret) {
		t.Fatal("registered value leaked into turn journal")
	}
	records := readJSONLines(t, filename)
	if len(records) != 1 {
		t.Fatalf("turn records = %d, want 1", len(records))
	}
	record := records[0]
	if record["v"] != float64(1) || record["type"] != "turn_started" {
		t.Fatalf("reserved fields mismatch: %#v", record)
	}
	if record["generationId"] != generationID || record["sessionId"] != "session-1" {
		t.Fatalf("journal identity mismatch: %#v", record)
	}
	if record["ts"] != formatTimestamp(now) {
		t.Fatalf("ts = %v, want %s", record["ts"], formatTimestamp(now))
	}
	if record["count"] != float64(2) {
		t.Fatalf("count = %v", record["count"])
	}

	errorObject, ok := record["error"].(map[string]any)
	if !ok {
		t.Fatalf("error = %#v", record["error"])
	}
	if errorObject["name"] != "TestDiagnosticError" || errorObject["message"] != "provider echoed [REDACTED]" {
		t.Fatalf("error identity mismatch: %#v", errorObject)
	}
	if errorObject["code"] != float64(503) || errorObject["apiKey"] != "[REDACTED]" || errorObject["stack"] != "saved-stack" {
		t.Fatalf("error fields mismatch: %#v", errorObject)
	}
	cycleObject, ok := record["cycle"].(map[string]any)
	if !ok || cycleObject["self"] != "[Circular]" {
		t.Fatalf("cycle = %#v", record["cycle"])
	}
	for _, key := range []string{"nan", "inf", "channel", "function"} {
		value, exists := record[key]
		if !exists || value != nil {
			t.Fatalf("%s = %#v (exists=%v), want null", key, value, exists)
		}
	}
	if record["badNumber"] != "01" {
		t.Fatalf("badNumber = %#v", record["badNumber"])
	}
	panicObject, ok := record["panicValue"].(map[string]any)
	if !ok || panicObject["Value"] != "[REDACTED]" {
		t.Fatalf("panicValue = %#v", record["panicValue"])
	}
	nested, ok := record["nested"].(map[string]any)
	if !ok || nested["Set-Cookie"] != "[REDACTED]" || nested["normal"] != "[REDACTED]" {
		t.Fatal("unexpected nested field redaction")
	}
}

func TestRetentionDaysEnvironment(t *testing.T) {
	dir := t.TempDir()
	cases := []struct {
		raw  string
		want int
	}{
		{"1", 1},
		{"3650", 3650},
		{" 7 ", 7},
		{"0", 30},
		{"3651", 30},
		{"not-a-number", 30},
	}
	for _, tc := range cases {
		t.Setenv(retentionDaysEnv, tc.raw)
		diagnostics := NewWithOptions(dir, Options{})
		if diagnostics.retentionDays != tc.want {
			t.Fatalf("env %q: retentionDays = %d, want %d", tc.raw, diagnostics.retentionDays, tc.want)
		}
	}
	t.Setenv(retentionDaysEnv, "12")
	if got := NewWithOptions(dir, Options{RetentionDays: 4000}).retentionDays; got != 30 {
		t.Fatalf("explicit invalid retentionDays = %d, want 30", got)
	}
	if got := NewWithOptions(dir, Options{RetentionDays: 5}).retentionDays; got != 5 {
		t.Fatalf("explicit retentionDays = %d, want 5", got)
	}
}

func TestRegisterSecretUsesUTF16LengthAndECMAScriptTrim(t *testing.T) {
	dir := t.TempDir()
	now := time.Date(2026, 12, 24, 12, 0, 0, 0, time.Local)
	diagnostics := NewWithOptions(dir, Options{RetentionDays: 30, Now: func() time.Time { return now }})
	diagnostics.RegisterSecret("🔑🔑")
	diagnostics.RegisterSecret("\u0085abcd\u0085")
	diagnostics.RegisterSecret("\ufeffsk-trim\u00a0")
	diagnostics.RegisterSecret("abc")
	diagnostics.Info("probe", Fields{
		"emoji":   "keys: 🔑🔑!",
		"nel":     "\u0085abcd\u0085 and abcd",
		"trimmed": "value sk-trim end \ufeff",
		"short":   "abc",
	})
	records := readJSONLines(t, filepath.Join(diagnostics.RuntimeDir, localDayKey(now)+".jsonl"))
	if len(records) != 1 {
		t.Fatalf("records = %d, want 1", len(records))
	}
	record := records[0]
	if record["emoji"] != "keys: [REDACTED]!" {
		t.Fatalf("UTF-16 surrogate-pair secret was not registered: %#v", record["emoji"])
	}
	if record["nel"] != "[REDACTED] and abcd" {
		t.Fatalf("U+0085 must not be trimmed like JS whitespace: %#v", record["nel"])
	}
	if record["trimmed"] != "value [REDACTED] end \ufeff" {
		t.Fatalf("U+FEFF/NBSP were not trimmed like JS whitespace: %#v", record["trimmed"])
	}
	if record["short"] != "abc" {
		t.Fatalf("short secret must stay ignored: %#v", record["short"])
	}
}

func TestDiagnosticsTightensExistingWidePermissions(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("POSIX permission bits are not available on Windows")
	}
	dir := t.TempDir()
	now := time.Date(2026, 12, 24, 12, 0, 0, 0, time.Local)
	diagnostics := NewWithOptions(dir, Options{RetentionDays: 30, Now: func() time.Time { return now }})
	for _, directory := range []string{diagnostics.RootDir, diagnostics.RuntimeDir, diagnostics.TurnsDir} {
		if err := os.MkdirAll(directory, 0o755); err != nil {
			t.Fatalf("mkdir %s: %v", directory, err)
		}
		if err := os.Chmod(directory, 0o755); err != nil {
			t.Fatalf("chmod %s: %v", directory, err)
		}
	}
	current := filepath.Join(diagnostics.RuntimeDir, localDayKey(now)+".jsonl")
	if err := os.WriteFile(current, []byte(""), 0o644); err != nil {
		t.Fatalf("write existing log: %v", err)
	}
	if err := os.Chmod(current, 0o644); err != nil {
		t.Fatalf("chmod existing log: %v", err)
	}
	diagnostics.Info("probe", Fields{})
	for _, tc := range []struct {
		path string
		want os.FileMode
	}{
		{diagnostics.RootDir, 0o700},
		{diagnostics.RuntimeDir, 0o700},
		{diagnostics.TurnsDir, 0o700},
		{current, 0o600},
	} {
		info, err := os.Stat(tc.path)
		if err != nil {
			t.Fatalf("stat %s: %v", tc.path, err)
		}
		if info.Mode().Perm() != tc.want {
			t.Fatalf("%s mode = %o, want %o", tc.path, info.Mode().Perm(), tc.want)
		}
	}
}

func TestDiagnosticsPermissionTighteningSkipsSymlinks(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("POSIX symlink and permission semantics are not available on Windows")
	}
	dir := t.TempDir()
	now := time.Date(2026, 12, 24, 12, 0, 0, 0, time.Local)
	diagnostics := NewWithOptions(dir, Options{RetentionDays: 30, Now: func() time.Time { return now }})
	if err := os.MkdirAll(diagnostics.RootDir, 0o700); err != nil {
		t.Fatalf("mkdir logs: %v", err)
	}
	targetDir := filepath.Join(t.TempDir(), "linked-runtime")
	if err := os.MkdirAll(targetDir, 0o755); err != nil {
		t.Fatalf("mkdir symlink target: %v", err)
	}
	if err := os.Chmod(targetDir, 0o755); err != nil {
		t.Fatalf("chmod symlink target: %v", err)
	}
	if err := os.Symlink(targetDir, diagnostics.RuntimeDir); err != nil {
		t.Skipf("cannot create symlink on this platform: %v", err)
	}
	diagnostics.Info("probe", Fields{})
	info, err := os.Stat(targetDir)
	if err != nil {
		t.Fatalf("stat symlink target: %v", err)
	}
	if info.Mode().Perm() != 0o755 {
		t.Fatalf("symlink target permissions changed to %o, want 755", info.Mode().Perm())
	}
}
