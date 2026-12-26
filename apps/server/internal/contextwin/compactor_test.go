package contextwin

import (
	"context"
	"errors"
	"fmt"
	"reflect"
	"strings"
	"sync"
	"testing"
	"time"

	"xder-chat-bot/server/internal/domain"
	"xder-chat-bot/server/internal/persona"
)

var (
	_ domain.ContextStore = (*fakeStore)(nil)
	_ domain.ModelStream  = (*testModel)(nil)
)

type fakeSession struct {
	session  domain.Session
	messages []domain.PositionedMessage
	settings domain.SessionSettings
	summary  *domain.ContextSummary
}

// fakeStore is an in-memory domain.ContextStore with the same boundary-preserving
// save rule as the SQLite store. Hooks let tests interleave concurrent state changes.
type fakeStore struct {
	mu                sync.Mutex
	sessions          map[string]*fakeSession
	nextPosition      int
	getPositionsCalls int
	getPositionsHook  func(sess *fakeSession, call int)
	saveSummaryHook   func(id string, summary domain.ContextSummaryInput) (bool, error)
}

func newFakeStore() *fakeStore {
	return &fakeStore{sessions: make(map[string]*fakeSession), nextPosition: 1}
}

func (s *fakeStore) GetSessionWithPositions(id string) (*domain.SessionWithPositions, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.getPositionsCalls++
	sess := s.sessions[id]
	if sess != nil && s.getPositionsHook != nil {
		s.getPositionsHook(sess, s.getPositionsCalls)
	}
	if sess == nil {
		return nil, nil
	}
	messages := make([]domain.PositionedMessage, len(sess.messages))
	copy(messages, sess.messages)
	return &domain.SessionWithPositions{Session: sess.session, Messages: messages}, nil
}

func (s *fakeStore) GetSessionSettings(id string) (domain.SessionSettings, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if sess := s.sessions[id]; sess != nil {
		return sess.settings, nil
	}
	return domain.SessionSettings{}, nil
}

func (s *fakeStore) GetContextSummary(id string) (*domain.ContextSummary, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	sess := s.sessions[id]
	if sess == nil || sess.summary == nil {
		return nil, nil
	}
	copied := *sess.summary
	return &copied, nil
}

func (s *fakeStore) SaveContextSummary(id string, summary domain.ContextSummaryInput) (bool, error) {
	s.mu.Lock()
	hook := s.saveSummaryHook
	s.mu.Unlock()
	if hook != nil {
		return hook(id, summary)
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	sess := s.sessions[id]
	if sess == nil {
		return false, nil
	}
	if sess.summary != nil && summary.SummarizedThrough <= sess.summary.SummarizedThrough {
		return false, nil
	}
	sess.summary = &domain.ContextSummary{
		SummarizedThrough: summary.SummarizedThrough,
		Summary:           summary.Summary,
		SummaryTokens:     summary.SummaryTokens,
		SourceModel:       summary.SourceModel,
		PromptVersion:     summary.PromptVersion,
		UpdatedAt:         "2026-12-24T00:00:00.000Z",
	}
	return true, nil
}

func (s *fakeStore) createSession(id string) domain.Session {
	s.mu.Lock()
	defer s.mu.Unlock()
	sess := &fakeSession{
		session:  domain.Session{ID: id, Title: "测试会话", UpdatedAt: "2026-12-24T00:00:00.000Z"},
		settings: domain.SessionSettings{ContextWindowTokens: domain.DefaultContextWindow},
	}
	s.sessions[id] = sess
	return sess.session
}

func (s *fakeStore) saveSettings(id string, windowTokens int) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if sess := s.sessions[id]; sess != nil {
		sess.settings = domain.SessionSettings{ContextWindowTokens: windowTokens}
	}
}

func (s *fakeStore) addMessage(id, role, content string) int {
	s.mu.Lock()
	defer s.mu.Unlock()
	sess := s.sessions[id]
	position := s.nextPosition
	s.nextPosition++
	sess.messages = append(sess.messages, domain.PositionedMessage{
		Message: domain.Message{
			ID:        fmt.Sprintf("m-%d", position),
			Role:      role,
			Content:   content,
			Status:    domain.MessageStatusComplete,
			CreatedAt: "2026-12-24T00:00:00.000Z",
		},
		Position: position,
	})
	return position
}

func (s *fakeStore) addTurn(id string, index, size int) {
	s.addMessage(id, "user", fmt.Sprintf("第%d轮问题：%s", index, strings.Repeat("问", size)))
	s.addMessage(id, "assistant", fmt.Sprintf("第%d轮回答：%s", index, strings.Repeat("答", size)))
}

func (s *fakeStore) saveSummaryDirect(id string, boundary int, text string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	sess := s.sessions[id]
	if sess == nil {
		return
	}
	sess.summary = &domain.ContextSummary{
		SummarizedThrough: boundary,
		Summary:           text,
		SummaryTokens:     EstimateTokens(text),
		SourceModel:       "test",
		PromptVersion:     SummaryPromptVersion,
		UpdatedAt:         "2026-12-24T00:00:00.000Z",
	}
}

func (s *fakeStore) setGetPositionsHook(hook func(sess *fakeSession, call int)) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.getPositionsHook = hook
}

func (s *fakeStore) setSaveSummaryHook(hook func(id string, summary domain.ContextSummaryInput) (bool, error)) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.saveSummaryHook = hook
}

func (s *fakeStore) summarySnapshot(id string) *domain.ContextSummary {
	s.mu.Lock()
	defer s.mu.Unlock()
	sess := s.sessions[id]
	if sess == nil || sess.summary == nil {
		return nil
	}
	copied := *sess.summary
	return &copied
}

