package chat

import (
	"context"
	"errors"
	"fmt"
	"sync"
	"testing"

	"xder-chat-bot/server/internal/contextwin"
	"xder-chat-bot/server/internal/diagnostics"
	"xder-chat-bot/server/internal/domain"
)

// fakeStore is an in-memory domain.GenerationStore. It mirrors the SQLite
// behavior the chat engine relies on: StartGeneration appends a user message
// and a streaming assistant message, FinishGeneration replaces the first
// assistant row and appends any extra bubbles.
type fakeStore struct {
	mu            sync.Mutex
	sessions      map[string]*domain.SessionWithPositions
	settings      map[string]domain.SessionSettings
	summaries     map[string]*domain.ContextSummary
	messages      map[string]bool
	startCalls    int
	finishCalls   int
	finished      [][]domain.Message
	finishErr     error
	startErr      error
	finishGate    chan struct{}
	finishEntered chan struct{}
	finishOnce    sync.Once
}

func newFakeStore() *fakeStore {
	return &fakeStore{
		sessions:  make(map[string]*domain.SessionWithPositions),
		settings:  make(map[string]domain.SessionSettings),
		summaries: make(map[string]*domain.ContextSummary),
		messages:  make(map[string]bool),
	}
}

func cloneMessage(message domain.Message) domain.Message {
	if message.Images != nil {
		message.Images = append([]string(nil), message.Images...)
	}
	return message
}

func cloneMessages(messages []domain.Message) []domain.Message {
	if messages == nil {
		return nil
	}
	copied := make([]domain.Message, len(messages))
	for index, message := range messages {
		copied[index] = cloneMessage(message)
	}
	return copied
}

func clonePositionedMessages(messages []domain.PositionedMessage) []domain.PositionedMessage {
	if messages == nil {
		return nil
	}
	copied := make([]domain.PositionedMessage, len(messages))
	for index, message := range messages {
		copied[index] = message
		copied[index].Message = cloneMessage(message.Message)
	}
	return copied
}

func (s *fakeStore) addSession(id string) *domain.SessionWithPositions {
	s.mu.Lock()
	defer s.mu.Unlock()
	session := &domain.SessionWithPositions{Session: domain.Session{ID: id, Title: id, UpdatedAt: "2026-12-24T06:18:27.528Z"}}
	s.sessions[id] = session
	s.settings[id] = domain.SessionSettings{ContextWindowTokens: domain.DefaultContextWindow}
	return session
}

func (s *fakeStore) setSettings(sessionID string, settings domain.SessionSettings) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.settings[sessionID] = settings
}

func (s *fakeStore) setSummary(sessionID string, summary domain.ContextSummary) {
	s.mu.Lock()
	defer s.mu.Unlock()
	copied := summary
	s.summaries[sessionID] = &copied
}

func (s *fakeStore) appendMessage(sessionID string, message domain.Message) {
	s.mu.Lock()
	defer s.mu.Unlock()
	session := s.sessions[sessionID]
	position := 0
	if count := len(session.Messages); count > 0 {
		position = session.Messages[count-1].Position + 1
	}
	session.Messages = append(session.Messages, domain.PositionedMessage{Message: cloneMessage(message), Position: position})
	if message.ID != "" {
		s.messages[message.ID] = true
	}
}

func (s *fakeStore) GetSessionWithPositions(id string) (*domain.SessionWithPositions, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	session, ok := s.sessions[id]
	if !ok {
		return nil, nil
	}
	copied := &domain.SessionWithPositions{Session: session.Session}
	copied.Messages = clonePositionedMessages(session.Messages)
	return copied, nil
}

func (s *fakeStore) GetSessionSettings(id string) (domain.SessionSettings, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.settings[id], nil
}

func (s *fakeStore) GetContextSummary(id string) (*domain.ContextSummary, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	summary, ok := s.summaries[id]
	if !ok || summary == nil {
		return nil, nil
	}
	copied := *summary
	return &copied, nil
}

