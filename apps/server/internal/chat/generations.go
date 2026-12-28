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
	store          domain.GenerationStore
	audio          domain.VoiceAudioStorage
	memory         domain.MemoryService
	compactor      *contextwin.Compactor
	speakers       domain.SpeakerDirectory
	promptSettings *promptsettings.Store
	diagnostics    *diagnostics.Diagnostics
	extensions     atomic.Pointer[pluginResolverBox]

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
	voiceReply        bool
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

// Prepare checks generation state, learns speaker names, stores optional
// voice or image attachments and persists the streaming user/assistant pair.
// The returned generation is registered as the session's active generation;
// the caller must run it exactly once.
func (g *Generations) Prepare(sessionID string, req domain.GenerationRequest, model domain.ModelStream, modelName string, diagnosticContext domain.GenerationDiagnosticContext) (*PreparedGeneration, error) {
	prompt := trimJSSpace(req.Content)
	if prompt == "" && len(req.Images) == 0 {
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
	if len(req.Images) > 0 && (voice || req.AudioBase64 != "" || req.CallID != "" || req.SpeakerID != "" || req.SpeakerName != "") {
		return nil, domain.NewRequestError(http.StatusBadRequest, "Images cannot be combined with voice messages")
	}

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
			previousUser = histpkg.UserText(session.Messages[index].Content, len(session.Messages[index].Images))
			break
		}
	}
	queryParts := make([]string, 0, 2)
	if previousUser != "" {
		queryParts = append(queryParts, previousUser)
	}
	queryParts = append(queryParts, histpkg.UserText(prompt, len(req.Images)))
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
	user, assistant, err := g.store.StartGeneration(sessionID, req.GenerationID, prompt, audio, req.SpeakerID, resolvedSpeakerName, req.CallID, req.Images...)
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
		voiceReply:        req.VoiceReply,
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
// the summary boundary. The per-turn message-type guidance (which names the
// voice_send_message tool when voice bubbles are available) is placed right
// before the current user message so it stays salient even in a long history.
func (g *Generations) buildModelHistory(sessionID string, messageType domain.MessageType, memoryContext string, budget contextwin.Budget) (modelHistory, error) {
	characterID := ""
	if session, err := g.store.GetSessionWithPositions(sessionID); err == nil && session != nil {
		characterID = session.Session.CharacterID
	}
	return g.buildModelHistoryWithRuntime(sessionID, messageType, memoryContext, budget, g.runtimeForCharacter(characterID), false)
}

