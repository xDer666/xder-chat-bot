package chat

import (
	"xder-chat-bot/server/internal/diagnostics"
	"xder-chat-bot/server/internal/domain"
)

// callEventStore is implemented by the SQLite store through a small JSON file;
// test fakes can omit it.
type callEventStore interface {
	PeekCallEvents(sessionID string) ([]string, error)
	ClearCallEvents(sessionID string) error
}

func (g *Generations) pendingCallEvents(sessionID string) []string {
	if sessionID == "" {
		return nil
	}
	store, ok := g.store.(callEventStore)
	if !ok {
		return nil
	}
	events, err := store.PeekCallEvents(sessionID)
	if err != nil {
		g.logWarn("voice.call_events_unreadable", diagnostics.Fields{"sessionId": sessionID, "error": err})
		return nil
	}
	return events
}

func (g *Generations) clearCallEvents(sessionID string) {
	if sessionID == "" {
		return
	}
	store, ok := g.store.(callEventStore)
	if !ok {
		return
	}
	if err := store.ClearCallEvents(sessionID); err != nil {
		g.logWarn("voice.call_events_clear_failed", diagnostics.Fields{"sessionId": sessionID, "error": err})
	}
}

func callEventMessages(events []string) []domain.ModelMessage {
	messages := make([]domain.ModelMessage, 0, len(events))
	for _, event := range events {
		if event == "" {
			continue
		}
		messages = append(messages, domain.ModelMessage{Role: "system", Content: event})
	}
	return messages
}