func (s *fakeStore) SaveContextSummary(id string, summary domain.ContextSummaryInput) (bool, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	existing := s.summaries[id]
	if existing != nil && summary.SummarizedThrough <= existing.SummarizedThrough {
		return false, nil
	}
	s.summaries[id] = &domain.ContextSummary{
		SummarizedThrough: summary.SummarizedThrough,
		Summary:           summary.Summary,
		SummaryTokens:     summary.SummaryTokens,
		SourceModel:       summary.SourceModel,
		PromptVersion:     summary.PromptVersion,
		UpdatedAt:         "2026-12-24T06:18:27.528Z",
	}
	return true, nil
}

func (s *fakeStore) HasMessage(id string) (bool, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.messages[id], nil
}

func (s *fakeStore) StartGeneration(sessionID, generationID, content string, audio *domain.MessageAudio, speakerID, speakerName, callID string, images ...string) (domain.Message, domain.Message, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.startErr != nil {
		return domain.Message{}, domain.Message{}, s.startErr
	}
	session, ok := s.sessions[sessionID]
	if !ok {
		return domain.Message{}, domain.Message{}, errors.New("session not found")
	}
	position := 0
	if count := len(session.Messages); count > 0 {
		position = session.Messages[count-1].Position + 1
	}
	now := "2026-12-24T06:18:27.528Z"
	user := domain.Message{ID: "user-" + generationID, Role: "user", Content: content, Images: append([]string(nil), images...), Status: domain.MessageStatusComplete, CreatedAt: now, SpeakerID: speakerID, SpeakerName: speakerName, Audio: audio, CallID: callID}
	assistant := domain.Message{ID: generationID, Role: "assistant", Status: domain.MessageStatusStreaming, CreatedAt: now, CallID: callID}
	session.Messages = append(session.Messages,
		domain.PositionedMessage{Message: cloneMessage(user), Position: position},
		domain.PositionedMessage{Message: cloneMessage(assistant), Position: position + 1},
	)
	s.messages[generationID] = true
	s.messages[user.ID] = true
	s.startCalls++
	return user, assistant, nil
}

func (s *fakeStore) FinishGeneration(sessionID string, messages []domain.Message) error {
	s.mu.Lock()
	s.finishCalls++
	if s.finishErr != nil {
		err := s.finishErr
		s.mu.Unlock()
		return err
	}
	if s.finishEntered != nil {
		s.finishOnce.Do(func() { close(s.finishEntered) })
	}
	gate := s.finishGate
	if gate != nil {
		s.mu.Unlock()
		<-gate
		s.mu.Lock()
	}
	s.finished = append(s.finished, cloneMessages(messages))
	if session := s.sessions[sessionID]; session != nil && len(messages) > 0 {
		for index := range session.Messages {
			if session.Messages[index].ID == messages[0].ID {
				session.Messages[index].Message = cloneMessage(messages[0])
				break
			}
		}
		for _, extra := range messages[1:] {
			position := 0
			if count := len(session.Messages); count > 0 {
				position = session.Messages[count-1].Position + 1
			}
			session.Messages = append(session.Messages, domain.PositionedMessage{Message: cloneMessage(extra), Position: position})
		}
	}
	s.mu.Unlock()
	return nil
}

func (s *fakeStore) lastFinished() []domain.Message {
	s.mu.Lock()
	defer s.mu.Unlock()
	if len(s.finished) == 0 {
		return nil
	}
	return cloneMessages(s.finished[len(s.finished)-1])
}

func (s *fakeStore) sessionMessages(id string) []domain.PositionedMessage {
	s.mu.Lock()
	defer s.mu.Unlock()
	session := s.sessions[id]
	if session == nil {
		return nil
	}
	return clonePositionedMessages(session.Messages)
}

func (s *fakeStore) startCount() int {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.startCalls
}

func (s *fakeStore) finishCount() int {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.finishCalls
}

func (s *fakeStore) setStartErr(err error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.startErr = err
}

func (s *fakeStore) setFinishErr(err error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.finishErr = err
}

// fakeAudio records saved and removed WAV attachments.
type fakeAudio struct {
	mu      sync.Mutex
	saved   [][]byte
	ids     []string
	removed []string
	saveErr error
}