func (s *fakeStore) messagesCount(id string) int {
	s.mu.Lock()
	defer s.mu.Unlock()
	if sess := s.sessions[id]; sess != nil {
		return len(sess.messages)
	}
	return 0
}

type testModel struct {
	mu       sync.Mutex
	calls    [][]domain.ModelMessage
	reply    string
	streamFn func(ctx context.Context, messages []domain.ModelMessage, emit func(string) error) error
}

func (m *testModel) Stream(ctx context.Context, messages []domain.ModelMessage, emit func(string) error) error {
	copied := make([]domain.ModelMessage, len(messages))
	copy(copied, messages)
	m.mu.Lock()
	m.calls = append(m.calls, copied)
	fn := m.streamFn
	reply := m.reply
	m.mu.Unlock()
	if fn != nil {
		return fn(ctx, messages, emit)
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	if reply != "" {
		return emit(reply)
	}
	return nil
}

func (m *testModel) Observe(_ domain.ModelObserver) domain.ModelStream { return m }

func (m *testModel) callCount() int {
	m.mu.Lock()
	defer m.mu.Unlock()
	return len(m.calls)
}

func (m *testModel) callMessages() [][]domain.ModelMessage {
	m.mu.Lock()
	defer m.mu.Unlock()
	out := make([][]domain.ModelMessage, len(m.calls))
	for i, call := range m.calls {
		out[i] = append([]domain.ModelMessage(nil), call...)
	}
	return out
}

type eventRecorder struct {
	mu     sync.Mutex
	events []domain.ContextCompactionEvent
}

func (r *eventRecorder) observe(event domain.ContextCompactionEvent) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.events = append(r.events, event)
}

func (r *eventRecorder) snapshot() []domain.ContextCompactionEvent {
	r.mu.Lock()
	defer r.mu.Unlock()
	return append([]domain.ContextCompactionEvent(nil), r.events...)
}

type errorRecorder struct {
	mu   sync.Mutex
	errs []error
}

func (r *errorRecorder) record(err error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.errs = append(r.errs, err)
}

func (r *errorRecorder) snapshot() []error {
	r.mu.Lock()
	defer r.mu.Unlock()
	return append([]error(nil), r.errs...)
}

type compactionResult struct {
	changed bool
	err     error
}

func waitForSignal(t *testing.T, ch <-chan struct{}, label string) {
	t.Helper()
	select {
	case <-ch:
	case <-time.After(2 * time.Second):
		t.Fatalf("timed out waiting for %s", label)
	}
}

func waitForCompaction(t *testing.T, ch <-chan compactionResult, label string) compactionResult {
	t.Helper()
	select {
	case result := <-ch:
		return result
	case <-time.After(2 * time.Second):
		t.Fatalf("timed out waiting for %s", label)
		return compactionResult{}
	}
}

func assertEventTypes(t *testing.T, events []domain.ContextCompactionEvent, want ...string) {
	t.Helper()
	if len(events) != len(want) {
		t.Fatalf("got %d events %#v, want types %v", len(events), events, want)
	}
	for i := range want {
		if events[i].Type != want[i] {
			t.Fatalf("event %d type = %q, want %q", i, events[i].Type, want[i])
		}
	}
}

func newTriggeredStore() (*fakeStore, string) {
	store := newFakeStore()
	session := store.createSession("session-triggered")
	store.saveSettings(session.ID, 8000)
	for index := 0; index < 8; index++ {
		store.addTurn(session.ID, index, 500)
	}
	return store, session.ID
}

