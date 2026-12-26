// Package chat implements the per-session generation state machine: it
// prepares persisted user/assistant turns, streams the model reply with
// context-window budgeting and memory recall, persists the terminal state and
// emits best-effort diagnostics for every turn.
package chat

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"strings"
	"sync"
	"sync/atomic"
	"time"
	"unicode"

	"xder-chat-bot/server/internal/contextwin"
	"xder-chat-bot/server/internal/diagnostics"
	"xder-chat-bot/server/internal/domain"
	histpkg "xder-chat-bot/server/internal/history"
	"xder-chat-bot/server/internal/memory"
	"xder-chat-bot/server/internal/persona"
	"xder-chat-bot/server/internal/plugin"
	"xder-chat-bot/server/internal/promptsettings"
	"xder-chat-bot/server/internal/replyfmt"
)

// Cancellation causes. Stop, client disconnect and shutdown all cancel the
// generation context; only the stop cause is persisted as "stopped", the
// others become "failed". Their Error() strings are the TS abort reasons
// recorded as stopReason in turn diagnostics.
var (
	errCauseStop       = errors.New("stop")
	errCauseDisconnect = errors.New("disconnected")
	errCauseShutdown   = errors.New("shutdown")
)

// activeGeneration is one registered, not yet finalized generation. ctx is
// derived from context.Background(), never from the HTTP request context: the
// HTTP layer cancels it through Disconnect, Stop or Shutdown.
type activeGeneration struct {
	id            string
	ctx           context.Context
	cancel        context.CancelCauseFunc
	finalized     chan struct{}
	finalizedOnce sync.Once
}

func (a *activeGeneration) markFinalized() {
	a.finalizedOnce.Do(func() { close(a.finalized) })
}

// Generations owns the active generations of all sessions. mu guards active
// and closed; Prepare holds it for its whole duration so the single-active and
// unique-generation-id checks are atomic across concurrent requests.
type Generations struct {
	store       domain.GenerationStore
	audio       domain.VoiceAudioStorage
	memory      domain.MemoryService
	compactor   *contextwin.Compactor
	speakers    domain.SpeakerDirectory
	promptSettings *promptsettings.Store
	diagnostics *diagnostics.Diagnostics
	extensions  atomic.Pointer[pluginResolverBox]

	mu     sync.Mutex
	active map[string]*activeGeneration
	closed bool

	// reports tracks asynchronous memory write receipts so Shutdown can wait
	// until every report has been appended and logged.
	reports          sync.WaitGroup
	shutdownDepsOnce sync.Once
}

type pluginResolverBox struct{ resolver plugin.Resolver }

// SetPlugins attaches the host plugin registry. Nil keeps the historical
// built-in voice behavior (useful for isolated package tests).
func (g *Generations) SetPlugins(registry *plugin.Registry) {
	if registry == nil {
		g.extensions.Store(nil)
		return
	}
	g.SetPluginResolver(plugin.StaticResolver(registry))
}

// SetPluginResolver attaches the character-scoped runtime resolver. Nil keeps
// the legacy in-process voice behavior for isolated package tests.
func (g *Generations) SetPluginResolver(resolver plugin.Resolver) {
	if resolver == nil {
		g.extensions.Store(nil)
		return
	}
	g.extensions.Store(&pluginResolverBox{resolver: resolver})
}

func (g *Generations) runtimeForCharacter(characterID string) *plugin.Registry {
	box := g.extensions.Load()
	if box == nil || box.resolver == nil {
		return nil
	}
	return box.resolver.Runtime(characterID)
}

// SetMediaServices lets an active media plugin provide optional attachment and
// speaker-directory services without core chat importing the voice plugin.
func (g *Generations) SetMediaServices(audio domain.VoiceAudioStorage, speakers domain.SpeakerDirectory) {
	g.mu.Lock()
	g.audio, g.speakers = audio, speakers
	g.mu.Unlock()
}

// ClearMediaServices clears the contribution only when it is still the one
// supplied by the stopping activation, so a late stop cannot erase a new one.
func (g *Generations) ClearMediaServices(audio domain.VoiceAudioStorage, speakers domain.SpeakerDirectory) {
	g.mu.Lock()
	if g.audio == audio {
		g.audio = nil
	}
	if g.speakers == speakers {
		g.speakers = nil
	}
	g.mu.Unlock()
}

// SetPromptSettings wires optional per-character user-edited system prompts.
// Nil keeps the code defaults (useful for isolated tests).
func (g *Generations) SetPromptSettings(store *promptsettings.Store) {
	g.mu.Lock()
	g.promptSettings = store
	g.mu.Unlock()
}

// PreparedGeneration is a generation whose user/assistant rows were persisted
// by Prepare and whose Run is started by the HTTP layer. Disconnect cancels it.
type PreparedGeneration struct {
	g                 *Generations
	sessionID         string
	characterID       string
	extensions        *plugin.Registry
	entry             *activeGeneration
	ctx               context.Context
	user              domain.Message
	assistant         domain.Message
	voice             bool
	messageType       domain.MessageType
	callID            string
	memoryQuery       string
	model             domain.ModelStream
	modelName         string
	diagnosticContext domain.GenerationDiagnosticContext
	started           atomic.Bool
}

// NewGenerations wires the chat engine. audio, memoryService, speakers and
// diag are optional (nil disables them). A nil compactor is replaced by a
// default one backed by store.
func NewGenerations(store domain.GenerationStore, audio domain.VoiceAudioStorage, memoryService domain.MemoryService, compactor *contextwin.Compactor, speakers domain.SpeakerDirectory, diag *diagnostics.Diagnostics) *Generations {
	if isNilService(compactor) {
		compactor = contextwin.NewCompactor(store, contextwin.CompactorOptions{})
	}
	return &Generations{
		store:       store,
		audio:       audio,
		memory:      memoryService,
		compactor:   compactor,
		speakers:    speakers,
		diagnostics: diag,
		active:      make(map[string]*activeGeneration),
	}
}

