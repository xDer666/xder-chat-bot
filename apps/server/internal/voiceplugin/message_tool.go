package voiceplugin

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"strings"
	"unicode"
	"unicode/utf8"

	"xder-chat-bot/server/internal/diagnostics"
	"xder-chat-bot/server/internal/plugin"
	"xder-chat-bot/server/internal/voiceprompts"
)

// voiceMessageToolName 是「这一轮改用语音条回复」的工具名。它取代了让模型在正文
// 第一行手写 JSON 控制对象的做法：形态选择变成一个可校验、可诊断的工具调用，
// 正文因此可以只包含真正要对主人说的内容，模型也不需要先吐一段 JSON 才能开口。
const voiceMessageToolName = "voice_send_message"

// maxVoiceToneRunes 限制语气词长度。语气只是给合成用的表演提示；写成长句会退化成
// 第二次写正文，也容易被塞进括号里的动作描写。
const maxVoiceToneRunes = 40

type voiceMessageArguments struct {
	Tone string `json:"tone"`
}

// registerMessageTools 注册语音条形态工具。只在消息类型 voice_message 开启时注册：
// 关掉语音条的人物不该看到这个工具，因为宿主不会合成任何东西（与 AddMessageType
// 的开关保持一致）。
func (p *Plugin) registerMessageTools(c *plugin.Context) {
	schema := json.RawMessage(`{"type":"object","properties":{"tone":{"type":"string","description":"一句话的表演语气，例如撒娇、温柔、害羞、委屈、困倦、带点小脾气、笑着说话、叹着气；只写语气，不要写句子、不要写括号里的动作描写，最多 40 个字。它只用于调整合成语气，不会展示给主人，也不会进入聊天记录；省略则用默认语气。"}},"additionalProperties":false}`)
	c.AddTool(plugin.Tool{
		Name:  voiceMessageToolName,
		Title: "这一轮改用一条语音条回复",
		Description: "把这一轮改成用一条语音条回复主人：调用后本轮不再发文字气泡，你的正文会被合成成一条语音（你的声音）发给主人。" +
			"想用语音条回应时先调用它，然后在下一段直接写要说的正文；不要先写正文再调用，也不要重复调用（一轮只会有一条语音条）。" +
			"调用之后正文按可朗读的口语写：不要 Markdown、标题、列表、代码块、表情符号、颜文字或括号里的动作描写，不要把内容用 || 分成多条，也不要解释这次调用或复述工具说明。" +
			"不想用语音条就按普通文字回复，不需要调用本工具。",
		InputSchema: schema,
		Handler:     p.requestVoiceMessage,
		// 形态选择工具：桌面陪伴这类已经定为语音的轮次不需要它，
		// 白白多给一次工具往返就是多一趟上游延迟。
		ReplyShape: true,
	})
}

// requestVoiceMessage 校验参数并把「本轮用语音条」写进宿主共享的 ReplyHint。它返回
// 的是给模型的下一步指令：确认形态已切换，并说明正文该怎么写。
func (p *Plugin) requestVoiceMessage(ctx context.Context, raw json.RawMessage) (string, error) {
	if err := ctx.Err(); err != nil {
		return "", err
	}
	var args voiceMessageArguments
	decoder := json.NewDecoder(bytes.NewReader(raw))
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(&args); err != nil {
		return "", fmt.Errorf("invalid voice message arguments: %w", err)
	}
	if err := decoder.Decode(&struct{}{}); !errors.Is(err, io.EOF) {
		return "", errors.New("voice message arguments must be one JSON object")
	}
	tone := strings.TrimSpace(args.Tone)
	if utf8.RuneCountInString(tone) > maxVoiceToneRunes {
		return "", fmt.Errorf("tone 最多 %d 个字，请只写一个简短的表演语气", maxVoiceToneRunes)
	}
	if strings.ContainsFunc(tone, unicode.IsControl) {
		return "", errors.New("tone 只能是一行纯文本")
	}
	p.mu.RLock()
	active, messagesEnabled, characterID := p.active, p.config.MessagesEnabled, p.characterID
	p.mu.RUnlock()
	if !active || !messagesEnabled {
		return "", errors.New("语音条消息当前未启用，请直接用文字回复")
	}
	scope, ok := plugin.ToolCallContextFrom(ctx)
	if !ok || scope.ReplyHint == nil {
		// 没有宿主回写通道时不能假装切换成功：否则模型会以为这条已经变成语音条，
		// 结果一条文字回复发出去，谁也看不出哪里错了。
		return "", errors.New("本轮生成没有提供回复形态通道，请直接用文字写正文")
	}
	if scope.CharacterID != "" && scope.CharacterID != characterID {
		return "", errors.New("语音条工具的人物作用域不匹配")
	}
	scope.ReplyHint.RequestVoiceMode(voiceMessageToolName, tone)
	p.logInfo("voice.reply_mode_requested", diagnostics.Fields{"characterId": characterID, "sessionId": scope.SessionID, "tone": tone})
	return voiceMessageToolResult(tone), nil
}

// voiceMessageToolResult 是工具返回给模型的下一步指令。朗读规则（SpokenReplyRules）
// 放在这里而不是每轮的系统提示里：只有真的要发语音条时才付这份 token，而且它出现
// 在模型开始写正文之前的最后一条消息里，比埋在长历史中间的系统提示更容易被遵守。
func voiceMessageToolResult(tone string) string {
	parts := []string{
		"已切换到语音条模式：这一轮只会发出一条语音条，你的正文会被合成成你的声音念给主人，不会显示成文字气泡。",
		"现在直接写要对主人说的正文，不要解释、不要复述这段说明，也不要再写 JSON 控制对象或任何格式标记。",
	}
	if tone != "" {
		parts = append(parts, "朗读语气按「"+tone+"」处理，正文也按这个语气写成一整段口语。")
	}
	parts = append(parts, voiceprompts.SpokenReplyRules)
	parts = append(parts, "只要一整段连续的口语，不要用 || 拆成多条。")
	return strings.Join(parts, "\n\n")
}