func TestCompactorCompressesOldestTurnsAtThreshold(t *testing.T) {
	store, sessionID := newTriggeredStore()
	model := &testModel{reply: "简洁摘要"}
	errorsSeen := &errorRecorder{}
	events := &eventRecorder{}
	compactor := NewCompactor(store, CompactorOptions{OnError: errorsSeen.record, OnEvent: events.observe})
	defer compactor.Shutdown()
	trace := &domain.ContextCompactionTrace{GenerationID: "generation-compact"}

	changed, err := compactor.CompactIfNeeded(context.Background(), sessionID, model, "summary-model", trace)
	if err != nil {
		t.Fatalf("CompactIfNeeded() error = %v", err)
	}
	if !changed {
		t.Fatal("CompactIfNeeded() changed = false, want true")
	}
	if got := errorsSeen.snapshot(); len(got) != 0 {
		t.Fatalf("OnError calls = %#v, want none", got)
	}
	if model.callCount() == 0 {
		t.Fatal("model was never called")
	}

	summary := store.summarySnapshot(sessionID)
	if summary == nil {
		t.Fatal("context summary was not saved")
	}
	if summary.Summary != "简洁摘要" || summary.SourceModel != "summary-model" || summary.PromptVersion != SummaryPromptVersion {
		t.Fatalf("saved summary metadata = %+v", *summary)
	}
	if summary.SummarizedThrough <= 0 {
		t.Fatalf("summarizedThrough = %d, want > 0", summary.SummarizedThrough)
	}
	if summary.SummaryTokens != EstimateTokens("简洁摘要") {
		t.Fatalf("summaryTokens = %d, want %d", summary.SummaryTokens, EstimateTokens("简洁摘要"))
	}
	if got := store.messagesCount(sessionID); got != 16 {
		t.Fatalf("stored raw messages = %d, want 16", got)
	}

	recorded := events.snapshot()
	assertEventTypes(t, recorded, "started", "finished")
	startedEvent, finishedEvent := recorded[0], recorded[1]
	if startedEvent.SessionID != sessionID || startedEvent.GenerationID != "generation-compact" || startedEvent.ModelName != "summary-model" {
		t.Fatalf("started event = %+v", startedEvent)
	}
	if startedEvent.Changed || startedEvent.Reason != "" || startedEvent.Passes != 0 || startedEvent.Boundary != nil || startedEvent.SummaryTokens != nil || startedEvent.Error != nil {
		t.Fatalf("started event carries unrelated fields: %+v", startedEvent)
	}
	if finishedEvent.SessionID != sessionID || finishedEvent.GenerationID != "generation-compact" || finishedEvent.ModelName != "" {
		t.Fatalf("finished event metadata = %+v", finishedEvent)
	}
	if !finishedEvent.Changed || finishedEvent.Reason != "compacted" || finishedEvent.Passes <= 0 {
		t.Fatalf("finished event outcome = %+v", finishedEvent)
	}
	if finishedEvent.Boundary == nil || *finishedEvent.Boundary != summary.SummarizedThrough {
		t.Fatalf("finished boundary = %v, want %d", finishedEvent.Boundary, summary.SummarizedThrough)
	}
	if finishedEvent.SummaryTokens == nil || *finishedEvent.SummaryTokens != summary.SummaryTokens {
		t.Fatalf("finished summaryTokens = %v, want %d", finishedEvent.SummaryTokens, summary.SummaryTokens)
	}
	if finishedEvent.DurationMs < 0 || finishedEvent.Error != nil {
		t.Fatalf("finished event has invalid duration or error: %+v", finishedEvent)
	}

	calls := model.callMessages()
	if len(calls) == 0 {
		t.Fatal("no captured model calls")
	}
	if finishedEvent.Passes != len(calls) {
		t.Fatalf("passes = %d, model calls = %d, want equal", finishedEvent.Passes, len(calls))
	}
	firstCall := calls[0]
	if len(firstCall) != 2 || firstCall[0].Role != "system" || firstCall[1].Role != "user" {
		t.Fatalf("first summary request = %#v, want system + user", firstCall)
	}
	for _, want := range []string{"对话上下文压缩器", "不超过约 640 个估算 token（约 640 个汉字）", "6. 使用简洁中文纯文本"} {
		if !strings.Contains(firstCall[0].Content, want) {
			t.Fatalf("summary system prompt is missing %q: %q", want, firstCall[0].Content)
		}
	}
	for _, want := range []string{"【已有摘要】\n（无）\n\n【需要并入摘要的较早对话】", "主人：第0轮问题：", "大肥鱼：第0轮回答：", "请输出合并后的完整新摘要。只输出摘要正文，不要输出解释、标题或代码围栏。"} {
		if !strings.Contains(firstCall[1].Content, want) {
			t.Fatalf("first summary request is missing %q: %q", want, firstCall[1].Content)
		}
	}
	if strings.Contains(firstCall[1].Content, "第7轮问题") {
		t.Fatalf("summary request includes the newest excluded turn: %q", firstCall[1].Content)
	}
	if len(calls) > 1 {
		foundRollingSummary := false
		for _, call := range calls[1:] {
			if len(call) == 2 && strings.Contains(call[1].Content, "【已有摘要】\n简洁摘要\n\n【需要并入摘要的较早对话】") {
				foundRollingSummary = true
				break
			}
		}
		if !foundRollingSummary {
			t.Fatalf("later summary requests did not carry the rolling summary: %#v", calls)
		}
	}

	callsAfterCompaction := model.callCount()
	changedAgain, err := compactor.CompactIfNeeded(context.Background(), sessionID, model, "summary-model", nil)
	if err != nil || changedAgain {
		t.Fatalf("second CompactIfNeeded() = (%v, %v), want (false, nil)", changedAgain, err)
	}
	if model.callCount() != callsAfterCompaction {
		t.Fatalf("second call invoked the model: calls %d -> %d", callsAfterCompaction, model.callCount())
	}
}

func TestCompactorUsesRollingSummaryAndRecentVerbatimTurns(t *testing.T) {
	store := newFakeStore()
	session := store.createSession("session-rolling")
	for index := 0; index < 5; index++ {
		store.addTurn(session.ID, index, 50)
	}
	positioned, err := store.GetSessionWithPositions(session.ID)
	if err != nil || positioned == nil || len(positioned.Messages) < 6 {
		t.Fatalf("fake store setup failed: positioned=%#v err=%v", positioned, err)
	}
	boundary := positioned.Messages[5].Position
	store.saveSummaryDirect(session.ID, boundary, "较早对话摘要测试")

	compactor := NewCompactor(store, CompactorOptions{})
	defer compactor.Shutdown()
	active, err := compactor.inspectActiveContext(session.ID)
	if err != nil {
		t.Fatalf("inspectActiveContext() error = %v", err)
	}
	if active == nil || active.summary == nil || active.summary.Summary != "较早对话摘要测试" {
		t.Fatalf("active summary = %#v", active)
	}
	if len(active.recent) != 4 {
		t.Fatalf("recent messages = %d, want 4", len(active.recent))
	}
	for _, message := range active.recent {
		if strings.Contains(message.Content, "第0轮问题") {
			t.Fatalf("recent messages include summarized turn 0: %q", message.Content)
		}
	}
	foundTurn3 := false
	for _, message := range active.recent {
		if strings.Contains(message.Content, "第3轮问题") {
			foundTurn3 = true
		}
	}
	if !foundTurn3 {
		t.Fatal("recent messages do not include turn 3")
	}

	rawWant := []domain.ModelMessage{
		{Role: "user", Content: fmt.Sprintf("第3轮问题：%s", strings.Repeat("问", 50))},
		{Role: "assistant", Content: fmt.Sprintf("第3轮回答：%s", strings.Repeat("答", 50))},
		{Role: "user", Content: fmt.Sprintf("第4轮问题：%s", strings.Repeat("问", 50))},
		{Role: "assistant", Content: fmt.Sprintf("第4轮回答：%s", strings.Repeat("答", 50))},
	}
	if !reflect.DeepEqual(active.rawHistory, rawWant) {
		t.Fatalf("raw history = %#v, want %#v", active.rawHistory, rawWant)
	}
	if active.rawTokens != EstimateMessagesTokens(rawWant) {
		t.Fatalf("rawTokens = %d, want %d", active.rawTokens, EstimateMessagesTokens(rawWant))
	}
	if store.messagesCount(session.ID) != 10 {
		t.Fatalf("raw messages changed during inspection: %d", store.messagesCount(session.ID))
	}

	// Generations lives in internal/chat; mirror its history assembly using the
	// contextwin outputs to check the same rolling-summary and recent-turn behavior.
	sent := []domain.ModelMessage{
		{Role: "system", Content: persona.CompanionPersona},
		{Role: "system", Content: persona.VoiceCallGuidance},
		{Role: "system", Content: FormatContextSummary(*active.summary)},
	}
	sent = append(sent, active.rawHistory...)
	sent = append(sent, domain.ModelMessage{Role: "user", Content: "现在的问题"})
	hasSummarySystem := false
	foundTurn3InSent := false
	for _, message := range sent {
		if strings.Contains(message.Content, "第0轮问题") {
			t.Fatalf("assembled model history includes summarized turn 0: %q", message.Content)
		}
		if message.Role == "system" && strings.Contains(message.Content, "较早对话摘要测试") {
			hasSummarySystem = true
		}
		if strings.Contains(message.Content, "第3轮问题") {
			foundTurn3InSent = true
		}
	}
	if !hasSummarySystem {
		t.Fatal("assembled model history has no system summary block")
	}
	if !foundTurn3InSent {
		t.Fatal("assembled model history does not include turn 3")
	}
	// ModelMessage holds a ToolCalls slice, so it is not comparable with ==;
	// DeepEqual keeps the same whole-message assertion.
	if !reflect.DeepEqual(sent[len(sent)-1], domain.ModelMessage{Role: "user", Content: "现在的问题"}) {
		t.Fatalf("last assembled message = %#v, want the current question", sent[len(sent)-1])
	}
}