func (f *fakeAudio) SaveWAV(wav []byte) (domain.MessageAudio, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.saveErr != nil {
		return domain.MessageAudio{}, f.saveErr
	}
	// Mirror voice.AudioStore.SaveWAV: empty bytes fail WAV decoding first.
	if len(wav) == 0 {
		return domain.MessageAudio{}, errors.New("不是有效的 WAV 音频")
	}
	id := fmt.Sprintf("audio-%d", len(f.saved)+1)
	f.saved = append(f.saved, append([]byte(nil), wav...))
	f.ids = append(f.ids, id)
	return domain.MessageAudio{ID: id, DurationMs: 1234}, nil
}

func (f *fakeAudio) Remove(id string) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.removed = append(f.removed, id)
}

func (f *fakeAudio) savedList() [][]byte {
	f.mu.Lock()
	defer f.mu.Unlock()
	result := make([][]byte, len(f.saved))
	for index, wav := range f.saved {
		result[index] = append([]byte(nil), wav...)
	}
	return result
}

func (f *fakeAudio) savedIDs() []string {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]string(nil), f.ids...)
}

func (f *fakeAudio) removedList() []string {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]string(nil), f.removed...)
}

func (f *fakeAudio) setSaveErr(err error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.saveErr = err
}

type learnedName struct {
	speakerID string
	text      string
}

// fakeSpeakers records learned names and resolves names from a fixed map.
type fakeSpeakers struct {
	mu      sync.Mutex
	learned []learnedName
	names   map[string]string
}

func (f *fakeSpeakers) LearnName(speakerID, text string) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.learned = append(f.learned, learnedName{speakerID: speakerID, text: text})
}

func (f *fakeSpeakers) DisplayName(speakerID string) string {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.names[speakerID]
}

func (f *fakeSpeakers) ProfileDetails(speakerID string) (domain.SpeakerProfileDetails, bool) {
	return domain.SpeakerProfileDetails{}, false
}

func (f *fakeSpeakers) learnedNames() []learnedName {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]learnedName(nil), f.learned...)
}

type fakeRecallCall struct {
	sessionID string
	query     string
}

// fakeMemory is a controllable domain.MemoryService. RememberDetailed can be
// held on rememberGate to exercise Shutdown waiting for memory write reports.
type fakeMemory struct {
	mu             sync.Mutex
	enabled        bool
	recallResult   domain.MemoryRecallResult
	recallErr      error
	recallCalls    []fakeRecallCall
	rememberResult domain.MemoryWriteResult
	rememberErr    error
	rememberCalls  []domain.RememberedTurn
	rememberGate   chan struct{}
	shutdownCalls  int
}

func (f *fakeMemory) Enabled() bool {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.enabled
}

func (f *fakeMemory) setEnabled(enabled bool) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.enabled = enabled
}

func (f *fakeMemory) Recall(ctx context.Context, sessionID, query string) (string, error) {
	result, err := f.RecallDetailed(ctx, sessionID, query)
	return result.Text, err
}

func (f *fakeMemory) RecallDetailed(ctx context.Context, sessionID, query string) (domain.MemoryRecallResult, error) {
	f.mu.Lock()
	f.recallCalls = append(f.recallCalls, fakeRecallCall{sessionID: sessionID, query: query})
	result, err := f.recallResult, f.recallErr
	f.mu.Unlock()
	return result, err
}

func (f *fakeMemory) Remember(turn domain.RememberedTurn) (bool, error) {
	result, err := f.RememberDetailed(turn)
	return result.OK, err
}

func (f *fakeMemory) RememberDetailed(turn domain.RememberedTurn) (domain.MemoryWriteResult, error) {
	f.mu.Lock()
	f.rememberCalls = append(f.rememberCalls, turn)
	gate := f.rememberGate
	result, err := f.rememberResult, f.rememberErr
	f.mu.Unlock()
	if gate != nil {
		<-gate
	}
	return result, err
}

func (f *fakeMemory) Status(ctx context.Context) domain.MemoryStatus {
	return domain.MemoryStatus{Enabled: f.Enabled()}
}

func (f *fakeMemory) Shutdown() {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.shutdownCalls++
}

func (f *fakeMemory) recallCallList() []fakeRecallCall {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]fakeRecallCall(nil), f.recallCalls...)
}

