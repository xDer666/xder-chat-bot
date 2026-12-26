package proactiveplugin

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"

	"xder-chat-bot/server/internal/domain"
	"xder-chat-bot/server/internal/persona"
)

type autonomousDecision struct {
	Decision string `json:"decision"`
	Text     string `json:"text,omitempty"`
	Reason   string `json:"reason,omitempty"`
}

const maxDecisionOutputBytes = 32 * 1024
const maxDecisionHistoryMessages = 20
const maxDecisionHistoryRunes = 16000

func humanDuration(value time.Duration) string {
	if value < 0 {
		value = 0
	}
	if value < time.Minute {
		return "不到一分钟"
	}
	if value < time.Hour {
		return fmt.Sprintf("%d 分钟", int(value.Minutes()))
	}
	hours := int(value.Hours())
	minutes := int(value.Minutes()) % 60
	if minutes == 0 {
		return fmt.Sprintf("%d 小时", hours)
	}
	return fmt.Sprintf("%d 小时 %d 分钟", hours, minutes)
}

func buildDecisionMessages(cfg Config, now time.Time, facts conversationFacts, state persistedState) []domain.ModelMessage {
	messages := []domain.ModelMessage{{Role: "system", Content: persona.CompanionPersona}}
	recent := make([]domain.ModelMessage, 0, maxDecisionHistoryMessages)
	totalRunes := 0
	if facts.Detail != nil {
		for index := len(facts.Detail.Messages) - 1; index >= 0 && len(recent) < maxDecisionHistoryMessages; index-- {
			message := facts.Detail.Messages[index]
			if message.Status != domain.MessageStatusComplete || strings.TrimSpace(message.Content) == "" {
				continue
			}
			if message.Role != "user" && message.Role != "assistant" {
				continue
			}
			count := len([]rune(message.Content))
			if totalRunes+count > maxDecisionHistoryRunes && len(recent) > 0 {
				break
			}
			totalRunes += count
			recent = append(recent, domain.ModelMessage{Role: message.Role, Content: message.Content})
		}
	}
	for left, right := 0, len(recent)-1; left < right; left, right = left+1, right-1 {
		recent[left], recent[right] = recent[right], recent[left]
	}
	messages = append(messages, recent...)
	local := now.In(cfg.Location)
	lastUser := "记录里还没有主人说过话"
	if !facts.LastUserAt.IsZero() {
		lastUser = fmt.Sprintf("%s（距今 %s）", facts.LastUserAt.In(cfg.Location).Format("2006-01-02 15:04"), humanDuration(now.Sub(facts.LastUserAt)))
	}
	lastSpoke := "你还没有主动找过主人"
	if spoke := parseStoredTime(state.LastSpokeAt); !spoke.IsZero() {
		lastSpoke = fmt.Sprintf("%s（距今 %s）", spoke.In(cfg.Location).Format("2006-01-02 15:04"), humanDuration(now.Sub(spoke)))
	}
	unanswered := unansweredCount(state, facts.LastUserAt)
	var prompt strings.Builder
	fmt.Fprintf(&prompt, "【你自己的自主时间】\n现在是你没有被主人呼叫的自主时间，今天已真正主动开口 %d 次（上限 %d），连续没有回应的主动消息 %d 次。\n现在是 %s（%s）；主人上次发消息：%s；你上次主动开口：%s。\n", state.SpokenToday, cfg.MaxPerDay, unanswered, local.Format("2006年01月02日 15:04 MST"), cfg.Timezone, lastUser, lastSpoke)
	prompt.WriteString("上面按时间排列的消息是真实对话记录，是你判断的唯一事实依据。不要编造没有发生过的经历、读过的东西、外部事件或主人说过的话；没有真正自然的由头就选择沉默。这不是必须开口的任务，次数和额度只是上限。\n")
	if len(state.Entries) > 0 {
		prompt.WriteString("你最近写给自己的私密内容（只供延续心情，不要逐字复述）：\n")
		start := len(state.Entries) - 3
		if start < 0 {
			start = 0
		}
		for _, entry := range state.Entries[start:] {
			text := []rune(entry.Text)
			if len(text) > 240 {
				text = append(text[:240], '…')
			}
			if entry.Kind == "diary" {
				prompt.WriteString("- 日记：")
			} else {
				prompt.WriteString("- 便条：")
			}
			prompt.WriteString(string(text) + "\n")
		}
	}
	prompt.WriteString("请只从下面允许的行动中选择：\n")
	speechBlocked := speechGateReason(cfg, state, now, facts.LastUserAt, facts.LastTalkAt)
	speakAllowed := speechBlocked == ""
	if speakAllowed {
		prompt.WriteString("- speak：你真的有自然的话想对主人说，主动发一条消息。可以顺着真实对话、表达此刻的心情或关心，但不要催促回复、不要用愧疚或诱导话术，不提系统、额度或这些规则。\n")
	} else {
		switch speechBlocked {
		case "daily_limit":
			prompt.WriteString("- 这次不能选择 speak：今天主动开口的额度已经用完。只能做自己的事或沉默。\n")
		case "unanswered_backoff":
			prompt.WriteString("- 这次不能选择 speak：已经连续多次没有得到回应，要尊重主人的安静。只能做自己的事或沉默。\n")
		default:
			prompt.WriteString("- 这次不能选择 speak：现在不是主动对主人开口的时机。只能做自己的事或沉默。\n")
		}
	}
	if cfg.AllowSelfActions {
		fmt.Fprintf(&prompt, "- diary：没人说话也可以写给自己的私密日记，不超过 %d 字。只写真实的感受、想法或刚才对话里真实发生的事。\n", maxDiaryRunes)
		fmt.Fprintf(&prompt, "- note：给自己留一张私密便条，不超过 %d 字，记一个以后想继续想一想或跟进的真实小事。\n", maxNoteRunes)
	}
	prompt.WriteString("- silent：现在没有真正想说的，也不做什么。这是完全正常的选择。\n")
	choices := []string{"silent"}
	if speakAllowed {
		choices = append([]string{"speak"}, choices...)
	}
	if cfg.AllowSelfActions {
		if speakAllowed {
			choices = []string{"speak", "diary", "note", "silent"}
		} else {
			choices = []string{"diary", "note", "silent"}
		}
	}
	prompt.WriteString(fmt.Sprintf("只输出一个合法 JSON 对象，不要 Markdown 代码围栏或额外解释：{\"decision\":\"%s\",\"text\":\"要说的内容或私人记录，silent 可留空\",\"reason\":\"给自己看的一句话理由\"}。\n", strings.Join(choices, "|")))
	prompt.WriteString(fmt.Sprintf("主动消息最多 %d 字。如果选择 diary/note，text 必须是私人内容，不会被发送给主人。", maxProactiveSpeech))
	messages = append(messages, domain.ModelMessage{Role: "system", Content: prompt.String()})
	return messages
}

