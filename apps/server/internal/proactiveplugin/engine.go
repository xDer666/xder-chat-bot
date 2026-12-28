package proactiveplugin

import (
	"context"
	"errors"
	"strings"
	"time"

	"xder-chat-bot/server/internal/domain"
	"xder-chat-bot/server/internal/store"
)

type CycleResult struct {
	Outcome    string  `json:"outcome"`
	Reason     string  `json:"reason,omitempty"`
	SessionID  string  `json:"sessionId,omitempty"`
	MessageID  string  `json:"messageId,omitempty"`
	Chars      int     `json:"chars,omitempty"`
	DurationMs int64   `json:"durationMs,omitempty"`
	Drive      float64 `json:"drive"`
	Threshold  float64 `json:"threshold"`
}

type conversationFacts struct {
	Detail            *domain.SessionDetail
	LastUserAt        time.Time
	LastUserMessageID string
	LastTalkAt        time.Time
	Active            bool
}

// sanitizeConversationDetail keeps the proactive model view content-only.
// Image-only user turns become the normal [图片] placeholder so they still
// count as real activity without exposing attachment data URLs.
func sanitizeConversationDetail(detail *domain.SessionDetail) *domain.SessionDetail {
	if detail == nil {
		return nil
	}
	sanitized := *detail
	sanitized.Messages = make([]domain.Message, len(detail.Messages))
	for index, message := range detail.Messages {
		imageOnly := message.Role == "user" && strings.TrimSpace(message.Content) == "" && len(message.Images) > 0
		message.Images = nil
		if imageOnly {
			message.Content = "[图片]"
		}
		sanitized.Messages[index] = message
	}
	return &sanitized
}

func (p *Plugin) selectConversation(cfg Config) (*domain.SessionDetail, error) {
	if cfg.TargetSessionID != "" {
		detail, err := p.options.Store.GetSession(cfg.TargetSessionID)
		if err != nil {
			return nil, err
		}
		if detail == nil || detail.Session.CharacterID != p.options.CharacterID {
			return nil, errors.New("target session is unavailable for this character")
		}
		return sanitizeConversationDetail(detail), nil
	}
	sessions, err := p.options.Store.ListSessionsForCharacter(p.options.CharacterID)
	if err != nil {
		return nil, err
	}
	for _, session := range sessions {
		detail, err := p.options.Store.GetSession(session.ID)
		if err != nil {
			return nil, err
		}
		if detail != nil && len(detail.Messages) > 0 {
			return sanitizeConversationDetail(detail), nil
		}
	}
	return nil, nil
}

func readFacts(detail *domain.SessionDetail) conversationFacts {
	facts := conversationFacts{Detail: detail}
	if detail == nil {
		return facts
	}
	for _, message := range detail.Messages {
		if message.Status == domain.MessageStatusStreaming {
			facts.Active = true
			continue
		}
		if message.Status != domain.MessageStatusComplete || strings.TrimSpace(message.Content) == "" {
			continue
		}
		created := parseStoredTime(message.CreatedAt)
		if created.IsZero() {
			continue
		}
		if created.After(facts.LastTalkAt) {
			facts.LastTalkAt = created
		}
		if message.Role == "user" && created.After(facts.LastUserAt) {
			facts.LastUserAt = created
			facts.LastUserMessageID = message.ID
		}
	}
	return facts
}

func driveResult(state persistedState, cfg Config) (float64, float64) {
	return roundDrive(state.Drive), effectiveDriveThreshold(cfg, state)
}

func (p *Plugin) persist(state persistedState) error {
	p.mu.RLock()
	path := p.statePath
	p.mu.RUnlock()
	return saveState(path, state)
}

