// Package diagnostics provides append-only, local, secret-redacted diagnostics
// for runtime events and per-generation turn journals.
package diagnostics

import (
	"encoding/hex"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"
	"unicode/utf16"
)

const (
	logVersion           = 1
	defaultRetentionDays = 30
	maxRetentionDays     = 3650
	retentionDaysEnv     = "XDER_LOG_RETENTION_DAYS"
	stderrWriteInterval  = 30 * time.Second
)

var (
	dayPattern      = regexp.MustCompile(`^\d{4}-\d{2}-\d{2}$`)
	dayEntryPattern = regexp.MustCompile(`^(\d{4}-\d{2}-\d{2})(?:\.jsonl)?$`)
	safeSegmentRE   = regexp.MustCompile(`^[A-Za-z0-9_-]{1,128}$`)
)

// Fields is one diagnostics record. Reserved record keys are assigned by the
// writer and cannot be overridden by callers.
type Fields map[string]any

// Options configures a Diagnostics writer. Zero values read the retention
// environment variable and use the wall clock.
type Options struct {
	RetentionDays int
	Now           func() time.Time
}

// Diagnostics is a concurrency-safe append-only local log writer. All write,
// serialization, and pruning failures are isolated from the caller.
type Diagnostics struct {
	RootDir    string
	RuntimeDir string
	TurnsDir   string

	retentionDays int
	now           func() time.Time

	mu               sync.Mutex
	secrets          []string
	lastPruneDay     string
	lastWriteErrorAt time.Time
}

// New reads XDER_LOG_RETENTION_DAYS and uses the local wall clock.
func New(dataDir string) *Diagnostics {
	return NewWithOptions(dataDir, Options{})
}

// NewWithOptions creates a diagnostics writer rooted at <dataDir>/logs.
func NewWithOptions(dataDir string, options Options) *Diagnostics {
	now := options.Now
	if now == nil {
		now = time.Now
	}
	root := filepath.Join(dataDir, "logs")
	return &Diagnostics{
		RootDir:       root,
		RuntimeDir:    filepath.Join(root, "runtime"),
		TurnsDir:      filepath.Join(root, "turns"),
		retentionDays: resolveRetentionDays(options.RetentionDays),
		now:           now,
	}
}

func resolveRetentionDays(explicit int) int {
	if explicit != 0 {
		if explicit >= 1 && explicit <= maxRetentionDays {
			return explicit
		}
		return defaultRetentionDays
	}
	raw, ok := os.LookupEnv(retentionDaysEnv)
	if !ok {
		return defaultRetentionDays
	}
	days, err := strconv.Atoi(strings.TrimSpace(raw))
	if err != nil || days < 1 || days > maxRetentionDays {
		return defaultRetentionDays
	}
	return days
}

func (d *Diagnostics) currentTime() time.Time {
	if d == nil || d.now == nil {
		return time.Now()
	}
	return d.now()
}

// RegisterSecret registers a sensitive string for replacement in every
// serialized string value. Values shorter than four UTF-16 code units are
// ignored after ECMAScript-compatible trimming.
func (d *Diagnostics) RegisterSecret(secret string) {
	if d == nil {
		return
	}
	value := trimECMAScriptSpace(secret)
	if utf16Units(value) < 4 {
		return
	}
	d.mu.Lock()
	defer d.mu.Unlock()
	for _, existing := range d.secrets {
		if existing == value {
			return
		}
	}
	d.secrets = append(d.secrets, value)
	sort.SliceStable(d.secrets, func(i, j int) bool {
		return utf16Units(d.secrets[i]) > utf16Units(d.secrets[j])
	})
}

// utf16Units matches JavaScript String.length for secrets, including surrogate
// pairs used by non-BMP runes.
func utf16Units(value string) int {
	return len(utf16.Encode([]rune(value)))
}

// trimECMAScriptSpace trims the ECMAScript WhiteSpace and LineTerminator set.
// Unlike unicode.IsSpace it deliberately keeps U+0085 (NEL) and trims U+FEFF.
func trimECMAScriptSpace(value string) string {
	return strings.TrimFunc(value, isECMAScriptSpace)
}

func isECMAScriptSpace(r rune) bool {
	switch r {
	case '\u0009', '\u000a', '\u000b', '\u000c', '\u000d', '\u0020',
		'\u00a0', '\u1680', '\u2028', '\u2029', '\u202f', '\u205f',
		'\u3000', '\ufeff':
		return true
	default:
		return r >= '\u2000' && r <= '\u200a'
	}
}

func (d *Diagnostics) redactText(text string) string {
	for _, secret := range d.secrets {
		if secret != "" {
			text = strings.ReplaceAll(text, secret, "[REDACTED]")
		}
	}
	return text
}

// Debug appends a debug runtime event.
func (d *Diagnostics) Debug(event string, fields Fields) {
	d.writeRuntime("debug", event, fields)
}

// Info appends an info runtime event.
func (d *Diagnostics) Info(event string, fields Fields) {
	d.writeRuntime("info", event, fields)
}

// Warn appends a warning runtime event.
func (d *Diagnostics) Warn(event string, fields Fields) {
	d.writeRuntime("warn", event, fields)
}

// Error appends an error runtime event.
func (d *Diagnostics) Error(event string, fields Fields) {
	d.writeRuntime("error", event, fields)
}

