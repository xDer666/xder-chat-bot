package api

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"sync"
	"time"

	"xder-chat-bot/server/internal/chat"
	"xder-chat-bot/server/internal/diagnostics"
	"xder-chat-bot/server/internal/domain"
)

const terminalWriteTimeout = time.Second

var (
	errEventStreamClosed     = errors.New("chat: event stream closed")
	errEventStreamNotStarted = errors.New("chat: event stream not started")
)

// eventSink serializes writes from the generation goroutine and the request
// handler. Writes run under a short-lived watchdog that uses the HTTP write
// deadline to break a blocked Write/Flush when the generation interruption
// context or handler request context is canceled.
type eventSink struct {
	mu            sync.Mutex
	writer        http.ResponseWriter
	controller    *http.ResponseController
	interruptCtx  context.Context
	onWriteFailed func()
	closed        bool
	started       bool
}

func newEventSink(writer http.ResponseWriter, interruptCtx context.Context, onWriteFailed func()) *eventSink {
	return &eventSink{
		writer:        writer,
		controller:    http.NewResponseController(writer),
		interruptCtx:  interruptCtx,
		onWriteFailed: onWriteFailed,
	}
}

func (s *eventSink) close() {
	s.mu.Lock()
	s.closed = true
	s.mu.Unlock()
}

// writeFrame writes and flushes one complete frame. A watchdog sets the HTTP
// write deadline from ctx cancellation so a slow reader cannot hold the sink
// mutex indefinitely. The deadline is cleared before returning so a later
// terminal event can still be attempted on a healthy connection.
func (s *eventSink) writeFrame(ctx context.Context, frame []byte) (bool, error) {
	writeDone := make(chan struct{})
	watchDone := make(chan struct{})
	deadlineHit := make(chan bool, 1)
	go func() {
		defer close(watchDone)
		select {
		case <-ctx.Done():
			_ = s.controller.SetWriteDeadline(time.Now())
			deadlineHit <- true
		case <-writeDone:
			deadlineHit <- false
		}
	}()

	var written int
	var writeErr error
	func() {
		defer close(writeDone)
		written, writeErr = s.writer.Write(frame)
		if writeErr == nil && written != len(frame) {
			writeErr = io.ErrShortWrite
		}
		if writeErr == nil {
			if flushErr := s.controller.Flush(); flushErr != nil && !errors.Is(flushErr, http.ErrNotSupported) {
				writeErr = flushErr
			}
		}
	}()
	<-watchDone
	if <-deadlineHit {
		_ = s.controller.SetWriteDeadline(time.Time{})
	}
	if writeErr != nil {
		return false, writeErr
	}
	if ctxErr := ctx.Err(); ctxErr != nil {
		return true, ctxErr
	}
	return true, nil
}

func encodeChatEvent(event domain.ChatEvent) ([]byte, error) {
	payload, err := json.Marshal(event)
	if err != nil {
		return nil, err
	}
	frame := make([]byte, 0, len(payload)+24)
	frame = append(frame, "event: chat\ndata: "...)
	frame = append(frame, payload...)
	frame = append(frame, "\n\n"...)
	return frame, nil
}

func (s *eventSink) emit(event domain.ChatEvent) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.closed {
		return errEventStreamClosed
	}
	if err := s.interruptCtx.Err(); err != nil {
		return err
	}
	if event.Type == "start" {
		header := s.writer.Header()
		header.Set("Content-Type", "text/event-stream; charset=utf-8")
		header.Set("Cache-Control", "no-store, no-transform")
		s.writer.WriteHeader(http.StatusOK)
		s.started = true
	}
	frame, err := encodeChatEvent(event)
	if err != nil {
		s.closed = true
		return fmt.Errorf("encode chat event: %w", err)
	}
	written, err := s.writeFrame(s.interruptCtx, frame)
	if err != nil {
		// A failed write can wake Run at the same time as the handler observes
		// client disconnect. Record the disconnected generation cause before
		// returning the write error so the terminal check cannot see null.
		if s.onWriteFailed != nil {
			s.onWriteFailed()
		}
		if !written {
			s.closed = true
			return fmt.Errorf("write chat event: %w", err)
		}
		return err
	}
	return nil
}