func (p *Plugin) finishFailure(ctx context.Context, state *persistedState, cfg Config, now time.Time, started time.Time, reason string) CycleResult {
	if ctx.Err() != nil {
		return p.finishWithoutModel(state, cfg, now, started, "cancelled")
	}
	state.QuietToday++
	state.TotalFailures++
	state.FailureStreak++
	state.LastWakeAt = timeText(now)
	state.LastWakeKind = "failed"
	state.LastOutcome = "failed"
	state.LastGateReason = ""
	state.Recent = appendLimited(state.Recent, RunRecord{At: timeText(now), Outcome: "failed", Reason: reason, DurationMs: time.Since(started).Milliseconds()}, maxRecentRecords)
	p.mu.Lock()
	p.state = *state
	p.mu.Unlock()
	if err := p.persist(*state); err != nil {
		p.logWarn("proactive.state_save_failed", map[string]any{"outcome": "failed"})
	}
	drive, threshold := driveResult(*state, cfg)
	result := CycleResult{Outcome: "failed", Reason: reason, DurationMs: time.Since(started).Milliseconds(), Drive: drive, Threshold: threshold}
	p.logCycle(result)
	return result
}

func (p *Plugin) finishWithoutModel(state *persistedState, cfg Config, now time.Time, started time.Time, reason string) CycleResult {
	drive, threshold := driveResult(*state, cfg)
	return CycleResult{Outcome: "gated", Reason: reason, DurationMs: time.Since(started).Milliseconds(), Drive: drive, Threshold: threshold}
}

func duplicateSpeech(candidate string, previous []string) bool {
	normalized := strings.Join(strings.Fields(strings.ToLower(candidate)), "")
	for _, old := range previous {
		other := strings.Join(strings.Fields(strings.ToLower(old)), "")
		if normalized != "" && normalized == other {
			return true
		}
	}
	return false
}