// Prepare validates a generation request, learns speaker names, stores the
// optional WAV attachment and persists the streaming user/assistant pair.
// The returned generation is registered as the session's active generation;
// the caller must run it exactly once.
func (g *Generations) Prepare(sessionID string, req domain.GenerationRequest, model domain.ModelStream, modelName string, diagnosticContext domain.GenerationDiagnosticContext) (*PreparedGeneration, error) {
	prompt := trimJSSpace(req.Content)
	if prompt == "" {
		return nil, domain.NewRequestError(http.StatusBadRequest, "Content must not be blank")
	}
	if modelName == "" {
		modelName = "unknown"
	}
	messageType := req.MessageType
	if messageType == "" {
		messageType = domain.MessageTypeText
	}
	if messageType != domain.MessageTypeText && messageType != domain.MessageTypeVoiceMessage && messageType != domain.MessageTypeVoiceCall {
		return nil, domain.NewRequestError(http.StatusBadRequest, "Invalid message type")
	}
	voice := messageType != domain.MessageTypeText

	// Hold the mutex across the active check, the duplicate-id check and the
	// registration below: TS ran all of this synchronously without awaits.
	g.mu.Lock()
	defer g.mu.Unlock()
	if g.closed {
		return nil, domain.NewRequestError(http.StatusServiceUnavailable, "Server is shutting down")
	}
	session, err := g.store.GetSessionWithPositions(sessionID)
	if err != nil {
		return nil, fmt.Errorf("chat: load session: %w", err)
	}
	if session == nil {
		return nil, domain.NewRequestError(http.StatusNotFound, "Session not found")
	}
	runtimeRegistry := g.runtimeForCharacter(session.Session.CharacterID)
	if messageType != domain.MessageTypeText && runtimeRegistry != nil && !runtimeRegistry.SupportsMessageType(string(messageType)) {
		return nil, domain.NewRequestError(http.StatusBadRequest, "Message type is not enabled")
	}
	if req.CallID != "" {
		if validator, ok := g.store.(interface {
			ValidateGenerationCall(string, string, string) error
		}); ok {
			if err := validator.ValidateGenerationCall(session.Session.CharacterID, sessionID, req.CallID); err != nil {
				return nil, err
			}
		}
	}
	if _, exists := g.active[sessionID]; exists {
		return nil, domain.NewRequestError(http.StatusConflict, "Session already has an active generation")
	}
	used, err := g.store.HasMessage(req.GenerationID)
	if err != nil {
		return nil, fmt.Errorf("chat: check generation id: %w", err)
	}
	if used {
		return nil, domain.NewRequestError(http.StatusConflict, "Generation ID already used")
	}
	mediaAudio, mediaSpeakers := g.audio, g.speakers
	if runtimeRegistry != nil {
		if media := runtimeRegistry.Media(); media != nil {
			mediaAudio, mediaSpeakers = media.Audio, media.Speakers
		}
	}
	if req.SpeakerID != "" && !isNilService(mediaSpeakers) {
		mediaSpeakers.LearnName(req.SpeakerID, prompt)
	}
	resolvedSpeakerName := req.SpeakerName
	if !isNilService(mediaSpeakers) {
		// The Go directory reports an unknown speaker as ""; the TS optional
		// chain yielded undefined there, which fell back to the request name.
		if name := mediaSpeakers.DisplayName(req.SpeakerID); name != "" {
			resolvedSpeakerName = name
		}
	}

	previousUser := ""
	for index := len(session.Messages) - 1; index >= 0; index-- {
		if session.Messages[index].Role == "user" {
			previousUser = session.Messages[index].Content
			break
		}
	}
	queryParts := make([]string, 0, 2)
	if previousUser != "" {
		queryParts = append(queryParts, previousUser)
	}
	queryParts = append(queryParts, prompt)
	memoryQuery := tailUTF16(strings.Join(queryParts, "\n"), memoryQueryLimit)

	var audio *domain.MessageAudio
	if req.AudioBase64 != "" {
		if isNilService(mediaAudio) {
			return nil, domain.NewRequestError(http.StatusServiceUnavailable, "Voice audio storage is unavailable")
		}
		wav, err := decodeAudioPayload(req.AudioBase64)
		if err != nil {
			return nil, domain.NewRequestError(http.StatusBadRequest, err.Error())
		}
		saved, err := mediaAudio.SaveWAV(wav)
		if err != nil {
			return nil, domain.NewRequestError(http.StatusBadRequest, err.Error())
		}
		audio = &saved
	}
	user, assistant, err := g.store.StartGeneration(sessionID, req.GenerationID, prompt, audio, req.SpeakerID, resolvedSpeakerName, req.CallID)
	if err != nil {
		// The WAV was stored but the turn was not: never leave an orphan file.
		if audio != nil {
			mediaAudio.Remove(audio.ID)
		}
		return nil, fmt.Errorf("chat: start generation: %w", err)
	}

	ctx, cancel := context.WithCancelCause(context.Background())
	entry := &activeGeneration{
		id:        req.GenerationID,
		ctx:       ctx,
		cancel:    cancel,
		finalized: make(chan struct{}),
	}
	g.active[sessionID] = entry
	return &PreparedGeneration{
		g:                 g,
		sessionID:         sessionID,
		characterID:       session.Session.CharacterID,
		extensions:        runtimeRegistry,
		entry:             entry,
		ctx:               ctx,
		user:              user,
		assistant:         assistant,
		voice:             voice,
		messageType:       messageType,
		callID:            req.CallID,
		memoryQuery:       memoryQuery,
		model:             model,
		modelName:         modelName,
		diagnosticContext: diagnosticContext,
	}, nil
}