// emitTerminal sends the final end event after Run completes. Stop and
// shutdown cancel the regular-event interrupt context, so terminal writes use
// their own one-second deadline instead: a normal client still receives end
// after Stop/Close, while a slow reader cannot hold the handler forever.
func (s *eventSink) emitTerminal(event domain.ChatEvent) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.closed {
		return errEventStreamClosed
	}
	if !s.started {
		return errEventStreamNotStarted
	}
	frame, err := encodeChatEvent(event)
	if err != nil {
		s.closed = true
		return fmt.Errorf("encode chat event: %w", err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), terminalWriteTimeout)
	defer cancel()
	written, err := s.writeFrame(ctx, frame)
	if err != nil {
		if written {
			return nil
		}
		s.closed = true
		return fmt.Errorf("write chat event: %w", err)
	}
	return nil
}

func streamKey(sessionID, generationID string) string {
	return sessionID + "\x00" + generationID
}

func (s *Server) registerStream(sessionID, generationID string, cancel context.CancelFunc) {
	s.streamsMu.Lock()
	s.streams[streamKey(sessionID, generationID)] = cancel
	s.streamsMu.Unlock()
}

func (s *Server) unregisterStream(sessionID, generationID string) {
	s.streamsMu.Lock()
	delete(s.streams, streamKey(sessionID, generationID))
	s.streamsMu.Unlock()
}

func (s *Server) cancelStream(sessionID, generationID string) {
	s.streamsMu.Lock()
	cancel := s.streams[streamKey(sessionID, generationID)]
	s.streamsMu.Unlock()
	if cancel != nil {
		cancel()
	}
}

type generationRunResult struct {
	messages []domain.Message
	err      error
}

// streamGeneration starts Run exactly once after a successful Prepare. The
// handler waits for the terminal event path, while a client disconnect cancels
// the sink (breaking any blocked write), calls Disconnect, and stops waiting.
// Run finishes persistence in its own goroutine and Close waits for it.
func (s *Server) streamGeneration(
	writer http.ResponseWriter,
	request *http.Request,
	prepared *chat.PreparedGeneration,
	requestID, sessionID, generationID string,
) {
	interruptCtx, cancelInterrupt := context.WithCancel(s.shutdownCtx)
	defer cancelInterrupt()
	s.registerStream(sessionID, generationID, cancelInterrupt)
	defer s.unregisterStream(sessionID, generationID)

	sink := newEventSink(writer, interruptCtx, prepared.Disconnect)
	results := make(chan generationRunResult, 1)
	go func() {
		messages, err := prepared.Run(sink.emit)
		results <- generationRunResult{messages: messages, err: err}
	}()

	routeFields := diagnostics.Fields{
		"requestId":    requestID,
		"sessionId":    sessionID,
		"generationId": generationID,
	}
	for {
		select {
		case <-request.Context().Done():
			// Set the generation cause first; otherwise interrupting a blocked
			// write can let Run observe context.Canceled without the
			// disconnected cause and record failed/null instead.
			prepared.Disconnect()
			cancelInterrupt()
			sink.close()
			return
		case result := <-results:
			if result.err != nil {
				routeFields["error"] = result.err
				s.logError("generation.route_failed", routeFields)
				return
			}
			if len(result.messages) == 0 {
				routeFields["error"] = errors.New("Generation returned no messages")
				s.logError("generation.route_failed", routeFields)
				return
			}
			primary := result.messages[0]
			endEvent := domain.ChatEvent{Type: "end", Message: &primary}
			if len(result.messages) > 1 {
				endEvent.Messages = result.messages
			}
			if err := sink.emitTerminal(endEvent); err != nil {
				routeFields["error"] = err
				s.logError("generation.route_failed", routeFields)
			}
			return
		}
	}
}