// runCycle is the only place that may advance autonomous state or spend a
// model call. It is serialized across ticker and manual checks.
func (p *Plugin) runCycle(ctx context.Context) CycleResult {
	started := time.Now()
	p.cycleMu.Lock()
	defer p.cycleMu.Unlock()
	p.mu.RLock()
	active, cfg, state := p.active, p.config, p.state
	p.mu.RUnlock()
	if !active {
		return CycleResult{Outcome: "gated", Reason: "stopped"}
	}
	if !cfg.Enabled {
		return CycleResult{Outcome: "gated", Reason: "disabled", Drive: roundDrive(state.Drive), Threshold: effectiveDriveThreshold(cfg, state)}
	}
	if err := ctx.Err(); err != nil {
		return p.finishWithoutModel(&state, cfg, started, started, "cancelled")
	}
	detail, err := p.selectConversation(cfg)
	if err != nil {
		p.logWarn("proactive.history_unavailable", map[string]any{"errorCategory": "session_lookup"})
		return p.finishWithoutModel(&state, cfg, started, started, "history_unavailable")
	}
	if detail == nil {
		return p.finishWithoutModel(&state, cfg, started, started, "no_conversation")
	}
	facts := readFacts(detail)
	if facts.Active {
		state.LastGateReason = "session_busy"
		state.LastGateAt = timeText(time.Now())
		p.mu.Lock()
		p.state = state
		p.mu.Unlock()
		_ = p.persist(state)
		return p.finishWithoutModel(&state, cfg, started, started, "session_busy")
	}
	now := time.Now()
	ensureDay(&state, now.In(cfg.Location))
	observed := parseStoredTime(state.ObservedUserAt)
	if facts.LastUserAt.After(observed) {
		state.ConsecutiveSilent = 0
		state.ObservedUserAt = timeText(facts.LastUserAt)
	}
	if !state.Seeded {
		state.Seeded = true
		state.Drive = 0.30
		if !facts.LastTalkAt.IsZero() {
			state.LastDriveAt = timeText(facts.LastTalkAt)
		} else {
			state.LastDriveAt = timeText(now)
		}
	}
	unanswered := unansweredCount(state, facts.LastUserAt)
	accrueDrive(&state, cfg, now, unanswered)
	gate := evaluateWakeGate(cfg, state, now, facts.LastUserAt, facts.LastTalkAt)
	state.LastGateAt = timeText(now)
	if gate.Allowed {
		state.LastGateReason = ""
	} else {
		state.LastGateReason = gate.Reason
	}
	p.mu.Lock()
	p.state = state
	p.mu.Unlock()
	if err := p.persist(state); err != nil {
		p.logWarn("proactive.state_save_failed", map[string]any{"stage": "gate"})
		return p.finishWithoutModel(&state, cfg, started, started, "state_unavailable")
	}
	if !gate.Allowed {
		return p.finishWithoutModel(&state, cfg, started, started, gate.Reason)
	}
	stream, modelName := p.options.GetModel(p.options.CharacterID)
	if modelName == "mock" {
		state.LastGateReason = "mock_model"
		p.mu.Lock()
		p.state = state
		p.mu.Unlock()
		_ = p.persist(state)
		return p.finishWithoutModel(&state, cfg, started, started, "mock_model")
	}
	if stream == nil {
		return p.finishFailure(ctx, &state, cfg, now, started, "model_unavailable")
	}
	decision, err := p.requestDecision(ctx, cfg, stream, now, facts, state)
	if err != nil {
		return p.finishFailure(ctx, &state, cfg, now, started, "model_error")
	}
	reason := cleanReason(decision.Reason)
	switch decision.Decision {
	case "silent":
		if reason == "" {
			reason = "chosen_silence"
		}
		return p.finishSilent(state, cfg, now, started, reason)
	case "speak":
		if reason := speechGateReason(cfg, state, now, facts.LastUserAt, facts.LastTalkAt); reason != "" {
			return p.finishSilent(state, cfg, now, started, reason)
		}
		text := strings.TrimSpace(decision.Text)
		if text == "SKIP" || duplicateSpeech(text, state.SpokenTexts) {
			return p.finishSilent(state, cfg, now, started, "duplicate_or_skip")
		}
		if err := validateSpeech(text); err != nil {
			return p.finishFailure(ctx, &state, cfg, now, started, "invalid_speech")
		}
		message, appendErr := p.options.Store.AppendAssistantMessage(detail.Session.ID, text, facts.LastUserMessageID)
		if appendErr != nil {
			if errors.Is(appendErr, store.ErrSessionUserReplied) {
				state.LastGateReason = "user_replied_during_generation"
				p.mu.Lock()
				p.state = state
				p.mu.Unlock()
				_ = p.persist(state)
				return p.finishWithoutModel(&state, cfg, now, started, "user_replied_during_generation")
			}
			if errors.Is(appendErr, store.ErrSessionBusy) {
				state.LastGateReason = "session_busy"
				p.mu.Lock()
				p.state = state
				p.mu.Unlock()
				_ = p.persist(state)
				return p.finishWithoutModel(&state, cfg, now, started, "session_busy")
			}
			if ctx.Err() != nil {
				return p.finishWithoutModel(&state, cfg, now, started, "cancelled")
			}
			return p.finishFailure(ctx, &state, cfg, now, started, "message_store_error")
		}
		return p.finishSent(state, cfg, now, started, detail.Session.ID, message.ID, text, reason)
	case "diary", "note":
		if !cfg.AllowSelfActions {
			return p.finishFailure(ctx, &state, cfg, now, started, "self_action_disabled")
		}
		text := strings.TrimSpace(decision.Text)
		limit := maxDiaryRunes
		if decision.Decision == "note" {
			limit = maxNoteRunes
		}
		if text == "" || len([]rune(text)) > limit {
			return p.finishFailure(ctx, &state, cfg, now, started, "invalid_private_action")
		}
		return p.finishPrivateAction(state, cfg, now, started, decision.Decision, text, reason)
	default:
		return p.finishFailure(ctx, &state, cfg, now, started, "invalid_decision")
	}
}

func validateSpeech(text string) error {
	if text == "" {
		return errors.New("empty speech")
	}
	if len([]rune(text)) > maxProactiveSpeech {
		return errors.New("speech too long")
	}
	return nil
}

func applySpend(state *persistedState, cfg Config) {
	state.Drive = roundDrive(state.Drive - cfg.DriveThresholdPercent/100)
}