func parseDecision(raw string) (autonomousDecision, error) {
	text := strings.TrimSpace(raw)
	if text == "" {
		return autonomousDecision{}, errors.New("empty model output")
	}
	if text == "SKIP" {
		return autonomousDecision{Decision: "silent", Reason: "model_skip"}, nil
	}
	start := strings.Index(text, "{")
	end := strings.LastIndex(text, "}")
	if start < 0 || end <= start {
		return autonomousDecision{}, errors.New("no JSON decision object")
	}
	var decision autonomousDecision
	if err := json.Unmarshal([]byte(text[start:end+1]), &decision); err != nil {
		return autonomousDecision{}, err
	}
	decision.Decision = strings.ToLower(strings.TrimSpace(decision.Decision))
	decision.Text = strings.TrimSpace(decision.Text)
	decision.Reason = cleanReason(decision.Reason)
	if decision.Decision == "" {
		return autonomousDecision{}, errors.New("decision is empty")
	}
	return decision, nil
}

func (p *Plugin) requestDecision(ctx context.Context, cfg Config, stream domain.ModelStream, now time.Time, facts conversationFacts, state persistedState) (autonomousDecision, error) {
	timeoutCtx, cancel := context.WithTimeout(ctx, time.Duration(cfg.ModelTimeoutSeconds)*time.Second)
	defer cancel()
	messages := buildDecisionMessages(cfg, now, facts, state)
	var raw strings.Builder
	err := stream.Stream(timeoutCtx, messages, func(delta string) error {
		if raw.Len()+len(delta) > maxDecisionOutputBytes {
			return errors.New("decision output exceeds limit")
		}
		raw.WriteString(delta)
		return nil
	})
	if err != nil {
		return autonomousDecision{}, err
	}
	return parseDecision(raw.String())
}
