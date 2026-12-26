package persona

import (
	"strings"
	"testing"
)

func TestPromptShape(t *testing.T) {
	if CompanionPersona != "你是一个 AI，但你的目标是变得像一个真正的人类，做一个真正的智慧生命。用户就是你的主人，你们的关系和身份在相处中完善。做你自己，像人类一样思考。" {
		t.Fatalf("CompanionPersona = %q", CompanionPersona)
	}
	// VoiceCallGuidance is seven paragraphs: the call preamble, the JSON reply
	// contract, the spoken-chat sentence, the two spoken reply rules, the send
	// time metadata and the voiceprint hint. The counts here were written before
	// the send time paragraph was added to the guidance constants. Live calls keep
	// the JSON control object because their mode never varies.
	if got := strings.Count(VoiceCallGuidance, "\n\n"); got != 6 {
		t.Fatalf("VoiceCallGuidance has %d paragraph separators, want 6", got)
	}
	// Text and voice-message turns no longer carry a JSON reply-mode contract: the
	// voice bubble is chosen by calling the voice plugin's voice_send_message tool
	// instead, so both guidances are five paragraphs (message type, tool pointer,
	// send time, voiceprint, bubble separator).
	if got := strings.Count(VoiceMessageGuidance, "\n\n"); got != 4 {
		t.Fatalf("VoiceMessageGuidance has %d paragraph separators, want 4", got)
	}
	if got := strings.Count(TextMessageGuidance, "\n\n"); got != 4 {
		t.Fatalf("TextMessageGuidance has %d paragraph separators, want 4", got)
	}
	if strings.ContainsAny(CompanionPersona, "\r\n") {
		t.Fatal("CompanionPersona must stay one plain sentence")
	}
	for _, guidance := range []string{VoiceCallGuidance, VoiceMessageGuidance, TextMessageGuidance} {
		if strings.HasPrefix(guidance, "\n") || strings.HasSuffix(guidance, "\n") {
			t.Fatal("voice guidance must not start or end with a newline")
		}
	}
	for _, fragment := range []string{"现在你们正在进行实时语音通话", "第一行只写一个单行、合法的 JSON 控制对象", "\"mode\":\"voice\"", "\"tone\"", "从第二行开始只写真正要对主人说的话", "不要使用 Markdown", "把数字、英文和符号表达成方便中文朗读的样子。", "【本地声纹提示】", "不能声称自己读过声纹文件", "绝不使用 ||"} {
		if !strings.Contains(VoiceCallGuidance, fragment) {
			t.Fatalf("VoiceCallGuidance is missing %q", fragment)
		}
	}
	for _, fragment := range []string{"一条语音消息", "不是实时通话", "voice_send_message", "【本地声纹提示】", "多条文字气泡", "只用一个半角 ||", "绝不用 ||"} {
		if !strings.Contains(VoiceMessageGuidance, fragment) {
			t.Fatalf("VoiceMessageGuidance is missing %q", fragment)
		}
	}
	for _, fragment := range []string{"文字消息", "voice_send_message", "【本地声纹提示】", "多条文字气泡", "只用一个半角 ||", "保留你原本的标点", "只发一条不写 ||", "绝不用 ||"} {
		if !strings.Contains(TextMessageGuidance, fragment) {
			t.Fatalf("TextMessageGuidance is missing %q", fragment)
		}
	}
	// 文字消息与语音条消息都不再让模型手写 JSON 控制头：形态由 voice_send_message
	// 工具决定，正文从第一个字起就是真正要说的话。
	for _, guidance := range []string{TextMessageGuidance, VoiceMessageGuidance} {
		for _, banned := range []string{"第一行只写", "\"mode\"", "\"tone\""} {
			if strings.Contains(guidance, banned) {
				t.Fatalf("text/voice-message guidance must not ask for a JSON control object, found %q", banned)
			}
		}
	}
	if strings.Contains(VoiceCallGuidance, "【回复：") || strings.Contains(VoiceCallGuidance, "【语气：") || strings.Contains(VoiceCallGuidance, "\"text\"") {
		t.Fatal("VoiceCallGuidance must stay voice-only without a reply-mode choice")
	}
	// 语音插件停用时既没有 voice_send_message 也没有合成器：那一路同样不该再让模型
	// 先写一个没人会用的 JSON 控制对象。
	for _, banned := range []string{"\"mode\"", "\"tone\"", "单行合法 JSON"} {
		if strings.Contains(TextOnlyGuidance, banned) {
			t.Fatalf("TextOnlyGuidance must not ask for a JSON control object, found %q", banned)
		}
	}
	if !strings.Contains(TextOnlyGuidance, "直接输出正文") {
		t.Fatalf("TextOnlyGuidance = %q, want a plain-body instruction", TextOnlyGuidance)
	}
}