// Disconnect cancels the generation as a client disconnect (persisted as
// failed). It is safe to call at any time and more than once.
func (p *PreparedGeneration) Disconnect() {
	if p == nil || p.entry == nil {
		return
	}
	p.entry.cancel(errCauseDisconnect)
}

// Stop aborts the active generation of a session when the generation id
// matches and it has not been aborted yet. It reports whether this call
// performed the abort.
func (g *Generations) Stop(sessionID, generationID string) bool {
	g.mu.Lock()
	defer g.mu.Unlock()
	generation := g.active[sessionID]
	if generation == nil || generation.id != generationID || generation.ctx.Err() != nil {
		return false
	}
	generation.cancel(errCauseStop)
	return true
}

// BeginShutdown marks the engine closed and cancels every active generation
// with the shutdown cause without waiting for persistence. It is idempotent.
// The HTTP layer calls it before releasing a blocked SSE writer, so a
// generation always records the shutdown cause instead of a generic I/O
// failure.
func (g *Generations) BeginShutdown() {
	g.mu.Lock()
	g.closed = true
	for _, generation := range g.active {
		generation.cancel(errCauseShutdown)
	}
	g.mu.Unlock()
}

// Shutdown aborts every active generation and waits until all of them have
// persisted their terminal state and released active, then shuts down the
// memory service, the context compactor and every pending memory write report.
// New generations are rejected after Shutdown starts.
func (g *Generations) Shutdown() {
	g.BeginShutdown()
	g.mu.Lock()
	pending := make([]*activeGeneration, 0, len(g.active))
	for _, generation := range g.active {
		pending = append(pending, generation)
	}
	g.mu.Unlock()
	for _, generation := range pending {
		<-generation.finalized
	}
	g.shutdownDepsOnce.Do(func() {
		if !isNilService(g.memory) {
			g.memory.Shutdown()
		}
		if !isNilService(g.compactor) {
			g.compactor.Shutdown()
		}
		g.reports.Wait()
	})
}

// releaseActive removes the generation from the active map and wakes Shutdown.
// It runs after FinishGeneration and after the follow-up reports are scheduled.
func (g *Generations) releaseActive(p *PreparedGeneration) {
	g.mu.Lock()
	if current, ok := g.active[p.sessionID]; ok && current == p.entry {
		delete(g.active, p.sessionID)
	}
	g.mu.Unlock()
	p.entry.markFinalized()
}

func (g *Generations) memoryEnabled() bool {
	return !isNilService(g.memory) && g.memory.Enabled()
}

// modelHistory is the built model input plus the pieces reported in turn
// diagnostics (the injected memory block and the summary that was applied).
type modelHistory struct {
	Messages    []domain.ModelMessage
	MemoryBlock string
	Summary     *domain.ContextSummary
}

// buildModelHistory assembles the model input: companion persona, the clipped
// memory block, the formatted context summary and the raw conversation after
// the summary boundary. The per-turn JSON control guidance is placed right
// before the current user message so it stays salient even in a long history.
func (g *Generations) buildModelHistory(sessionID string, messageType domain.MessageType, memoryContext string, budget contextwin.Budget) (modelHistory, error) {
	characterID := ""
	if session, err := g.store.GetSessionWithPositions(sessionID); err == nil && session != nil {
		characterID = session.Session.CharacterID
	}
	return g.buildModelHistoryWithRuntime(sessionID, messageType, memoryContext, budget, g.runtimeForCharacter(characterID))
}