func (g *Generations) buildModelHistoryWithRuntime(sessionID string, messageType domain.MessageType, memoryContext string, budget contextwin.Budget, runtimeRegistry *plugin.Registry, forceVoiceReply bool, modelNames ...string) (modelHistory, error) {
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
	stableGuidance := ""
	guidance := ""
	if extensions := runtimeRegistry; extensions != nil {
		trigger := "chat"
		if messageType == "" {
			trigger = "incoming_call"
		}
		modelName := ""
		if len(modelNames) > 0 {
			modelName = modelNames[0]
		}
		sections := extensions.PromptSections(plugin.PromptRequest{SessionID: sessionID, Trigger: trigger, MessageType: string(messageType), ModelName: modelName, VoiceReply: forceVoiceReply})
		// 稳定段落（人设、工具说明、技能清单）放在历史之前，才能进 upstream 的
		// 前缀缓存；每轮都变的段落仍紧贴当前消息。
		stableParts := make([]string, 0, len(sections))
		parts := make([]string, 0, len(sections))
		for _, section := range sections {
			text := strings.TrimSpace(section.Text)
			if text == "" {
				continue
			}
			if section.Stable {
				stableParts = append(stableParts, text)
				continue
			}
			parts = append(parts, text)
		}
		stableGuidance = strings.Join(stableParts, "\n\n")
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
		replaceBubble := func(text string) string {
			return strings.Replace(text, defaultBubble, bubblePrompt, 1)
		}
		if strings.Contains(stableGuidance, defaultBubble) {
			stableGuidance = strings.TrimSpace(replaceBubble(stableGuidance))
		}
		if strings.Contains(guidance, defaultBubble) {
			guidance = strings.Replace(guidance, defaultBubble, bubblePrompt, 1)
		} else if bubblePrompt != "" && (messageType == domain.MessageTypeText || messageType == domain.MessageTypeVoiceMessage) {
			// Text-only fallback (voice plugin disabled) has no default bubble
			// paragraph, but a user-edited rule still applies to text replies.
			guidance = strings.TrimSpace(guidance + "\n\n" + bubblePrompt)
		}
		guidance = strings.TrimSpace(guidance)
	}
	// 稳定段落紧跟人格块、位于历史之前：内容不变的 prefix 才能被 upstream 缓存
	// 复用（命中价约为未命中的 1/50），每轮只重算其后的历史尾部与动态段落。
	if stableGuidance != "" {
		messages = append(messages, domain.ModelMessage{Role: "system", Content: stableGuidance})
	}
	// 记忆召回每轮都会变，所以它不能坐在 system 的第 2 条上：上游按 prompt 前缀
	// 做缓存（同一份 30k prompt 命中缓存约 2.9s、完全未命中约 3.6s），一条每轮都
	// 变的 system 消息紧跟人格块，会把后面所有内容的前缀缓存一起作废。这里先只算
	// 出记忆文本、不 append，等固定的「人格 + 摘要 + 历史」拼好之后再插进去；顺序
	// 仍保证召回内容紧贴当前问题，只是移位到 guidance 之前。
	memoryBlock := ""
	if memoryContext != "" {
		clipped := contextwin.ClipToTokenBudget(memoryContext, budget.MemoryRecallTokens)
		if clipped != "" && clipped != "…" {
			memoryBlock = clipped
		}
	}
	// 摘要块原地不动：它只在后台压缩时变化，不是每轮都会动的缓存杀手。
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
	buildConversation := histpkg.BuildConversationHistoryWithMetadata
	if messageType == domain.MessageTypeText {
		buildConversation = histpkg.BuildTextChatHistory
	}
	conversation := buildConversation(recent, "\n", time.Local, speakers)
	// appendMemoryBlock 只在历史之后追加召回内容：guidance 必须仍是紧贴当前用户
	// 消息的那条 system 指令，所以记忆只能排在它前面；放在历史之后则是为了把每轮
	// 都会变的内容挡在「稳定前缀」外面，让 upstream 的前缀缓存继续命中。
	appendMemoryBlock := func() {
		if memoryBlock != "" {
			messages = append(messages, domain.ModelMessage{Role: "system", Content: memoryBlock})
		}
	}
	// 时间锚点替代了历史里的逐条发送时间：一条约 20 字，每轮都会变，
	// 所以和记忆一样排在稳定前缀之后，前缀缓存照常命中。
	previousUserAt := time.Time{}
	userSeen := 0
	for index := len(recent) - 1; index >= 0; index-- {
		if recent[index].Role != "user" {
			continue
		}
		userSeen++
		if userSeen == 2 {
			if parsed, parseErr := time.Parse(time.RFC3339Nano, recent[index].CreatedAt); parseErr == nil {
				previousUserAt = parsed
			}
			break
		}
	}
	timeAnchor := histpkg.FormatTimeAnchor(time.Now(), previousUserAt)
	appendTimeAnchor := func() {
		if timeAnchor != "" {
			messages = append(messages, domain.ModelMessage{Role: "system", Content: timeAnchor})
		}
	}
	if guidance == "" {
		// 没有本轮指引时（例如插件没给提示、消息类型也不是文字消息/语音条），召回
		// 内容仍是这一轮最新的 system 输入，接在对话之后即可。
		messages = append(messages, conversation...)
		appendMemoryBlock()
		appendTimeAnchor()
		return modelHistory{Messages: messages, MemoryBlock: memoryBlock, Summary: summary}, nil
	}
	// Real upstream models drifted from formatting rules placed near the top of
	// a long history. Put this turn's guidance immediately before the current
	// user message, after the recalled memory and older turns, so it is the
	// newest system instruction and is followed by the actual prompt.
	insertAt := len(conversation)
	for index := len(conversation) - 1; index >= 0; index-- {
		if conversation[index].Role == "user" {
			insertAt = index
			break
		}
	}
	messages = append(messages, conversation[:insertAt]...)
	appendMemoryBlock()
	appendTimeAnchor()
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
	// usageReport 是上游自己报回来的真实 token 用量（流末尾的那一帧 usage）。
	// 没有 provider 支持时 Rounds 为 0，快照里就只剩本地估算值。
	var usageReport domain.ModelUsageReport
	assistant := p.assistant
	directiveExtractor := &voiceDirectiveExtractor{}
	replyMode := "text"
	// replyModeSource 记录本轮回复形态是谁定的，快照里据此区分工具、正文 JSON 头、
	// 遗留标签和消息类型默认值，排查「这一轮为什么是语音」时不用再猜。
	replyModeSource := "default"
	voiceResponsesAllowed := true
	if extensions := p.extensions; extensions != nil {
		voiceResponsesAllowed = extensions.SupportsMessageType(string(domain.MessageTypeVoiceMessage))
	}
	forceVoiceReply := p.voiceReply && voiceResponsesAllowed && p.messageType != domain.MessageTypeVoiceCall
	if p.messageType == domain.MessageTypeVoiceMessage || p.messageType == domain.MessageTypeVoiceCall {
		replyMode = "voice"
		replyModeSource = "message-type"
	}
	replyModeSent := false
	replyTone := ""
	// 工具式形态选择：voice_send_message 这类工具在工具执行阶段把「这一轮改用语音条
	// 回复」写进 replyHint，宿主在正文第一包 delta 之前读一次并转成 replyMode/tone
	// 事件。提示词因此不必再要求模型手写 JSON 控制头，正文直接从第一句话开始。
	replyHint := plugin.NewReplyHint()
	hintApplied := false
	hintLate := false
	hintTone := ""
	toolCalls := &toolTurn{}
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
		built, err := g.buildModelHistoryWithRuntime(p.sessionID, p.messageType, memoryContext, derived, p.extensions, forceVoiceReply, p.modelName)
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
		// applyReplyHint 把工具在执行阶段表态的回复形态落到本轮状态。工具优先于正文里
		// 的 JSON 头与遗留标签，所以每一处文字来源的形态判断都要先问过它。
		applyReplyHint := func() {
			if hintApplied {
				return
			}
			state := replyHint.State()
			if !state.Decided {
				return
			}
			hintApplied = true
			if replyModeSent {
				// 正文已经按文字推给前端了：前端在第一个 delta 之前就按当时收到的
				// replyMode 决定了要隐藏哪些气泡、要不要开朗读流，这时再改形态会让
				// 界面和最终保存结果对不上。只记诊断，不改形态。
				hintLate = true
				return
			}
			replyMode = state.Mode
			replyModeSource = "tool"
			if replyMode == "voice" && !voiceResponsesAllowed {
				// 人物关掉了语音条消息类型：与 JSON 头路径一致地退回文字。
				replyMode = "text"
			}
			if p.messageType == domain.MessageTypeVoiceCall {
				// 实时通话永远朗读，工具不能把它改成文字。
				replyMode = "voice"
				replyModeSource = "voice-call"
			}
			if replyMode == "voice" || forceVoiceReply {
				hintTone = state.Tone
			}
		}
		emitTone := func(tone string) error {
			if tone == "" || replyMode != "voice" {
				return nil
			}
			replyTone = tone
			instruction := tone
			return emit(domain.ChatEvent{Type: "tone", Instruction: &instruction})
		}
		emitReplyMode := func() error {
			// 顺序是硬约束：前端要靠 replyMode 在第一个 delta 之前设好 hiddenReplyIds
			// 并开朗读流，晚一步就会先闪一段文字气泡。工具给的语气紧跟其后，同样在
			// 第一个 delta 之前。
			applyReplyHint()
			if replyModeSent {
				return nil
			}
			// 输入仍是原来的文本或语音条。各类模型提示在这里汇合，
			// 在首个 delta 前统一确定播报形态，收尾也据此合并多段回复。
			if forceVoiceReply {
				replyMode = "voice"
				replyModeSource = "request"
			}
			replyModeSent = true
			mode := replyMode
			if err := emit(domain.ChatEvent{Type: "replyMode", Mode: &mode}); err != nil {
				return err
			}
			if hintTone != "" {
				tone := hintTone
				hintTone = ""
				return emitTone(tone)
			}
			return nil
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
			// 工具一旦表过态，正文里的遗留标签就只当普通文字处理：标签不能覆盖工具。
			if result.ReplyMode != "" && p.messageType != domain.MessageTypeVoiceCall && !replyModeSent && !replyHint.Decided() {
				replyMode = result.ReplyMode
				replyModeSource = "legacy"
				if replyMode == "voice" && !voiceResponsesAllowed {
					replyMode = "text"
				}
			}
			// A tone-only leading directive still signals a spoken reply.
			if result.Tone != "" && result.ReplyMode == "" && p.messageType != domain.MessageTypeVoiceCall && !replyModeSent && !replyHint.Decided() {
				replyMode = "voice"
				replyModeSource = "legacy"
				if !voiceResponsesAllowed {
					replyMode = "text"
				}
			}
			if result.ReplyMode != "" && !replyModeSent {
				if err := emitReplyMode(); err != nil {
					return err
				}
			}
			if result.Tone != "" && !replyHint.Decided() {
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
			// 工具可能在上一个 round 里改过形态：先落地，后面的形态判断和
			// emitReplyMode 都会拿到同一个结论。
			applyReplyHint()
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
			// 模型可能还在写 JSON 控制头（兼容旧提示词，或它自己觉得这样更稳）。
			// 只要本轮某次工具调用已经定了形态，控制头就只是一段可忽略的残留。
			if !replyHint.Decided() {
				replyMode = parsed.Mode
				replyModeSource = "json-header"
				if replyMode == "voice" && !voiceResponsesAllowed {
					replyMode = "text"
				}
				if p.messageType == domain.MessageTypeVoiceCall {
					replyMode = "voice"
					replyModeSource = "voice-call"
				}
			}
			if err := emitReplyMode(); err != nil {
				emitErr = err
				return err
			}
			if !replyHint.Decided() {
				if err := emitTone(parsed.Tone); err != nil {
					emitErr = err
					return err
				}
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
			activeTools := extensions.Tools()
			if forceVoiceReply {
				// 桌面陪伴这类轮次形态已定，形态选择工具只会让模型多跑一趟上游。
				activeTools = withoutReplyShapeTools(activeTools)
			}
			if len(activeTools) > 0 {
				if toolStream, ok := observed.(domain.ToolModelStream); ok {
					usedToolLoop = true
					// ReplyHint 是这一轮的工具与生成层共享的形态通道：工具写，宿主
					// 在正文前读。toolCalls 记录本轮送了哪些工具、实际调用了什么。
					toolScope := plugin.ToolCallContext{CharacterID: p.characterID, SessionID: p.sessionID, MessageID: p.user.ID, SpeakerID: p.user.SpeakerID, ReplyHint: replyHint}
					streamErr = g.streamWithTools(p.ctx, toolStream, extensions, history, activeTools, toolScope, toolCalls, processModelText)
				}
			}
		}
		if !usedToolLoop {
			streamErr = observed.Stream(p.ctx, history, processModelText)
		}
		// 真实用量只有流结束才拿得到：这里取一次，快照和 model.usage 日志共用。
		// 估算值按本轮真正发出去的第一轮请求算，两个数字并排才看得出偏差。
		if reporter, ok := observed.(domain.UsageReporter); ok {
			usageReport = reporter.UsageReport()
		}
		g.logModelUsage(p.entry.id, p.sessionID, usageReport, contextwin.EstimateMessagesTokens(history))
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
		// 这一轮到底送了哪些工具、模型实际又调用了什么：以前 request 只有 messages，
		// 「这轮模型有没有调工具」在快照里完全看不出来，排查时只能靠猜。
		toolsSent, toolCallFields, toolRounds, toolsSuppressed := toolCalls.snapshot()
		var requestFields any
		if history != nil {
			requestFields = diagnostics.Fields{"messages": history, "tools": toolsSent}
		}
		hintState := replyHint.State()
		hintStatus := "none"
		switch {
		case !hintState.Decided:
		case hintApplied && !hintLate:
			hintStatus = "applied"
		case hintLate:
			// 工具来晚了：正文已经按文字推送，前端也已渲染，改形态会让界面与
			// 最终结果不一致，所以保持文字（见 applyReplyHint）。
			hintStatus = "too_late"
		default:
			hintStatus = "unused"
		}
		toolFields := diagnostics.Fields{
			"sent":                 toolsSent,
			"rounds":               toolRounds,
			"calls":                toolCallFields,
			"droppedAfterDecision": toolsSuppressed,
			"replyModeSource":      replyModeSource,
			"replyHint": diagnostics.Fields{
				"decided": hintState.Decided,
				"mode":    nullableNonEmpty(hintState.Mode),
				"tone":    nullableNonEmpty(hintState.Tone),
				"tool":    nullableNonEmpty(hintState.Tool),
				"status":  hintStatus,
			},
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
		// 上游真实用量与本地估算值的对照（见 usageSnapshotFields）。
		usageFields := usageSnapshotFields(usageReport, contextwin.EstimateMessagesTokens(history))
		outputFields := diagnostics.Fields{
			"chunkCount":           chunkCount,
			"rawChars":             utf16Len(assistant.Content),
			"storedChars":          storedChars,
			"firstTokenDurationMs": firstToken,
			"modelDurationMs":      modelDuration,
			"assistantMessageIds":  assistantMessageIDs,
			"replyMode":            replyMode,
			"replyModeSource":      replyModeSource,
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
			"tools":       toolFields,
			"upstream":    diagnostics.Fields{"attempts": attempts, "usage": usageFields},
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
