package pluginhost

import (
	"bufio"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"sync"

	"xder-chat-bot/server/internal/plugin"
)

const (
	maxPluginLogMemory    = 300
	maxPluginLogFileBytes = 512 * 1024
)

// LogStore keeps a bounded in-memory tail and a size-rotated JSONL file per
// character/plugin. It never stores audio, transcript bodies or secrets.
type LogStore struct {
	mu      sync.Mutex
	dataDir string
	entries map[string][]plugin.LogEntry
}

func NewLogStore(dataDir string) *LogStore {
	return &LogStore{dataDir: dataDir, entries: make(map[string][]plugin.LogEntry)}
}

func logKey(characterID, pluginID string) string { return characterID + "/" + pluginID }

func sanitizeLogFields(fields map[string]any) map[string]any {
	if len(fields) == 0 {
		return nil
	}
	out := make(map[string]any, len(fields))
	for key, value := range fields {
		lower := strings.ToLower(key)
		if lower == "token" || lower == "secret" || lower == "password" || lower == "authorization" || lower == "api_key" || lower == "apikey" || lower == "audio" || lower == "pcm" || lower == "transcript" || lower == "embedding" || lower == "vector" {
			continue
		}
		switch v := value.(type) {
		case error:
			s := v.Error()
			if len(s) > 500 {
				s = s[:500]
			}
			out[key] = s
		case string:
			if len(v) > 1000 {
				v = v[:1000]
			}
			out[key] = v
		default:
			out[key] = value
		}
	}
	return out
}

func (s *LogStore) WritePluginLog(entry plugin.LogEntry) {
	if s == nil {
		return
	}
	entry.Fields = sanitizeLogFields(entry.Fields)
	key := logKey(entry.CharacterID, entry.PluginID)
	s.mu.Lock()
	ring := append(s.entries[key], entry)
	if len(ring) > maxPluginLogMemory {
		ring = ring[len(ring)-maxPluginLogMemory:]
	}
	s.entries[key] = ring
	path := s.logPath(entry.CharacterID, entry.PluginID)
	_ = os.MkdirAll(filepath.Dir(path), 0o700)
	if info, err := os.Stat(path); err == nil && info.Size() >= maxPluginLogFileBytes {
		_ = os.Rename(path, path+".1")
	}
	line, err := json.Marshal(entry)
	if err == nil {
		if f, openErr := os.OpenFile(path, os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0o600); openErr == nil {
			_, _ = f.Write(append(line, '\n'))
			_ = f.Close()
		}
	}
	s.mu.Unlock()
}

func (s *LogStore) logPath(characterID, pluginID string) string {
	return filepath.Join(s.dataDir, "characters", characterID, "plugins", pluginID, "logs", "plugin.jsonl")
}

// Logs returns newest-first records, bounded to limit.
func (s *LogStore) Logs(characterID, pluginID string, limit int) []plugin.LogEntry {
	if s == nil {
		return []plugin.LogEntry{}
	}
	if limit <= 0 || limit > maxPluginLogMemory {
		limit = maxPluginLogMemory
	}
	s.mu.Lock()
	ring := append([]plugin.LogEntry(nil), s.entries[logKey(characterID, pluginID)]...)
	s.mu.Unlock()
	if len(ring) == 0 {
		ring = readLogTail(s.logPath(characterID, pluginID), limit)
	}
	out := make([]plugin.LogEntry, 0, limit)
	for i := len(ring) - 1; i >= 0 && len(out) < limit; i-- {
		out = append(out, ring[i])
	}
	return out
}

func readLogTail(path string, limit int) []plugin.LogEntry {
	f, err := os.Open(path)
	if err != nil {
		return nil
	}
	defer f.Close()
	scanner := bufio.NewScanner(f)
	scanner.Buffer(make([]byte, 64*1024), 1024*1024)
	var all []plugin.LogEntry
	for scanner.Scan() {
		var e plugin.LogEntry
		if json.Unmarshal(scanner.Bytes(), &e) == nil {
			all = append(all, e)
		}
	}
	if len(all) > limit {
		all = all[len(all)-limit:]
	}
	return all
}

// PluginLogDir exposes the per-instance log directory for diagnostics only.
func (s *LogStore) PluginLogDir(characterID, pluginID string) string {
	return filepath.Dir(s.logPath(characterID, pluginID))
}

var _ plugin.LogSink = (*LogStore)(nil)
