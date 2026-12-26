// Package approval implements per-character, human-in-the-loop tool approvals.
// Only HTTP handlers call Decide; model tools can only wait for or abandon a request.
package approval

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"sort"
	"sync"
	"time"
)

var (
	ErrNotFound = errors.New("approval request not found")
	ErrTimeout  = errors.New("approval request timed out")
	ErrDenied   = errors.New("tool execution denied by user")
)

type Request struct {
	ID               string `json:"id"`
	CharacterID      string `json:"characterId"`
	PluginID         string `json:"pluginId"`
	Tool             string `json:"tool"`
	Command          string `json:"command"`
	Shell            string `json:"shell"`
	WorkingDirectory string `json:"workingDirectory"`
	TimeoutSeconds   int    `json:"timeoutSeconds"`
	CreatedAt        string `json:"createdAt"`
	ExpiresAt        string `json:"expiresAt"`
}

type waiter struct {
	request   Request
	decisions chan bool
}

type Broker struct {
	mu      sync.Mutex
	pending map[string]*waiter
}

func NewBroker() *Broker { return &Broker{pending: make(map[string]*waiter)} }

func newID() string {
	var b [16]byte
	if _, err := rand.Read(b[:]); err != nil {
		return "ap-" + time.Now().UTC().Format("20060102150405.000000000")
	}
	return hex.EncodeToString(b[:])
}

// Request blocks until a human approves/denies, timeout elapses, or ctx cancels.
func (b *Broker) Request(ctx context.Context, request Request) (bool, error) {
	if b == nil {
		return false, errors.New("approval broker unavailable")
	}
	now := time.Now().UTC()
	if request.TimeoutSeconds < 1 {
		request.TimeoutSeconds = 120
	}
	request.ID = newID()
	request.CreatedAt = now.Format("2006-01-02T15:04:05.000Z")
	request.ExpiresAt = now.Add(time.Duration(request.TimeoutSeconds) * time.Second).Format("2006-01-02T15:04:05.000Z")
	w := &waiter{request: request, decisions: make(chan bool, 1)}
	b.mu.Lock()
	b.pending[request.ID] = w
	b.mu.Unlock()
	defer func() { b.mu.Lock(); delete(b.pending, request.ID); b.mu.Unlock() }()
	timer := time.NewTimer(time.Duration(request.TimeoutSeconds) * time.Second)
	defer timer.Stop()
	select {
	case <-ctx.Done():
		return false, ctx.Err()
	case <-timer.C:
		return false, ErrTimeout
	case ok := <-w.decisions:
		if !ok {
			return false, ErrDenied
		}
		return true, nil
	}
}

// Pending lists outstanding requests for one character, oldest first.
func (b *Broker) Pending(characterID string) []Request {
	if b == nil {
		return []Request{}
	}
	b.mu.Lock()
	defer b.mu.Unlock()
	out := make([]Request, 0)
	for _, w := range b.pending {
		if w.request.CharacterID == characterID {
			out = append(out, w.request)
		}
	}
	sort.SliceStable(out, func(i, j int) bool { return out[i].CreatedAt < out[j].CreatedAt })
	return out
}

// Decide resolves a pending request only within its owning character scope.
func (b *Broker) Decide(characterID, id string, approve bool) error {
	if b == nil {
		return ErrNotFound
	}
	b.mu.Lock()
	w := b.pending[id]
	if w == nil || w.request.CharacterID != characterID {
		b.mu.Unlock()
		return ErrNotFound
	}
	delete(b.pending, id)
	b.mu.Unlock()
	if approve {
		w.decisions <- true
	} else {
		close(w.decisions)
	}
	return nil
}