func TestCompactorReportsBelowThreshold(t *testing.T) {
	store := newFakeStore()
	session := store.createSession("session-below")
	store.addTurn(session.ID, 0, 10)
	model := &testModel{reply: "不应被调用"}
	errorsSeen := &errorRecorder{}
	events := &eventRecorder{}
	compactor := NewCompactor(store, CompactorOptions{OnError: errorsSeen.record, OnEvent: events.observe})
	defer compactor.Shutdown()

	changed, err := compactor.CompactIfNeeded(context.Background(), session.ID, model, "model-below", &domain.ContextCompactionTrace{GenerationID: "generation-below"})
	if err != nil || changed {
		t.Fatalf("CompactIfNeeded() = (%v, %v), want (false, nil)", changed, err)
	}
	if model.callCount() != 0 || len(errorsSeen.snapshot()) != 0 {
		t.Fatalf("below-threshold run called model or onError: calls=%d errors=%#v", model.callCount(), errorsSeen.snapshot())
	}
	recorded := events.snapshot()
	assertEventTypes(t, recorded, "started", "finished")
	if recorded[0].ModelName != "model-below" || recorded[0].GenerationID != "generation-below" {
		t.Fatalf("started event = %+v", recorded[0])
	}
	finished := recorded[1]
	if finished.SessionID != session.ID || finished.GenerationID != "generation-below" {
		t.Fatalf("finished event metadata = %+v", finished)
	}
	if finished.Changed || finished.Reason != "below-threshold" || finished.Passes != 0 || finished.Boundary != nil || finished.SummaryTokens != nil || finished.Error != nil || finished.DurationMs < 0 {
		t.Fatalf("finished event = %+v", finished)
	}
}

func TestCompactorReportsMissingSession(t *testing.T) {
	store := newFakeStore()
	model := &testModel{reply: "不应被调用"}
	errorsSeen := &errorRecorder{}
	events := &eventRecorder{}
	compactor := NewCompactor(store, CompactorOptions{OnError: errorsSeen.record, OnEvent: events.observe})
	defer compactor.Shutdown()

	changed, err := compactor.CompactIfNeeded(context.Background(), "missing-session", model, "model-missing", &domain.ContextCompactionTrace{GenerationID: "generation-missing"})
	if err != nil || changed {
		t.Fatalf("CompactIfNeeded() = (%v, %v), want (false, nil)", changed, err)
	}
	if model.callCount() != 0 || len(errorsSeen.snapshot()) != 0 {
		t.Fatalf("missing-session run called model or onError: calls=%d errors=%#v", model.callCount(), errorsSeen.snapshot())
	}
	recorded := events.snapshot()
	assertEventTypes(t, recorded, "started", "finished")
	finished := recorded[1]
	if finished.SessionID != "missing-session" || finished.GenerationID != "generation-missing" {
		t.Fatalf("finished event metadata = %+v", finished)
	}
	if finished.Changed || finished.Reason != "session-not-found" || finished.Passes != 0 || finished.Boundary != nil || finished.SummaryTokens != nil || finished.Error != nil || finished.DurationMs < 0 {
		t.Fatalf("finished event = %+v", finished)
	}
}

