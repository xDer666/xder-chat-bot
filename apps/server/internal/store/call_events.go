package store

import (
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"sync"
)

const callEventsFileName = "voice-call-events.json"
const maxPendingCallEvents = 8

type callEventsFile struct {
	Sessions map[string][]string `json:"sessions"`
}

// callEventStore keeps a tiny pending-event queue per session outside SQLite so
// no schema migration is needed. Events are delivered to the model as hidden
// system context on the next model call and then cleared.
type callEventStore struct {
	mu   sync.Mutex
	path string
}

func newCallEventStore(dataDir string) *callEventStore {
	return &callEventStore{path: filepath.Join(dataDir, callEventsFileName)}
}

func (c *callEventStore) loadLocked() (callEventsFile, error) {
	file := callEventsFile{Sessions: map[string][]string{}}
	if c == nil || c.path == "" {
		return file, nil
	}
	raw, err := os.ReadFile(c.path)
	if errors.Is(err, os.ErrNotExist) {
		return file, nil
	}
	if err != nil {
		return callEventsFile{}, err
	}
	if len(raw) == 0 {
		return file, nil
	}
	if err := json.Unmarshal(raw, &file); err != nil {
		return callEventsFile{}, err
	}
	if file.Sessions == nil {
		file.Sessions = map[string][]string{}
	}
	return file, nil
}

func (c *callEventStore) saveLocked(file callEventsFile) error {
	if c == nil || c.path == "" {
		return nil
	}
	if len(file.Sessions) == 0 {
		if err := os.Remove(c.path); err != nil && !errors.Is(err, os.ErrNotExist) {
			return err
		}
		return nil
	}
	data, err := json.Marshal(file)
	if err != nil {
		return err
	}
	temp := c.path + ".tmp"
	if err := os.WriteFile(temp, data, 0o600); err != nil {
		return err
	}
	if err := os.Rename(temp, c.path); err != nil {
		_ = os.Remove(temp)
		return err
	}
	return nil
}

// AppendCallEvent queues one hidden system event for a session. Older events
// beyond the small cap are dropped first; callers ignore empty sessions.
func (s *Store) AppendCallEvent(sessionID, content string) error {
	if s == nil || s.callEvents == nil || sessionID == "" || content == "" {
		return nil
	}
	c := s.callEvents
	c.mu.Lock()
	defer c.mu.Unlock()
	file, err := c.loadLocked()
	if err != nil {
		return err
	}
	events := append(file.Sessions[sessionID], content)
	if len(events) > maxPendingCallEvents {
		events = events[len(events)-maxPendingCallEvents:]
	}
	file.Sessions[sessionID] = events
	return c.saveLocked(file)
}

// PeekCallEvents returns the queued hidden events without consuming them.
func (s *Store) PeekCallEvents(sessionID string) ([]string, error) {
	if s == nil || s.callEvents == nil || sessionID == "" {
		return nil, nil
	}
	c := s.callEvents
	c.mu.Lock()
	defer c.mu.Unlock()
	file, err := c.loadLocked()
	if err != nil {
		return nil, err
	}
	events := file.Sessions[sessionID]
	if len(events) == 0 {
		return nil, nil
	}
	return append([]string(nil), events...), nil
}

// ClearCallEvents removes every queued hidden event for a session.
func (s *Store) ClearCallEvents(sessionID string) error {
	if s == nil || s.callEvents == nil || sessionID == "" {
		return nil
	}
	c := s.callEvents
	c.mu.Lock()
	defer c.mu.Unlock()
	file, err := c.loadLocked()
	if err != nil {
		return err
	}
	if _, exists := file.Sessions[sessionID]; !exists {
		return nil
	}
	delete(file.Sessions, sessionID)
	return c.saveLocked(file)
}