func (g *Generations) buildModelHistoryWithRuntime(sessionID string, messageType domain.MessageType, memoryContext string, budget contextwin.Budget, runtimeRegistry *plugin.Registry) (modelHistory, error) {
	session, err := g.store.GetSessionWithPositions(sessionID)
	if err != nil {
		return modelHistory{}, fmt.Errorf("chat: load session history: %w", err)
	}
	if session == nil {
		return modelHistory{}, domain.NewRequestError(http.StatusNotFound, "Session not found")
	}
	summary, err := g.store.GetContextSummary(sessionID)
	if err != nil {
		return modelHistory{}, fmt.Errorf("chat: load context summary: %w", err)
	}
	boundary := -1
	if summary != nil {
		boundary = summary.SummarizedThrough
	}
	recent := make([]domain.Message, 0, len(session.Messages))
	for _, message := range session.Messages {
		if message.Position > boundary {
			recent = append(recent, message.Message)
		}
	}
	corePrompt := persona.CompanionPersona
	defaultBubble := promptsettings.DefaultValues().BubblePrompt
	bubblePrompt := defaultBubble
	if g.promptSettings != nil {
		if settings, settingsErr := g.promptSettings.Get(session.Session.CharacterID); settingsErr != nil {
			g.logWarn("prompt_settings.load_failed", diagnostics.Fields{"sessionId": sessionID, "error": settingsErr.Error()})
		} else {
			corePrompt = settings.CorePrompt
			bubblePrompt = settings.BubblePrompt
		}
	}
	messages := make([]domain.ModelMessage, 0, 5+len(recent))
	if strings.TrimSpace(corePrompt) != "" {
		messages = append(messages, domain.ModelMessage{Role: "system", Content: corePrompt})
	}
	guidance := ""
	if extensions := runtimeRegistry; extensions != nil {
		trigger := "chat"
		if messageType == "" {
			trigger = "incoming_call"
		}
		sections := extensions.PromptSections(plugin.PromptRequest{SessionID: sessionID, Trigger: trigger, MessageType: string(messageType)})
		parts := make([]string, 0, len(sections))
		for _, section := range sections {
			if text := strings.TrimSpace(section.Text); text != "" {
				parts = append(parts, text)
			}
		}
		guidance = strings.Join(parts, "\n\n")
		if guidance == "" && messageType == domain.MessageTypeText {
			guidance = persona.TextOnlyGuidance
		}
	} else {
		switch messageType {
		case domain.MessageTypeVoiceCall:
			guidance = persona.VoiceCallGuidance
		case domain.MessageTypeVoiceMessage:
			guidance = persona.VoiceMessageGuidance
		case domain.MessageTypeText:
			guidance = persona.TextMessageGuidance
		}
	}
	if bubblePrompt != defaultBubble {
		if strings.Contains(guidance, defaultBubble) {
			guidance = strings.Replace(guidance, defaultBubble, bubblePrompt, 1)
		} else if bubblePrompt != "" && (messageType == domain.MessageTypeText || messageType == domain.MessageTypeVoiceMessage) {
			// Text-only fallback (voice plugin disabled) has no default bubble
			// paragraph, but a user-edited rule still applies to text replies.
			guidance = strings.TrimSpace(guidance + "\n\n" + bubblePrompt)
		}
		guidance = strings.TrimSpace(guidance)
	}
	memoryBlock := ""
	if memoryContext != "" {
		clipped := contextwin.ClipToTokenBudget(memoryContext, budget.MemoryRecallTokens)
		if clipped != "" && clipped != "…" {
			memoryBlock = clipped
			messages = append(messages, domain.ModelMessage{Role: "system", Content: clipped})
		}
	}
	if summary != nil {
		messages = append(messages, domain.ModelMessage{Role: "system", Content: contextwin.FormatContextSummary(*summary)})
	}
	var speakers domain.SpeakerDirectory
	if extensions := runtimeRegistry; extensions != nil {
		if media := extensions.Media(); media != nil && !isNilService(media.Speakers) {
			speakers = media.Speakers
		}
	}
	// Metadata exists only in the model input: stored messages keep their raw
	// text, compaction/memory use the content-only builder, and the UI never
	// renders these prefixes.
	conversation := histpkg.BuildConversationHistoryWithMetadata(recent, "\n", time.Local, speakers)
	if guidance == "" {
		messages = append(messages, conversation...)
		return modelHistory{Messages: messages, MemoryBlock: memoryBlock, Summary: summary}, nil
	}
	// Real upstream models drifted from formatting rules placed near the top of
	// a long history. Put this turn's JSON control contract immediately before
	// the current user message, after the recalled memory and older turns, so
	// it is the newest system instruction and is followed by the actual prompt.
	insertAt := len(conversation)
	for index := len(conversation) - 1; index >= 0; index-- {
		if conversation[index].Role == "user" {
			insertAt = index
			break
		}
	}
	messages = append(messages, conversation[:insertAt]...)
	messages = append(messages, domain.ModelMessage{Role: "system", Content: guidance})
	messages = append(messages, conversation[insertAt:]...)
	return modelHistory{Messages: messages, MemoryBlock: memoryBlock, Summary: summary}, nil
}