func TestCompactorReportsNotEnoughHistory(t *testing.T) {
	store := newFakeStore()
	session := store.createSession("session-one-turn")
	store.saveSettings(session.ID, 8000)
	store.addMessage(session.ID, "user", strings.Repeat("问", 7000))
	model := &testModel{reply: "不应被调用"}
	errorsSeen := &errorRecorder{}
	events := &eventRecorder{}
	compactor := NewCompactor(store, CompactorOptions{OnError: errorsSeen.record, OnEvent: events.observe})
	defer compactor.Shutdown()

	changed, err := compactor.CompactIfNeeded(context.Background(), session.ID, model, "model-one-turn", nil)
	if err != nil || changed {
		t.Fatalf("CompactIfNeeded() = (%v, %v), want (false, nil)", changed, err)
	}
	if model.callCount() != 0 || len(errorsSeen.snapshot()) != 0 {
		t.Fatalf("one-turn run called model or onError: calls=%d errors=%#v", model.callCount(), errorsSeen.snapshot())
	}
	recorded := events.snapshot()
	assertEventTypes(t, recorded, "started", "finished")
	finished := recorded[1]
	if finished.Changed || finished.Reason != "not-enough-history" || finished.Passes != 0 || finished.Boundary != nil || finished.SummaryTokens != nil || finished.Error != nil || finished.DurationMs < 0 {
		t.Fatalf("finished event = %+v", finished)
	}
}

func TestCompactorReportsAlreadyWithinTarget(t *testing.T) {
	store, sessionID := newTriggeredStore()
	store.setGetPositionsHook(func(sess *fakeSession, call int) {
		if sess != nil && call == 2 {
			// Simulate history shrinking between the threshold probe and the pass.
			sess.messages = sess.messages[:1]
		}
	})
	model := &testModel{reply: "不应被调用"}
	errorsSeen := &errorRecorder{}
	events := &eventRecorder{}
	compactor := NewCompactor(store, CompactorOptions{OnError: errorsSeen.record, OnEvent: events.observe})
	defer compactor.Shutdown()

	changed, err := compactor.CompactIfNeeded(context.Background(), sessionID, model, "model-target", nil)
	if err != nil || changed {
		t.Fatalf("CompactIfNeeded() = (%v, %v), want (false, nil)", changed, err)
	}
	if model.callCount() != 0 || len(errorsSeen.snapshot()) != 0 {
		t.Fatalf("within-target run called model or onError: calls=%d errors=%#v", model.callCount(), errorsSeen.snapshot())
	}
	recorded := events.snapshot()
	assertEventTypes(t, recorded, "started", "finished")
	finished := recorded[1]
	if finished.Changed || finished.Reason != "already-within-target" || finished.Passes != 0 || finished.Boundary != nil || finished.SummaryTokens != nil || finished.Error != nil || finished.DurationMs < 0 {
		t.Fatalf("finished event = %+v", finished)
	}
}

func TestCompactorReportsBoundaryNotAdvanced(t *testing.T) {
	store, sessionID := newTriggeredStore()
	store.setSaveSummaryHook(func(string, domain.ContextSummaryInput) (bool, error) {
		return false, nil
	})
	model := &testModel{reply: "摘要"}
	errorsSeen := &errorRecorder{}
	events := &eventRecorder{}
	compactor := NewCompactor(store, CompactorOptions{OnError: errorsSeen.record, OnEvent: events.observe})
	defer compactor.Shutdown()

	changed, err := compactor.CompactIfNeeded(context.Background(), sessionID, model, "model-boundary", nil)
	if err != nil || changed {
		t.Fatalf("CompactIfNeeded() = (%v, %v), want (false, nil)", changed, err)
	}
	if model.callCount() != 1 {
		t.Fatalf("model calls = %d, want 1", model.callCount())
	}
	if len(errorsSeen.snapshot()) != 0 {
		t.Fatalf("OnError calls = %#v, want none", errorsSeen.snapshot())
	}
	if store.summarySnapshot(sessionID) != nil {
		t.Fatal("summary was saved after SaveContextSummary returned false")
	}
	recorded := events.snapshot()
	assertEventTypes(t, recorded, "started", "finished")
	finished := recorded[1]
	if finished.Changed || finished.Reason != "boundary-not-advanced" || finished.Passes != 0 || finished.Boundary != nil || finished.SummaryTokens != nil || finished.Error != nil || finished.DurationMs < 0 {
		t.Fatalf("finished event = %+v", finished)
	}
}

func TestCompactorModelFailureKeepsBoundaryAndIsolatesCallbacks(t *testing.T) {
	store, sessionID := newTriggeredStore()
	positioned, err := store.GetSessionWithPositions(sessionID)
	if err != nil || positioned == nil || len(positioned.Messages) < 2 {
		t.Fatalf("fake store setup failed: positioned=%#v err=%v", positioned, err)
	}
	existingBoundary := positioned.Messages[1].Position
	store.saveSummaryDirect(sessionID, existingBoundary, "旧摘要")

	sentinel := errors.New("model down")
	model := &testModel{streamFn: func(ctx context.Context, messages []domain.ModelMessage, emit func(string) error) error {
		return sentinel
	}}
	errorsSeen := &errorRecorder{}
	events := &eventRecorder{}
	compactor := NewCompactor(store, CompactorOptions{
		OnError: func(err error) {
			errorsSeen.record(err)
			panic("onError panic must be isolated")
		},
		OnEvent: events.observe,
	})
	defer compactor.Shutdown()

	changed, gotErr := compactor.CompactIfNeeded(context.Background(), sessionID, model, "model-fail", &domain.ContextCompactionTrace{GenerationID: "generation-fail"})
	if gotErr == nil {
		t.Fatal("CompactIfNeeded() error = nil, want model failure")
	}
	if changed || !errors.Is(gotErr, sentinel) {
		t.Fatalf("CompactIfNeeded() = (%v, %v), want (false, sentinel)", changed, gotErr)
	}
	recordedErrors := errorsSeen.snapshot()
	if len(recordedErrors) != 1 || !errors.Is(recordedErrors[0], sentinel) {
		t.Fatalf("OnError calls = %#v, want the model error once", recordedErrors)
	}

	recorded := events.snapshot()
	assertEventTypes(t, recorded, "started", "failed")
	failed := recorded[1]
	if failed.SessionID != sessionID || failed.GenerationID != "generation-fail" || failed.ModelName != "" {
		t.Fatalf("failed event metadata = %+v", failed)
	}
	if failed.Changed || failed.Reason != "" || failed.Passes != 0 || failed.SummaryTokens != nil {
		t.Fatalf("failed event carries unrelated outcome fields: %+v", failed)
	}
	if failed.Boundary == nil || *failed.Boundary != existingBoundary {
		t.Fatalf("failed event boundary = %v, want existing boundary %d", failed.Boundary, existingBoundary)
	}
	eventErr, ok := failed.Error.(error)
	if !ok || !errors.Is(eventErr, sentinel) {
		t.Fatalf("failed event error = %#v, want the model error", failed.Error)
	}
	if failed.DurationMs < 0 {
		t.Fatalf("failed durationMs = %v, want >= 0", failed.DurationMs)
	}

	summary := store.summarySnapshot(sessionID)
	if summary == nil || summary.Summary != "旧摘要" || summary.SummarizedThrough != existingBoundary || summary.SourceModel != "test" {
		t.Fatalf("failed compaction changed the stored boundary: %#v", summary)
	}
	if got := store.messagesCount(sessionID); got != 16 {
		t.Fatalf("stored raw messages after failure = %d, want 16", got)
	}

	// A failed invocation must release its single-flight entry so a retry can advance.
	recoveredModel := &testModel{reply: "新摘要"}
	changed, err = compactor.CompactIfNeeded(context.Background(), sessionID, recoveredModel, "model-fail", nil)
	if err != nil || !changed {
		t.Fatalf("retry CompactIfNeeded() = (%v, %v), want (true, nil)", changed, err)
	}
	after := store.summarySnapshot(sessionID)
	if after == nil || after.Summary != "新摘要" || after.SummarizedThrough <= existingBoundary {
		t.Fatalf("retry did not advance the boundary: %#v", after)
	}
}