func (p *Plugin) finishSilent(state persistedState, cfg Config, now, started time.Time, reason string) CycleResult {
	state.QuietToday++
	state.TotalSilent++
	state.ConsecutiveSilent++
	state.FailureStreak = 0
	state.LastWakeAt = timeText(now)
	state.LastWakeKind = "silent"
	state.LastOutcome = "silent"
	state.LastGateReason = ""
	state.Recent = appendLimited(state.Recent, RunRecord{At: timeText(now), Outcome: "silent", Reason: reason, DurationMs: time.Since(started).Milliseconds()}, maxRecentRecords)
	p.mu.Lock()
	p.state = state
	p.mu.Unlock()
	if err := p.persist(state); err != nil {
		p.logWarn("proactive.state_save_failed", map[string]any{"outcome": "silent"})
	}
	drive, threshold := driveResult(state, cfg)
	result := CycleResult{Outcome: "silent", Reason: reason, DurationMs: time.Since(started).Milliseconds(), Drive: drive, Threshold: threshold}
	p.logCycle(result)
	return result
}

func (p *Plugin) finishSent(state persistedState, cfg Config, now, started time.Time, sessionID, messageID, text, reason string) CycleResult {
	state.SpokenToday++
	state.TotalSpoken++
	state.ConsecutiveSilent = 0
	state.FailureStreak = 0
	state.LastSpokeAt = timeText(now)
	state.LastWakeAt = timeText(now)
	state.LastWakeKind = "speak"
	state.LastOutcome = "sent"
	state.LastGateReason = ""
	applySpend(&state, cfg)
	state.Sent = appendLimited(state.Sent, SentRecord{At: timeText(now), MessageID: messageID, SessionID: sessionID}, maxSentRecords)
	state.SpokenTexts = appendLimited(state.SpokenTexts, text, maxSpokenTexts)
	state.Recent = appendLimited(state.Recent, RunRecord{At: timeText(now), Outcome: "sent", Reason: reason, MessageID: messageID, Chars: len([]rune(text)), DurationMs: time.Since(started).Milliseconds()}, maxRecentRecords)
	p.mu.Lock()
	p.state = state
	p.mu.Unlock()
	if err := p.persist(state); err != nil {
		p.logWarn("proactive.state_save_failed", map[string]any{"outcome": "sent"})
	}
	drive, threshold := driveResult(state, cfg)
	result := CycleResult{Outcome: "sent", Reason: reason, SessionID: sessionID, MessageID: messageID, Chars: len([]rune(text)), DurationMs: time.Since(started).Milliseconds(), Drive: drive, Threshold: threshold}
	p.logCycle(result)
	return result
}

func (p *Plugin) finishPrivateAction(state persistedState, cfg Config, now, started time.Time, kind, text, reason string) CycleResult {
	ensureDay(&state, now.In(cfg.Location))
	state.QuietToday++
	state.TotalActions++
	state.ConsecutiveSilent = 0
	state.FailureStreak = 0
	state.LastWakeAt = timeText(now)
	state.LastWakeKind = "action"
	state.LastOutcome = kind
	state.LastGateReason = ""
	applySpend(&state, cfg)
	state.Entries = appendLimited(state.Entries, Entry{At: timeText(now), Kind: kind, Text: text}, maxEntries)
	state.Recent = appendLimited(state.Recent, RunRecord{At: timeText(now), Outcome: kind, Reason: reason, Chars: len([]rune(text)), DurationMs: time.Since(started).Milliseconds()}, maxRecentRecords)
	p.mu.Lock()
	p.state = state
	p.mu.Unlock()
	if err := p.persist(state); err != nil {
		p.logWarn("proactive.state_save_failed", map[string]any{"outcome": kind})
	}
	drive, threshold := driveResult(state, cfg)
	result := CycleResult{Outcome: kind, Reason: reason, Chars: len([]rune(text)), DurationMs: time.Since(started).Milliseconds(), Drive: drive, Threshold: threshold}
	p.logCycle(result)
	return result
}