// Run executes the prepared generation: start event, memory recall, history
// budgeting, model streaming with delta events, terminal message formatting,
// persistence and the asynchronous memory write and context compaction.
// A model or emit failure is persisted as a failed turn and returns a nil
// error; only a failing FinishGeneration returns an error.
func (p *PreparedGeneration) Run(emit func(domain.ChatEvent) error) ([]domain.Message, error) {
	if emit == nil {
		emit = func(domain.ChatEvent) error { return nil }
	}
	if !p.started.CompareAndSwap(false, true) {
		return nil, errors.New("chat: generation already started")
	}
	defer p.g.releaseActive(p)
	defer p.entry.cancel(nil)

	g := p.g
	runStarted := time.Now()
	runStartedAt := formatUTC(runStarted)

	var trace *diagnostics.TurnJournal
	if g.diagnostics != nil {
		trace = g.diagnostics.BeginTurn(p.entry.id, p.sessionID)
	}
	modelInfo := p.diagnosticContext.Model
	if modelInfo.Mode == "" && modelInfo.Name == "" {
		mode := "unknown"
		if p.modelName == "mock" {
			mode = "mock"
		}
		modelInfo = domain.DiagnosticModelInfo{Mode: mode, Name: p.modelName}
	}
	safeAppend(trace, "turn_started", diagnostics.Fields{
		"startedAt":          runStartedAt,
		"requestId":          nullableString(p.diagnosticContext.RequestID),
		"model":              modelInfo,
		"voice":              p.voice,
		"memoryEnabled":      g.memoryEnabled(),
		"userMessageId":      p.user.ID,
		"assistantMessageId": p.assistant.ID,
		"userChars":          utf16Len(p.user.Content),
	})
	startedFields := diagnostics.Fields{
		"generationId": p.entry.id,
		"sessionId":    p.sessionID,
		"model":        modelInfo,
		"voice":        p.voice,
	}
	if p.diagnosticContext.RequestID != "" {
		startedFields["requestId"] = p.diagnosticContext.RequestID
	}
	g.logInfo("generation.started", startedFields)

	status := domain.MessageStatusComplete
	var failure error
	var budget *contextwin.Budget
	var history []domain.ModelMessage
	memoryBlock := ""
	var summaryUsed *domain.ContextSummary
	messagesBeforeFit := 0
	estimatedBeforeFit := 0
	memoryContext := ""
	memoryRecall := diagnostics.Fields{
		"status":         "disabled",
		"durationMs":     0.0,
		"returnedChars":  0,
		"returnedTokens": 0,
	}
	upstreamAttempts := make([]domain.ModelAttemptObservation, 0)
	var attemptsMu sync.Mutex
	chunkCount := 0
	var firstTokenDurationMs *float64
	var modelDurationMs *float64
	var modelStarted time.Time
	modelStartedSet := false
	assistant := p.assistant
	directiveExtractor := &voiceDirectiveExtractor{}
	replyMode := "text"
	voiceResponsesAllowed := true
	if extensions := p.extensions; extensions != nil {
		voiceResponsesAllowed = extensions.SupportsMessageType(string(domain.MessageTypeVoiceMessage))
	}
	if p.messageType == domain.MessageTypeVoiceMessage || p.messageType == domain.MessageTypeVoiceCall {
		replyMode = "voice"
	}
	replyModeSent := false
	replyTone := ""
	pendingCallEvents := g.pendingCallEvents(p.sessionID)

	failure = func() error {
		startUser := p.user
		startAssistant := p.assistant
		if err := emit(domain.ChatEvent{Type: "start", User: &startUser, Assistant: &startAssistant}); err != nil {
			return err
		}
		if g.memoryEnabled() {
			recallStarted := time.Now()
			result, recallErr := g.memory.RecallDetailed(p.ctx, p.sessionID, p.memoryQuery)
			if recallErr == nil {
				if ctxErr := p.ctx.Err(); ctxErr != nil {
					recallErr = contextError(p.ctx)
				}
			}
			if recallErr != nil {
				recallStatus := "failed"
				if p.ctx.Err() != nil {
					recallStatus = "aborted"
				}
				memoryRecall = diagnostics.Fields{
					"status":         recallStatus,
					"durationMs":     elapsedMs(recallStarted),
					"returnedChars":  0,
					"returnedTokens": 0,
					"error":          recallErr,
				}
				if p.ctx.Err() != nil {
					return recallErr
				}
				// Memory is an enhancement; recall failures must not fail the turn.
			} else {
				memoryContext = result.Text
				memoryRecall = diagnostics.Fields{
					"status":            string(result.Status),
					"durationMs":        result.DurationMs,
					"returnedChars":     utf16Len(result.Text),
					"returnedTokens":    contextwin.EstimateTokens(result.Text),
					"serviceTruncation": serviceTruncation(result.Text),
				}
				if result.HTTPStatus != nil {
					memoryRecall["httpStatus"] = *result.HTTPStatus
				}
				if result.Error != nil {
					memoryRecall["error"] = result.Error
				}
			}
			recallFields := diagnostics.Fields{
				"generationId":  p.entry.id,
				"sessionId":     p.sessionID,
				"status":        memoryRecall["status"],
				"durationMs":    memoryRecall["durationMs"],
				"returnedChars": memoryRecall["returnedChars"],
			}
			if value, ok := memoryRecall["httpStatus"]; ok {
				recallFields["httpStatus"] = value
			}
			if value, ok := memoryRecall["error"]; ok {
				recallFields["error"] = value
			}
			if memoryRecall["status"] == "failed" {
				g.logWarn("memory.recall", recallFields)
			} else {
				g.logInfo("memory.recall", recallFields)
			}
		}

		settings, err := g.store.GetSessionSettings(p.sessionID)
		if err != nil {
			return fmt.Errorf("chat: load session settings: %w", err)
		}
		derived := contextwin.DeriveBudget(settings.ContextWindowTokens)
		budget = &derived
		built, err := g.buildModelHistoryWithRuntime(p.sessionID, p.messageType, memoryContext, derived, p.extensions)
		if err != nil {
			return err
		}
		history = contextwin.FitHistoryToBudget(built.Messages, derived.InputHardLimitTokens)
		for _, event := range callEventMessages(pendingCallEvents) {
			history = append(history, event)
		}
		memoryBlock = built.MemoryBlock
		summaryUsed = built.Summary
		messagesBeforeFit = len(built.Messages)
		estimatedBeforeFit = contextwin.EstimateMessagesTokens(built.Messages)

		if p.model == nil {
			return errors.New("chat: model stream is nil")
		}
		observed := p.model.Observe(func(event domain.ModelAttemptObservation) {
			attemptsMu.Lock()
			upstreamAttempts = append(upstreamAttempts, event)
			attemptsMu.Unlock()
			fields := attemptObservationFields(event, p.entry.id, p.sessionID)
			if event.Error != nil || (event.OK != nil && !*event.OK) {
				g.logWarn("model.upstream_attempt", fields)
			} else {
				g.logInfo("model.upstream_attempt", fields)
			}
		})
		if observed == nil {
			return errors.New("chat: model stream did not provide an observable stream")
		}
		modelStarted = time.Now()
		modelStartedSet = true
		var emitErr error
		emitReplyMode := func() error {
			if replyModeSent {
				return nil
			}
			replyModeSent = true
			mode := replyMode
			return emit(domain.ChatEvent{Type: "replyMode", Mode: &mode})
		}
		emitTone := func(tone string) error {
			if tone == "" || replyMode != "voice" {
				return nil
			}
			replyTone = tone
			instruction := tone
			return emit(domain.ChatEvent{Type: "tone", Instruction: &instruction})
		}
		emitDelta := func(out string) error {
			if out == "" {
				return nil
			}
			if err := emitReplyMode(); err != nil {
				return err
			}
			assistant.Content += out
			delta := out
			return emit(domain.ChatEvent{Type: "delta", Text: &delta})
		}
		// Legacy directive parsing remains the path for live calls and as a
		// fallback when an upstream ignores the JSON envelope.
		processLegacy := func(text string) error {
			result := directiveExtractor.Push(text)
			if result.ReplyMode != "" && p.messageType != domain.MessageTypeVoiceCall && !replyModeSent {
				replyMode = result.ReplyMode
				if replyMode == "voice" && !voiceResponsesAllowed {
					replyMode = "text"
				}
			}
			// A tone-only leading directive still signals a spoken reply.
			if result.Tone != "" && result.ReplyMode == "" && p.messageType != domain.MessageTypeVoiceCall && !replyModeSent {
				replyMode = "voice"
				if !voiceResponsesAllowed {
					replyMode = "text"
				}
			}
			if result.ReplyMode != "" && !replyModeSent {
				if err := emitReplyMode(); err != nil {
					return err
				}
			}
			if result.Tone != "" {
				if err := emitReplyMode(); err != nil {
					return err
				}
				if err := emitTone(result.Tone); err != nil {
					return err
				}
			}
			if result.Text == "" {
				return nil
			}
			return emitDelta(result.Text)
		}
		// Every chat type starts with a JSON control object, including live
		// calls (whose mode is forced to voice). The human-facing body follows
		// it and streams immediately, preserving low-latency live speech.
		// Legacy 【回复：…】/【语气：…】 tags remain only as a fallback for
		// upstream text that does not start with a JSON object.
		replyCapture := "undecided"
		var replyBuffer strings.Builder
		replyBodyPending := true
		emitReplyBody := func(out string) error {
			if out == "" {
				return nil
			}
			if replyBodyPending {
				out = strings.TrimLeftFunc(out, unicode.IsSpace)
				if out == "" {
					return nil
				}
				replyBodyPending = false
			}
			return emitDelta(out)
		}
		processModelText := func(text string) error {
			if emitErr != nil {
				return emitErr
			}
			if err := p.ctx.Err(); err != nil {
				return contextError(p.ctx)
			}
			if firstTokenDurationMs == nil {
				duration := elapsedMs(modelStarted)
				firstTokenDurationMs = &duration
			}
			chunkCount++
			if replyCapture == "body" {
				if err := emitReplyBody(text); err != nil {
					emitErr = err
					return err
				}
				return nil
			}
			if replyCapture == "legacy" {
				if err := processLegacy(text); err != nil {
					emitErr = err
					return err
				}
				return nil
			}
			replyBuffer.WriteString(text)
			trimmed := strings.TrimLeftFunc(replyBuffer.String(), unicode.IsSpace)
			if trimmed == "" {
				return nil
			}
			if replyCapture == "undecided" {
				if trimmed[0] != '{' {
					raw := replyBuffer.String()
					replyBuffer.Reset()
					replyCapture = "legacy"
					if err := processLegacy(raw); err != nil {
						emitErr = err
						return err
					}
					return nil
				}
				replyCapture = "header"
			}
			end := findStructuredReplyHeaderEnd(replyBuffer.String())
			if end < 0 {
				return nil
			}
			raw := replyBuffer.String()
			replyBuffer.Reset()
			parsed, ok := parseStructuredReply(raw[:end+1])
			if !ok {
				replyCapture = "legacy"
				if err := processLegacy(raw); err != nil {
					emitErr = err
					return err
				}
				return nil
			}
			replyMode = parsed.Mode
			if replyMode == "voice" && !voiceResponsesAllowed {
				replyMode = "text"
			}
			if p.messageType == domain.MessageTypeVoiceCall {
				replyMode = "voice"
			}
			if err := emitReplyMode(); err != nil {
				emitErr = err
				return err
			}
			if err := emitTone(parsed.Tone); err != nil {
				emitErr = err
				return err
			}
			replyCapture = "body"
			if parsed.Reply != "" {
				if err := emitReplyBody(parsed.Reply); err != nil {
					emitErr = err
					return err
				}
			}
			if rest := raw[end+1:]; rest != "" {
				if err := emitReplyBody(rest); err != nil {
					emitErr = err
					return err
				}
			}
			return nil
		}
		// flushReplyCapture delivers text the capture is still holding. Every
		// stream exit path runs it - normal end, model error, stop, client
		// disconnect and shutdown - because text the model already produced must
		// reach the message: a failed or cancelled turn that drops it hides what
		// the user already saw.
		flushReplyCapture := func() error {
			if replyBuffer.Len() > 0 {
				held := replyBuffer.String()
				replyBuffer.Reset()
				// A stream can stop inside the leading JSON control object. A
				// truncated object can never be a valid envelope, so the held text is
				// delivered as plain reply content instead of being dropped: it is the
				// only output this turn has. Legacy directive tags are still peeled by
				// the extractor below.
				replyCapture = "legacy"
				if err := processLegacy(held); err != nil {
					return err
				}
			}
			if tail := directiveExtractor.Flush(); tail != "" {
				return emitDelta(tail)
			}
			return nil
		}
		var streamErr error
		usedToolLoop := false
		if extensions := p.extensions; extensions != nil {
			if activeTools := extensions.Tools(); len(activeTools) > 0 {
				if toolStream, ok := observed.(domain.ToolModelStream); ok {
					usedToolLoop = true
					toolScope := plugin.ToolCallContext{CharacterID: p.characterID, SessionID: p.sessionID, MessageID: p.user.ID, SpeakerID: p.user.SpeakerID}
					streamErr = g.streamWithTools(p.ctx, toolStream, extensions, history, activeTools, toolScope, processModelText)
				}
			}
		}
		if !usedToolLoop {
			streamErr = observed.Stream(p.ctx, history, processModelText)
		}
		// Flush before reporting an error so an interrupted reply keeps its text.
		if flushErr := flushReplyCapture(); flushErr != nil && emitErr == nil {
			emitErr = flushErr
		}
		if emitErr != nil {
			return emitErr
		}
		if streamErr != nil {
			return streamErr
		}
		if len(pendingCallEvents) > 0 {
			g.clearCallEvents(p.sessionID)
		}
		duration := elapsedMs(modelStarted)
		modelDurationMs = &duration
		return nil
	}()
	if failure != nil {
		status = domain.MessageStatusFailed
	}
	if modelStartedSet && modelDurationMs == nil {
		duration := elapsedMs(modelStarted)
		modelDurationMs = &duration
	}
	if p.ctx.Err() != nil {
		if errors.Is(context.Cause(p.ctx), errCauseStop) {
			status = domain.MessageStatusStopped
		} else {
			status = domain.MessageStatusFailed
		}
	}
	var stopReason any
	if p.ctx.Err() != nil {
		stopReason = contextError(p.ctx).Error()
	}

	finished := assistant
	finished.Status = status
	messages := []domain.Message{finished}
	if status == domain.MessageStatusComplete {
		// Keep the model's own punctuation and line breaks. The only text
		// transformation is the explicit top-level || bubble separator.
		segments := replyfmt.SplitReplySegments(assistant.Content)
		if replyMode == "voice" {
			// A spoken reply renders one voice message per turn; the normalized
			// text stays in content for model history and the expandable transcript.
			voiceMessage := finished
			voiceMessage.Content = strings.Join(segments, "\n")
			messages = []domain.Message{voiceMessage}
		} else if len(segments) > 0 {
			messages = make([]domain.Message, 0, len(segments))
			for index, content := range segments {
				message := finished
				if index > 0 {
					message.ID = newUUID()
				}
				message.Content = content
				messages = append(messages, message)
			}
		} else {
			empty := finished
			empty.Content = ""
			messages = []domain.Message{empty}
		}
	}
	assistantParts := make([]string, 0, len(messages))
	assistantMessageIDs := make([]string, 0, len(messages))
	storedChars := 0
	for _, message := range messages {
		if message.Content != "" {
			assistantParts = append(assistantParts, message.Content)
		}
		assistantMessageIDs = append(assistantMessageIDs, message.ID)
		storedChars += utf16Len(message.Content)
	}
	assistantText := strings.Join(assistantParts, "\n")

	memoryWrite := diagnostics.Fields{"status": "disabled"}
	switch {
	case status != domain.MessageStatusComplete:
		memoryWrite = diagnostics.Fields{"status": "skipped", "reason": "generation-not-complete"}
	case !g.memoryEnabled():
		memoryWrite = diagnostics.Fields{"status": "disabled"}
	case assistantText == "":
		memoryWrite = diagnostics.Fields{"status": "skipped", "reason": "empty-assistant-text"}
	default:
		memoryWrite = diagnostics.Fields{"status": "pending"}
	}

	writeSnapshot := func(persisted bool, persistenceError error) {
		completedAt := time.Now()
		var snapshotError any
		if persistenceError != nil {
			snapshotError = persistenceError
		} else if status != domain.MessageStatusStopped && failure != nil {
			snapshotError = failure
		}
		recall := cloneFields(memoryRecall)
		if memoryContext != "" {
			recall["returnedBlock"] = memoryContext
		} else {
			recall["returnedBlock"] = nil
		}
		var injection any
		if budget != nil {
			injection = diagnostics.Fields{
				"budgetTokens":    budget.MemoryRecallTokens,
				"returnedChars":   utf16Len(memoryContext),
				"returnedTokens":  contextwin.EstimateTokens(memoryContext),
				"clippedByClient": memoryContext != "" && memoryBlock != memoryContext,
				"injectedChars":   utf16Len(memoryBlock),
				"injectedTokens":  injectedTokens(memoryBlock),
				"injectedBlock":   nullableNonEmpty(memoryBlock),
			}
		}
		memoryFields := diagnostics.Fields{
			"enabled":   g.memoryEnabled(),
			"query":     p.memoryQuery,
			"scopeTag":  memory.MemorySessionTag(p.sessionID),
			"recall":    recall,
			"injection": injection,
		}
		var contextFields any
		if budget != nil && history != nil {
			var summaryApplied any
			var summaryBoundary any
			if summaryUsed != nil {
				summaryApplied = diagnostics.Fields{
					"summarizedThrough": summaryUsed.SummarizedThrough,
					"summaryTokens":     summaryUsed.SummaryTokens,
					"sourceModel":       summaryUsed.SourceModel,
					"promptVersion":     summaryUsed.PromptVersion,
					"updatedAt":         summaryUsed.UpdatedAt,
					"chars":             utf16Len(summaryUsed.Summary),
				}
				summaryBoundary = summaryUsed.SummarizedThrough
			}
			systemCount, userCount, assistantCount := 0, 0, 0
			for _, message := range history {
				switch message.Role {
				case "system":
					systemCount++
				case "user":
					userCount++
				case "assistant":
					assistantCount++
				}
			}
			contextFields = diagnostics.Fields{
				"windowTokens":             budget.WindowTokens,
				"budget":                   budgetFields(*budget),
				"summaryApplied":           summaryApplied,
				"summaryBoundary":          summaryBoundary,
				"estimatedTokensBeforeFit": estimatedBeforeFit,
				"estimatedTokensSent":      contextwin.EstimateMessagesTokens(history),
				"inputHardLimitTokens":     budget.InputHardLimitTokens,
				"droppedByEmergencyFit":    messagesBeforeFit - len(history),
				"messageCounts": diagnostics.Fields{
					"total":     len(history),
					"system":    systemCount,
					"user":      userCount,
					"assistant": assistantCount,
				},
			}
		}
		var requestFields any
		if history != nil {
			requestFields = diagnostics.Fields{"messages": history}
		}
		var firstToken any
		if firstTokenDurationMs != nil {
			firstToken = *firstTokenDurationMs
		}
		var modelDuration any
		if modelDurationMs != nil {
			modelDuration = *modelDurationMs
		}
		attempts := make([]diagnostics.Fields, 0)
		attemptsMu.Lock()
		for _, attempt := range upstreamAttempts {
			attempts = append(attempts, attemptSnapshot(attempt))
		}
		attemptsMu.Unlock()
		outputFields := diagnostics.Fields{
			"chunkCount":           chunkCount,
			"rawChars":             utf16Len(assistant.Content),
			"storedChars":          storedChars,
			"firstTokenDurationMs": firstToken,
			"modelDurationMs":      modelDuration,
			"assistantMessageIds":  assistantMessageIDs,
			"replyMode":            replyMode,
			"replyTone":            nullableNonEmpty(replyTone),
		}
		safeAppend(trace, "turn_snapshot", diagnostics.Fields{
			"startedAt":   runStartedAt,
			"completedAt": formatUTC(completedAt),
			"durationMs":  elapsedMs(runStarted),
			"requestId":   nullableString(p.diagnosticContext.RequestID),
			"model":       modelInfo,
			"voice":       p.voice,
			"status":      string(status),
			"stopReason":  stopReason,
			"persisted":   persisted,
			"error":       snapshotError,
			"memory":      memoryFields,
			"context":     contextFields,
			"request":     requestFields,
			"upstream":    diagnostics.Fields{"attempts": attempts},
			"output":      outputFields,
			"memoryWrite": memoryWrite,
		})
		finishFields := diagnostics.Fields{
			"generationId":         p.entry.id,
			"sessionId":            p.sessionID,
			"status":               string(status),
			"persisted":            persisted,
			"durationMs":           elapsedMs(runStarted),
			"model":                modelInfo,
			"voice":                p.voice,
			"chunkCount":           chunkCount,
			"firstTokenDurationMs": firstToken,
			"memoryRecallStatus":   memoryRecall["status"],
			"memoryInjected":       memoryBlock != "",
		}
		if p.diagnosticContext.RequestID != "" {
			finishFields["requestId"] = p.diagnosticContext.RequestID
		}
		if failure != nil && status != domain.MessageStatusStopped {
			finishFields["error"] = failure
		}
		if persistenceError != nil {
			finishFields["persistenceError"] = persistenceError
		}
		if !persisted || status == domain.MessageStatusFailed {
			g.logError("generation.finished", finishFields)
		} else if status == domain.MessageStatusStopped {
			g.logWarn("generation.finished", finishFields)
		} else {
			g.logInfo("generation.finished", finishFields)
		}
	}

	if err := g.store.FinishGeneration(p.sessionID, messages); err != nil {
		writeSnapshot(false, err)
		return messages, fmt.Errorf("chat: finish generation: %w", err)
	}
	writeSnapshot(true, nil)

	if status == domain.MessageStatusComplete && g.memoryEnabled() && assistantText != "" {
		writeStarted := time.Now()
		turn := domain.RememberedTurn{
			SessionID:           p.sessionID,
			CreatedAt:           p.user.CreatedAt,
			UserMessageID:       p.user.ID,
			AssistantMessageIDs: assistantMessageIDs,
			UserText:            memoryUserText(p.user),
			AssistantText:       assistantText,
		}
		service := g.memory
		g.startMemoryReport(trace, p.entry.id, p.sessionID, writeStarted, func() (domain.MemoryWriteResult, error) {
			return service.RememberDetailed(turn)
		})
	}

	// Background compaction never blocks the reply; its events are appended to
	// this turn's journal until the compactor drains or shuts down.
	go func() {
		defer func() { _ = recover() }()
		traceOption := &domain.ContextCompactionTrace{
			GenerationID: p.entry.id,
			OnEvent: func(event domain.ContextCompactionEvent) {
				if event.GenerationID == "" {
					event.GenerationID = p.entry.id
				}
				if event.SessionID == "" {
					event.SessionID = p.sessionID
				}
				g.observeCompaction(trace, event)
			},
		}
		_, _ = g.compactor.CompactIfNeeded(context.Background(), p.sessionID, p.model, p.modelName, traceOption)
	}()
	return messages, nil
}