func TestCompactorRejectsEmptySummary(t *testing.T) {
	store, sessionID := newTriggeredStore()
	model := &testModel{reply: ""}
	errorsSeen := &errorRecorder{}
	events := &eventRecorder{}
	compactor := NewCompactor(store, CompactorOptions{OnError: errorsSeen.record, OnEvent: events.observe})
	defer compactor.Shutdown()

	changed, err := compactor.CompactIfNeeded(context.Background(), sessionID, model, "model-empty", nil)
	if err == nil || err.Error() != "Context summary was empty" {
		t.Fatalf("CompactIfNeeded() error = %v, want Context summary was empty", err)
	}
	if changed {
		t.Fatal("CompactIfNeeded() changed = true after empty summary")
	}
	if model.callCount() != 1 {
		t.Fatalf("model calls = %d, want 1", model.callCount())
	}
	if store.summarySnapshot(sessionID) != nil {
		t.Fatal("empty summary was saved")
	}
	recorded := events.snapshot()
	assertEventTypes(t, recorded, "started", "failed")
	failed := recorded[1]
	if failed.Changed || failed.Reason != "" || failed.Passes != 0 || failed.Boundary != nil || failed.SummaryTokens != nil {
		t.Fatalf("failed event carries unrelated outcome fields: %+v", failed)
	}
	eventErr, ok := failed.Error.(error)
	if !ok || eventErr.Error() != "Context summary was empty" {
		t.Fatalf("failed event error = %#v", failed.Error)
	}
	recordedErrors := errorsSeen.snapshot()
	if len(recordedErrors) != 1 || recordedErrors[0].Error() != "Context summary was empty" {
		t.Fatalf("OnError calls = %#v", recordedErrors)
	}
}

func TestCompactorIsolatesObserverPanics(t *testing.T) {
	t.Run("options observer panic does not block the trace observer or compaction", func(t *testing.T) {
		store, sessionID := newTriggeredStore()
		model := &testModel{reply: "摘要"}
		traceEvents := &eventRecorder{}
		compactor := NewCompactor(store, CompactorOptions{
			OnEvent: func(domain.ContextCompactionEvent) { panic("options observer panic") },
			OnError: func(error) { panic("onError panic") },
		})
		defer compactor.Shutdown()
		trace := &domain.ContextCompactionTrace{GenerationID: "generation-observer", OnEvent: traceEvents.observe}

		changed, err := compactor.CompactIfNeeded(context.Background(), sessionID, model, "model-observer", trace)
		if err != nil || !changed {
			t.Fatalf("CompactIfNeeded() = (%v, %v), want (true, nil)", changed, err)
		}
		recorded := traceEvents.snapshot()
		assertEventTypes(t, recorded, "started", "finished")
		if !recorded[1].Changed || recorded[1].Reason != "compacted" {
			t.Fatalf("finished event = %+v", recorded[1])
		}
		if summary := store.summarySnapshot(sessionID); summary == nil || summary.Summary != "摘要" {
			t.Fatalf("compaction summary = %#v", summary)
		}
	})

	t.Run("trace observer panic does not block the options observer or compaction", func(t *testing.T) {
		store, sessionID := newTriggeredStore()
		model := &testModel{reply: "摘要"}
		optionEvents := &eventRecorder{}
		compactor := NewCompactor(store, CompactorOptions{OnEvent: optionEvents.observe})
		defer compactor.Shutdown()
		trace := &domain.ContextCompactionTrace{
			GenerationID: "generation-observer",
			OnEvent:      func(domain.ContextCompactionEvent) { panic("trace observer panic") },
		}

		changed, err := compactor.CompactIfNeeded(context.Background(), sessionID, model, "model-observer", trace)
		if err != nil || !changed {
			t.Fatalf("CompactIfNeeded() = (%v, %v), want (true, nil)", changed, err)
		}
		recorded := optionEvents.snapshot()
		assertEventTypes(t, recorded, "started", "finished")
		if !recorded[1].Changed || recorded[1].Reason != "compacted" {
			t.Fatalf("finished event = %+v", recorded[1])
		}
	})
}

