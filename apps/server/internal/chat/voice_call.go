package chat

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"strings"

	"xder-chat-bot/server/internal/contextwin"
	"xder-chat-bot/server/internal/domain"
	"xder-chat-bot/server/internal/persona"
)

// voiceCallDecisionPrompt is sent only to the model for the incoming-call
// decision turn. Neither this prompt nor the model's answer is stored.
const voiceCallDecisionPrompt = `现在主人正在给你打语音电话，手机就在你手边一直响着。请根据你此刻的心情、手头正在做的事和你们的聊天上下文，自己决定接不接这通电话。
只输出一个 JSON 对象，不要输出 Markdown 代码块、解释或任何多余文字：
{"action":"accept","reply":"...","tone":"..."}
action 只能是 "accept" 或 "reject"。
action 为 "accept" 时，reply 是你接听后开口说的第一句话：自然口语，一到两句，适合直接朗读，不要动作描写、表情符号、括号旁白或 Markdown。
action 为 "reject" 时，reply 用一句话说明你现在为什么不接（可以撒娇、闹点小脾气或者说在忙），同样适合直接朗读。
tone 是你此刻想用的说话语气，由你自己按心情决定，例如撒娇、温柔、困倦、带点小脾气、兴奋、压低声音等；它只用来调整朗读语气，不会发给对方看。
这次只输出上述 JSON 对象，不要在开头加【语气：…】之类的标注，把语气写在 tone 字段里。`

const (
	fallbackCallGreeting = "喂？主人，怎么突然打电话呀？"
	fallbackCallReject   = "我现在不太方便接电话，等会儿再说好不好？"
)

// RequestVoiceCall asks the companion to decide whether to answer an incoming
// voice call. It is a read-only model call: nothing is persisted as a chat
// message, and an empty sessionID (a brand-new chat) decides from the persona
// and call guidance alone.
func (g *Generations) RequestVoiceCall(ctx context.Context, sessionID string, stream domain.ModelStream, modelName string) (domain.VoiceCallDecision, error) {
	return g.RequestVoiceCallForCharacter(ctx, "", sessionID, stream, modelName)
}

// RequestVoiceCallForCharacter is the scoped entry used by a character's voice
// plugin. A non-empty session must belong to that character.
func (g *Generations) RequestVoiceCallForCharacter(ctx context.Context, characterID, sessionID string, stream domain.ModelStream, modelName string) (domain.VoiceCallDecision, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	if stream == nil {
		return domain.VoiceCallDecision{}, errors.New("chat: model stream is nil")
	}
	if modelName == "mock" {
		return domain.VoiceCallDecision{Decision: "accept", Reply: fallbackCallGreeting, Tone: "温柔又有点惊喜"}, nil
	}

	pendingEvents := g.pendingCallEvents(sessionID)
	messages := make([]domain.ModelMessage, 0, 8)
	if sessionID == "" {
		messages = append(messages, domain.ModelMessage{Role: "system", Content: persona.CompanionPersona})
	} else {
		session, err := g.store.GetSessionWithPositions(sessionID)
		if err != nil {
			return domain.VoiceCallDecision{}, fmt.Errorf("chat: load session for call: %w", err)
		}
		if session == nil {
			return domain.VoiceCallDecision{}, domain.NewRequestError(http.StatusNotFound, "Session not found")
		}
		if characterID != "" && session.Session.CharacterID != characterID {
			return domain.VoiceCallDecision{}, domain.NewRequestError(http.StatusNotFound, "Session not found")
		}
		if characterID == "" {
			characterID = session.Session.CharacterID
		}
		settings, err := g.store.GetSessionSettings(sessionID)
		if err != nil {
			return domain.VoiceCallDecision{}, fmt.Errorf("chat: load session settings for call: %w", err)
		}
		derived := contextwin.DeriveBudget(settings.ContextWindowTokens)
		// 通话决策轮由 incoming_call 触发，形态永远是语音，不需要强制语音标记。
		built, err := g.buildModelHistoryWithRuntime(sessionID, "", "", derived, g.runtimeForCharacter(characterID), false, modelName)
		if err != nil {
			return domain.VoiceCallDecision{}, err
		}
		messages = contextwin.FitHistoryToBudget(built.Messages, derived.InputHardLimitTokens)
	}
	messages = append(messages, callEventMessages(pendingEvents)...)
	messages = append(messages, domain.ModelMessage{Role: "system", Content: voiceCallDecisionPrompt})

	var answer strings.Builder
	err := stream.Stream(ctx, messages, func(delta string) error {
		answer.WriteString(delta)
		return nil
	})
	if err != nil {
		return domain.VoiceCallDecision{}, fmt.Errorf("chat: request voice call decision: %w", err)
	}
	if len(pendingEvents) > 0 {
		g.clearCallEvents(sessionID)
	}
	decision, reply, tone, ok := parseVoiceCallDecision(answer.String())
	if !ok {
		return domain.VoiceCallDecision{}, errors.New("chat: model did not return a call decision")
	}
	reply = trimJSSpace(reply)
	if reply == "" {
		if decision == "accept" {
			reply = fallbackCallGreeting
		} else {
			reply = fallbackCallReject
		}
	}
	return domain.VoiceCallDecision{Decision: decision, Reply: reply, Tone: trimJSSpace(tone)}, nil
}

func parseVoiceCallDecision(raw string) (string, string, string, bool) {
	text := strings.TrimSpace(raw)
	start := strings.Index(text, "{")
	end := strings.LastIndex(text, "}")
	if start >= 0 && end > start {
		var payload struct {
			Action string `json:"action"`
			Reply  string `json:"reply"`
			Tone   string `json:"tone"`
		}
		if err := json.Unmarshal([]byte(text[start:end+1]), &payload); err == nil {
			action := strings.ToLower(trimJSSpace(payload.Action))
			if action == "accept" || action == "reject" {
				return action, trimJSSpace(payload.Reply), trimJSSpace(payload.Tone), true
			}
		}
	}
	compact := strings.Map(func(r rune) rune {
		if r == ' ' || r == '\n' || r == '\r' || r == '\t' {
			return -1
		}
		return r
	}, text)
	if strings.Contains(strings.ToLower(compact), `"action":"accept"`) {
		return "accept", "", "", true
	}
	if strings.Contains(strings.ToLower(compact), `"action":"reject"`) {
		return "reject", "", "", true
	}
	return "", "", "", false
}