func (f *fakeMemory) rememberCallList() []domain.RememberedTurn {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]domain.RememberedTurn(nil), f.rememberCalls...)
}

func (f *fakeMemory) shutdownCount() int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.shutdownCalls
}

// fakeStreamFunc is the per-call body of a fake model stream. It receives its
// state so tests can notify the observer recorded by Observe.
type fakeStreamFunc func(state *fakeModelState, ctx context.Context, messages []domain.ModelMessage, emit func(string) error) error

type fakeModelState struct {
	mu          sync.Mutex
	streamFn    fakeStreamFunc
	requests    [][]domain.ModelMessage
	observer    domain.ModelObserver
	observeHits int
}

type fakeModel struct {
	state *fakeModelState
}

type observedFakeModel struct {
	state    *fakeModelState
	observer domain.ModelObserver
}

// newFakeModel builds a model that emits "hello" when fn is nil. It satisfies
// domain.ModelStream (Stream plus Observe).
func newFakeModel(fn fakeStreamFunc) *fakeModel {
	if fn == nil {
		fn = func(state *fakeModelState, ctx context.Context, messages []domain.ModelMessage, emit func(string) error) error {
			return emit("hello")
		}
	}
	return &fakeModel{state: &fakeModelState{streamFn: fn}}
}

func (m *fakeModel) Stream(ctx context.Context, messages []domain.ModelMessage, emit func(string) error) error {
	return m.state.run(ctx, messages, emit)
}

func (m *fakeModel) Observe(observer domain.ModelObserver) domain.ModelStream {
	m.state.mu.Lock()
	m.state.observer = observer
	m.state.observeHits++
	m.state.mu.Unlock()
	return &observedFakeModel{state: m.state, observer: observer}
}

func (o *observedFakeModel) Observe(observer domain.ModelObserver) domain.ModelStream {
	o.state.mu.Lock()
	o.state.observer = observer
	o.state.observeHits++
	o.state.mu.Unlock()
	return &observedFakeModel{state: o.state, observer: observer}
}

func (o *observedFakeModel) Stream(ctx context.Context, messages []domain.ModelMessage, emit func(string) error) error {
	return o.state.run(ctx, messages, emit)
}

func (s *fakeModelState) run(ctx context.Context, messages []domain.ModelMessage, emit func(string) error) error {
	s.mu.Lock()
	s.requests = append(s.requests, append([]domain.ModelMessage(nil), messages...))
	fn := s.streamFn
	s.mu.Unlock()
	return fn(s, ctx, messages, emit)
}

func (s *fakeModelState) notify(observation domain.ModelAttemptObservation) {
	s.mu.Lock()
	observer := s.observer
	s.mu.Unlock()
	if observer != nil {
		observer(observation)
	}
}

func (s *fakeModelState) requestsSnapshot() [][]domain.ModelMessage {
	s.mu.Lock()
	defer s.mu.Unlock()
	result := make([][]domain.ModelMessage, len(s.requests))
	for index, request := range s.requests {
		result[index] = append([]domain.ModelMessage(nil), request...)
	}
	return result
}

func (s *fakeModelState) observeCount() int {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.observeHits
}

func newTestGenerations(store *fakeStore, audio domain.VoiceAudioStorage, mem domain.MemoryService, speakers domain.SpeakerDirectory, diag *diagnostics.Diagnostics) *Generations {
	compactor := contextwin.NewCompactor(store, contextwin.CompactorOptions{})
	return NewGenerations(store, audio, mem, compactor, speakers, diag)
}

func requireRequestError(t *testing.T, err error, status int, message string) {
	t.Helper()
	var requestErr *domain.RequestError
	if !errors.As(err, &requestErr) {
		t.Fatalf("want *domain.RequestError, got %T: %v", err, err)
	}
	if requestErr.StatusCode != status || requestErr.Message != message {
		t.Fatalf("request error = %d %q, want %d %q", requestErr.StatusCode, requestErr.Message, status, message)
	}
}

func testStringPtr(value string) *string { return &value }
func testIntPtr(value int) *int          { return &value }
func testBoolPtr(value bool) *bool       { return &value }