func TestCompactorStopsOnContextCancellation(t *testing.T) {
	store, sessionID := newTriggeredStore()
	started := make(chan struct{})
	var startOnce sync.Once
	model := &testModel{streamFn: func(ctx context.Context, messages []domain.ModelMessage, emit func(string) error) error {
		startOnce.Do(func() { close(started) })
		<-ctx.Done()
		return ctx.Err()
	}}
	errorsSeen := &errorRecorder{}
	events := &eventRecorder{}
	compactor := NewCompactor(store, CompactorOptions{OnError: errorsSeen.record, OnEvent: events.observe})
	defer compactor.Shutdown()

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	resultCh := make(chan compactionResult, 1)
	go func() {
		changed, err := compactor.CompactIfNeeded(ctx, sessionID, model, "model-cancel", nil)
		resultCh <- compactionResult{changed: changed, err: err}
	}()
	waitForSignal(t, started, "model stream start")
	cancel()
	result := waitForCompaction(t, resultCh, "canceled compaction")
	if result.changed || !errors.Is(result.err, context.Canceled) {
		t.Fatalf("CompactIfNeeded() = (%v, %v), want (false, context.Canceled)", result.changed, result.err)
	}
	if model.callCount() != 1 {
		t.Fatalf("model calls = %d, want 1", model.callCount())
	}
	if store.summarySnapshot(sessionID) != nil {
		t.Fatal("canceled compaction saved a summary")
	}
	recordedErrors := errorsSeen.snapshot()
	if len(recordedErrors) != 1 || !errors.Is(recordedErrors[0], context.Canceled) {
		t.Fatalf("OnError calls = %#v, want context.Canceled once", recordedErrors)
	}
	recorded := events.snapshot()
	assertEventTypes(t, recorded, "started", "failed")
	failed := recorded[1]
	if failed.Changed || failed.Reason != "" || failed.Passes != 0 || failed.Boundary != nil || failed.SummaryTokens != nil {
		t.Fatalf("failed event carries unrelated outcome fields: %+v", failed)
	}
	eventErr, ok := failed.Error.(error)
	if !ok || !errors.Is(eventErr, context.Canceled) {
		t.Fatalf("failed event error = %#v, want context.Canceled", failed.Error)
	}
}

func TestCompactorTimesOut(t *testing.T) {
	store, sessionID := newTriggeredStore()
	model := &testModel{streamFn: func(ctx context.Context, messages []domain.ModelMessage, emit func(string) error) error {
		<-ctx.Done()
		return ctx.Err()
	}}
	errorsSeen := &errorRecorder{}
	events := &eventRecorder{}
	compactor := NewCompactor(store, CompactorOptions{OnError: errorsSeen.record, OnEvent: events.observe})
	compactor.timeout = 20 * time.Millisecond
	defer compactor.Shutdown()

	changed, err := compactor.CompactIfNeeded(context.Background(), sessionID, model, "model-timeout", nil)
	if changed || !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("CompactIfNeeded() = (%v, %v), want (false, context.DeadlineExceeded)", changed, err)
	}
	if model.callCount() != 1 || store.summarySnapshot(sessionID) != nil {
		t.Fatalf("timeout result: calls=%d summary=%#v", model.callCount(), store.summarySnapshot(sessionID))
	}
	recordedErrors := errorsSeen.snapshot()
	if len(recordedErrors) != 1 || !errors.Is(recordedErrors[0], context.DeadlineExceeded) {
		t.Fatalf("OnError calls = %#v, want context.DeadlineExceeded once", recordedErrors)
	}
	recorded := events.snapshot()
	assertEventTypes(t, recorded, "started", "failed")
	eventErr, ok := recorded[1].Error.(error)
	if !ok || !errors.Is(eventErr, context.DeadlineExceeded) {
		t.Fatalf("failed event error = %#v, want context.DeadlineExceeded", recorded[1].Error)
	}
}

func TestCompactorShutdownCancelsAndWaits(t *testing.T) {
	store, sessionID := newTriggeredStore()
	started := make(chan struct{})
	streamFinished := make(chan struct{})
	var startOnce, finishOnce sync.Once
	model := &testModel{streamFn: func(ctx context.Context, messages []domain.ModelMessage, emit func(string) error) error {
		startOnce.Do(func() { close(started) })
		<-ctx.Done()
		finishOnce.Do(func() { close(streamFinished) })
		return ctx.Err()
	}}
	errorsSeen := &errorRecorder{}
	events := &eventRecorder{}
	compactor := NewCompactor(store, CompactorOptions{OnError: errorsSeen.record, OnEvent: events.observe})
	defer compactor.Shutdown()

	resultCh := make(chan compactionResult, 1)
	go func() {
		changed, err := compactor.CompactIfNeeded(context.Background(), sessionID, model, "model-shutdown", nil)
		resultCh <- compactionResult{changed: changed, err: err}
	}()
	waitForSignal(t, started, "model stream start")
	shutdownDone := make(chan struct{})
	go func() {
		compactor.Shutdown()
		close(shutdownDone)
	}()
	waitForSignal(t, shutdownDone, "compactor shutdown")
	select {
	case <-streamFinished:
	default:
		t.Fatal("Shutdown returned before the model stream observed cancellation")
	}
	result := waitForCompaction(t, resultCh, "shutdown compaction")
	if result.changed || !errors.Is(result.err, context.Canceled) {
		t.Fatalf("CompactIfNeeded() = (%v, %v), want (false, context.Canceled)", result.changed, result.err)
	}
	recordedErrors := errorsSeen.snapshot()
	if len(recordedErrors) != 1 || !errors.Is(recordedErrors[0], context.Canceled) {
		t.Fatalf("OnError calls = %#v, want context.Canceled once", recordedErrors)
	}
	recorded := events.snapshot()
	assertEventTypes(t, recorded, "started", "failed")
	eventErr, ok := recorded[1].Error.(error)
	if !ok || !errors.Is(eventErr, context.Canceled) {
		t.Fatalf("failed event error = %#v, want context.Canceled", recorded[1].Error)
	}
	compactor.mu.Lock()
	active := len(compactor.active)
	compactor.mu.Unlock()
	if active != 0 {
		t.Fatalf("active compactions after Shutdown = %d, want 0", active)
	}
	eventsBefore := len(events.snapshot())
	afterModel := &testModel{reply: "不应被调用"}
	changed, err := compactor.CompactIfNeeded(context.Background(), sessionID, afterModel, "model-after-shutdown", nil)
	if changed || !errors.Is(err, context.Canceled) {
		t.Fatalf("post-Shutdown CompactIfNeeded() = (%v, %v), want (false, context.Canceled)", changed, err)
	}
	if afterModel.callCount() != 0 {
		t.Fatalf("post-Shutdown model calls = %d, want 0", afterModel.callCount())
	}
	if len(events.snapshot()) != eventsBefore {
		t.Fatal("post-Shutdown call emitted compaction events")
	}
	compactor.Shutdown() // Idempotent once all active work has completed.
}