func (d *Diagnostics) writeRuntime(level, event string, fields Fields) {
	if d == nil {
		return
	}
	d.mu.Lock()
	defer d.mu.Unlock()
	defer d.recoverWriteLocked()

	now := d.currentTime()
	record := cloneFields(fields)
	record["v"] = logVersion
	record["ts"] = formatTimestamp(now)
	record["level"] = level
	record["event"] = event
	d.writeLineLocked(d.RuntimeDir, localDayKey(now)+".jsonl", record, now)
}

// TurnJournal appends events for one generation into its per-day JSONL file.
type TurnJournal struct {
	diagnostics  *Diagnostics
	day          string
	generationID string
	sessionID    string
}

// BeginTurn creates a journal whose day directory is the local day of the
// current write clock. The original generation ID is retained in every record.
func (d *Diagnostics) BeginTurn(generationID, sessionID string) *TurnJournal {
	if d == nil {
		return &TurnJournal{}
	}
	return &TurnJournal{
		diagnostics:  d,
		day:          localDayKey(d.currentTime()),
		generationID: generationID,
		sessionID:    sessionID,
	}
}

// Append expands fields and writes one v=1 turn event. Reserved fields win
// over caller-provided values. It never panics or returns a write error.
func (j *TurnJournal) Append(kind string, fields Fields) {
	if j == nil || j.diagnostics == nil {
		return
	}
	d := j.diagnostics
	d.mu.Lock()
	defer d.mu.Unlock()
	defer d.recoverWriteLocked()

	if !dayPattern.MatchString(j.day) {
		return
	}
	now := d.currentTime()
	record := cloneFields(fields)
	record["v"] = logVersion
	record["ts"] = formatTimestamp(now)
	record["type"] = kind
	record["generationId"] = j.generationID
	record["sessionId"] = j.sessionID
	d.writeLineLocked(filepath.Join(d.TurnsDir, j.day), safeFileSegment(j.generationID)+".jsonl", record, now)
}

func cloneFields(fields Fields) Fields {
	record := make(Fields, len(fields)+4)
	for key, value := range fields {
		record[key] = value
	}
	return record
}

func (d *Diagnostics) recoverWriteLocked() {
	recovered := recover()
	if recovered == nil {
		return
	}
	func() {
		defer func() { _ = recover() }()
		d.noteWriteErrorLocked(fmt.Errorf("diagnostics panic: %s", panicDetail(recovered)))
	}()
}

func (d *Diagnostics) writeLineLocked(directory, filename string, record Fields, now time.Time) {
	record["v"] = logVersion
	if _, ok := record["ts"].(string); !ok {
		record["ts"] = formatTimestamp(now)
	}
	line, err := d.serializeLocked(record)
	if err != nil {
		d.noteWriteErrorLocked(err)
		return
	}
	d.maybePruneLocked(now)
	if err := os.MkdirAll(directory, 0o700); err != nil {
		d.noteWriteErrorLocked(err)
		return
	}
	for _, logDir := range []string{d.RuntimeDir, d.TurnsDir, directory} {
		tightenLogTree(d.RootDir, logDir, true)
	}
	path := filepath.Join(directory, filename)
	tightenLogTree(d.RootDir, path, false)
	if err := appendFileSync(path, []byte(line+"\n")); err != nil {
		d.noteWriteErrorLocked(err)
	}
}

func (d *Diagnostics) maybePruneLocked(now time.Time) {
	today := localDayKey(now)
	if d.lastPruneDay == today {
		return
	}
	d.lastPruneDay = today
	cutoff := localDayKey(now.Add(-time.Duration(d.retentionDays) * 24 * time.Hour))
	for _, directory := range []string{d.RuntimeDir, d.TurnsDir} {
		entries, err := os.ReadDir(directory)
		if err != nil {
			continue
		}
		for _, entry := range entries {
			kind := entry.Type()
			if kind&os.ModeSymlink != 0 {
				continue
			}
			if !kind.IsRegular() && !kind.IsDir() {
				continue
			}
			match := dayEntryPattern.FindStringSubmatch(entry.Name())
			if match == nil || match[1] >= cutoff {
				continue
			}
			target := filepath.Join(directory, entry.Name())
			if err := os.RemoveAll(target); err != nil {
				d.noteWriteErrorLocked(err)
			}
		}
	}
}

func (d *Diagnostics) noteWriteErrorLocked(err error) {
	if d == nil || err == nil {
		return
	}
	defer func() { _ = recover() }()
	now := time.Now()
	if !d.lastWriteErrorAt.IsZero() && now.Sub(d.lastWriteErrorAt) < stderrWriteInterval {
		return
	}
	d.lastWriteErrorAt = now
	detail, ok := safeErrorString(err)
	if !ok {
		detail = "unknown error"
	}
	_, _ = fmt.Fprintf(os.Stderr, "[diagnostics] could not write local log: %s\n", detail)
}

func appendFileSync(filename string, data []byte) error {
	file, err := os.OpenFile(filename, os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0o600)
	if err != nil {
		return err
	}
	if _, err := file.Write(data); err != nil {
		_ = file.Close()
		return err
	}
	return file.Close()
}

func localDayKey(t time.Time) string {
	local := t.In(time.Local)
	year, month, day := local.Date()
	return fmt.Sprintf("%04d-%02d-%02d", year, int(month), int(day))
}

func formatTimestamp(t time.Time) string {
	return t.UTC().Format("2006-01-02T15:04:05.000Z")
}

func safeFileSegment(value string) string {
	if safeSegmentRE.MatchString(value) {
		return value
	}
	encoded := hex.EncodeToString([]byte(value))
	if len(encoded) > 120 {
		encoded = encoded[:120]
	}
	return "invalid-" + encoded
}