// startMemoryReport runs one memory write asynchronously, appends its receipt
// to the turn journal and logs it. g.reports makes Shutdown wait for it.
func (g *Generations) startMemoryReport(trace *diagnostics.TurnJournal, generationID, sessionID string, writeStarted time.Time, remember func() (domain.MemoryWriteResult, error)) {
	g.reports.Add(1)
	go func() {
		defer g.reports.Done()
		result := runMemoryWrite(writeStarted, remember)
		fields := memoryWriteFields(generationID, sessionID, result)
		safeAppend(trace, "memory_write", fields)
		if result.OK {
			g.logInfo("memory.write", fields)
		} else {
			g.logWarn("memory.write", fields)
		}
	}()
}

// runMemoryWrite converts a returned error or a panic into the failed write
// result the TS flow produces in its catch branches.
func runMemoryWrite(writeStarted time.Time, remember func() (domain.MemoryWriteResult, error)) (result domain.MemoryWriteResult) {
	defer func() {
		if recovered := recover(); recovered != nil {
			result = failedMemoryWrite(writeStarted, fmt.Errorf("chat: memory write panicked: %v", recovered))
		}
	}()
	written, err := remember()
	if err != nil {
		return failedMemoryWrite(writeStarted, err)
	}
	return written
}

func failedMemoryWrite(writeStarted time.Time, err error) domain.MemoryWriteResult {
	return domain.MemoryWriteResult{OK: false, Status: "failed", DurationMs: elapsedMs(writeStarted), Error: err}
}

// memoryWriteFields mirrors { generationId, sessionId, ...result } from
// src/generations.ts; undefined optional fields are omitted.
func memoryWriteFields(generationID, sessionID string, result domain.MemoryWriteResult) diagnostics.Fields {
	fields := diagnostics.Fields{
		"generationId": generationID,
		"sessionId":    sessionID,
		"ok":           result.OK,
		"status":       result.Status,
		"durationMs":   result.DurationMs,
	}
	if result.HTTPStatus != nil {
		fields["httpStatus"] = *result.HTTPStatus
	}
	if result.ContentHash != "" {
		fields["contentHash"] = result.ContentHash
	}
	if result.Error != nil {
		fields["error"] = result.Error
	}
	return fields
}