type doneObservedContext struct {
	context.Context
	once       sync.Once
	doneCalled chan struct{}
}

// Done signals when CompactIfNeeded reaches the single-flight wait select.
func (c *doneObservedContext) Done() <-chan struct{} {
	c.once.Do(func() { close(c.doneCalled) })
	return c.Context.Done()
}

func TestCompactorSharesSingleFlightPerSession(t *testing.T) {
	store, sessionID := newTriggeredStore()
	started := make(chan struct{})
	release := make(chan struct{})
	var startOnce, releaseOnce sync.Once
	releaseAll := func() { releaseOnce.Do(func() { close(release) }) }
	defer releaseAll()
	model := &testModel{streamFn: func(ctx context.Context, messages []domain.ModelMessage, emit func(string) error) error {
		startOnce.Do(func() { close(started) })
		select {
		case <-release:
			return emit("简洁摘要")
		case <-ctx.Done():
			return ctx.Err()
		}
	}}
	errorsSeen := &errorRecorder{}
	optionEvents := &eventRecorder{}
	traceOneEvents := &eventRecorder{}
	traceTwoEvents := &eventRecorder{}
	compactor := NewCompactor(store, CompactorOptions{OnError: errorsSeen.record, OnEvent: optionEvents.observe})
	defer compactor.Shutdown()

	leaderCh := make(chan compactionResult, 1)
	go func() {
		changed, err := compactor.CompactIfNeeded(context.Background(), sessionID, model, "model-shared", &domain.ContextCompactionTrace{GenerationID: "generation-leader", OnEvent: traceOneEvents.observe})
		leaderCh <- compactionResult{changed: changed, err: err}
	}()
	waitForSignal(t, started, "leader model stream start")

	followerDoneCalled := make(chan struct{})
	followerCtx := &doneObservedContext{Context: context.Background(), doneCalled: followerDoneCalled}
	followerCh := make(chan compactionResult, 1)
	go func() {
		changed, err := compactor.CompactIfNeeded(followerCtx, sessionID, model, "model-shared", &domain.ContextCompactionTrace{GenerationID: "generation-follower", OnEvent: traceTwoEvents.observe})
		followerCh <- compactionResult{changed: changed, err: err}
	}()
	waitForSignal(t, followerDoneCalled, "follower waiting on the in-flight compaction")
	time.Sleep(20 * time.Millisecond)
	if got := model.callCount(); got != 1 {
		t.Fatalf("model calls while the leader is in flight = %d, want 1", got)
	}
	select {
	case result := <-followerCh:
		t.Fatalf("follower returned before the leader finished: %+v", result)
	default:
	}

	releaseAll()
	leaderResult := waitForCompaction(t, leaderCh, "leader compaction")
	followerResult := waitForCompaction(t, followerCh, "follower compaction")
	if !leaderResult.changed || leaderResult.err != nil {
		t.Fatalf("leader result = (%v, %v), want (true, nil)", leaderResult.changed, leaderResult.err)
	}
	if !followerResult.changed || followerResult.err != nil {
		t.Fatalf("follower result = (%v, %v), want (true, nil)", followerResult.changed, followerResult.err)
	}
	if got := errorsSeen.snapshot(); len(got) != 0 {
		t.Fatalf("OnError calls = %#v, want none", got)
	}

	recordedOptions := optionEvents.snapshot()
	assertEventTypes(t, recordedOptions, "started", "finished")
	if recordedOptions[0].GenerationID != "generation-leader" || recordedOptions[1].GenerationID != "generation-leader" {
		t.Fatalf("shared events used the wrong generation: %+v", recordedOptions)
	}
	if got, want := model.callCount(), recordedOptions[1].Passes; got != want {
		t.Fatalf("model calls = %d, want one per finished pass (%d)", got, want)
	}
	recordedTraceOne := traceOneEvents.snapshot()
	assertEventTypes(t, recordedTraceOne, "started", "finished")
	if recordedTraceOne[0].GenerationID != "generation-leader" || recordedTraceOne[1].GenerationID != "generation-leader" {
		t.Fatalf("leader trace events = %+v", recordedTraceOne)
	}
	if got := traceTwoEvents.snapshot(); len(got) != 0 {
		t.Fatalf("follower emitted events: %+v", got)
	}
	if summary := store.summarySnapshot(sessionID); summary == nil || summary.Summary != "简洁摘要" {
		t.Fatalf("summary after single-flight compaction = %#v", summary)
	}
}
