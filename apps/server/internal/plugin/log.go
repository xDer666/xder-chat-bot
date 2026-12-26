package plugin

import (
	"fmt"
	"sync"
	"time"
)

// LogEntry is one structured plugin log record. Raw audio, transcripts,
// vectors and secrets must never be placed in Fields by callers.
type LogEntry struct {
	Timestamp   string         `json:"timestamp"`
	Level       string         `json:"level"`
	CharacterID string         `json:"characterId"`
	PluginID    string         `json:"pluginId"`
	Event       string         `json:"event"`
	Message     string         `json:"message,omitempty"`
	Fields      map[string]any `json:"fields,omitempty"`
}

// LogSink receives structured logs from active instances. Implementations
// must be non-blocking and must never panic into chat.
type LogSink interface{ WritePluginLog(LogEntry) }

// Logger is the scoped logger handed to a native plugin activation.
type Logger struct {
	sink        LogSink
	characterID string
	pluginID    string
	min         int
	mu          sync.Mutex
}

const (
	LogDebug = 10
	LogInfo  = 20
	LogWarn  = 30
	LogError = 40
)

// NewScopedLogger creates a logger bound to one character/plugin activation.
func NewScopedLogger(sink LogSink, characterID, pluginID, level string) *Logger {
	min := LogInfo
	switch level {
	case "debug":
		min = LogDebug
	case "warn":
		min = LogWarn
	case "error":
		min = LogError
	}
	return &Logger{sink: sink, characterID: characterID, pluginID: pluginID, min: min}
}

func (l *Logger) log(level int, levelName, event string, fields map[string]any, message string) {
	if l == nil || l.sink == nil || level < l.min {
		return
	}
	defer func() { _ = recover() }()
	copyFields := make(map[string]any, len(fields))
	for k, v := range fields {
		copyFields[k] = v
	}
	l.sink.WritePluginLog(LogEntry{Timestamp: time.Now().UTC().Format(timestampLayout), Level: levelName, CharacterID: l.characterID, PluginID: l.pluginID, Event: event, Message: message, Fields: copyFields})
}
func (l *Logger) Debug(event string, fields map[string]any) {
	l.log(LogDebug, "debug", event, fields, "")
}
func (l *Logger) Info(event string, fields map[string]any) { l.log(LogInfo, "info", event, fields, "") }
func (l *Logger) Warn(event string, fields map[string]any) { l.log(LogWarn, "warn", event, fields, "") }
func (l *Logger) Error(event string, fields map[string]any) {
	l.log(LogError, "error", event, fields, "")
}
func (l *Logger) Event(level, event string, fields map[string]any) {
	switch level {
	case "debug":
		l.Debug(event, fields)
	case "warn":
		l.Warn(event, fields)
	case "error":
		l.Error(event, fields)
	default:
		l.Info(event, fields)
	}
}

const timestampLayout = "2006-01-02T15:04:05.000Z"

// LogLevelName validates a logger level string.
func LogLevelName(level string) (string, error) {
	switch level {
	case "debug", "info", "warn", "error":
		return level, nil
	default:
		return "", fmt.Errorf("invalid log level %q", level)
	}
}
