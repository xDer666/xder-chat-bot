package voice

// 这句话是不是冲她说的。
//
// 只靠「有没有喊名字」会漏掉大量正常说法（「这是啥意思呀？大肥鱼，你帮我查查」
// 中间停顿一下，前半句就没有名字），还会把别人提到名字的闲聊当成叫她。
// 所以判断分三层：谁在说、是不是在跟她说话、她是不是刚问完在等回答。
//
// 这里只做纯判断，不碰模型和网络，方便单独验证。

import (
	"strings"
	"unicode"
)

// GateInput 是一次判断需要的全部信息。
type GateInput struct {
	// Text 是这一段转写出来的文字。
	Text string
	// Words 是能叫醒她的称呼：物种名加上人格插件里配的称呼。
	Words []string
	// Speaker 是声纹识别结果，nil 表示没开声纹或没认出来。
	Speaker *SpeakerMatch
	// OwnerID 是主人自己的声纹编号；为空表示还没建立主人档案。
	OwnerID string
	// SheAsked 表示她上一句是在问问题，正在等回答。
	SheAsked bool
}

// GateDecision 是判断结果。
type GateDecision struct {
	// Addressed 表示这段该交给她。
	Addressed bool
	// Reason 只用于日志和排查，不展示给用户。
	Reason string
}

// 明确的请求说法：出现这些词，基本可以确定是在跟她说话。
var gateRequestPhrases = []string{
	"帮我", "帮我看看", "帮我看一下", "帮我查", "帮我找", "帮我念", "帮我写",
	"请你", "麻烦你", "你给我", "你帮", "你看看", "你说", "你在吗", "在吗",
	"回答我", "听我说", "别装", "别不理我", "说话啊", "你听",
}

// gateNormalize 去掉空白与标点，统一大小写，避免因为断句符号影响匹配。
func gateNormalize(text string) string {
	var builder strings.Builder
	builder.Grow(len(text))
	for _, r := range text {
		if unicode.IsSpace(r) || unicode.IsPunct(r) || unicode.IsSymbol(r) {
			continue
		}
		builder.WriteRune(unicode.ToLower(r))
	}
	return builder.String()
}

// gateMentionsWord 判断这段文字里有没有出现某个称呼。
func gateMentionsWord(normalized string, word string) bool {
	needle := gateNormalize(word)
	if needle == "" {
		return false
	}
	return strings.Contains(normalized, needle)
}

// gateIsQuestion 判断是不是在提问或请求。
func gateIsQuestion(text string) bool {
	trimmed := strings.TrimSpace(text)
	if strings.ContainsAny(trimmed, "?？") {
		return true
	}
	for _, tail := range []string{"吗", "呢", "吧", "么", "嘛"} {
		if strings.HasSuffix(strings.TrimRight(trimmed, "。.!！~～"), tail) {
			return true
		}
	}
	for _, word := range []string{"什么", "怎么", "为啥", "为什么", "哪", "谁", "多少", "是不是", "能不能", "可不可以", "有没有"} {
		if strings.Contains(trimmed, word) {
			return true
		}
	}
	return false
}

// gateIsOtherSpeaker 判断说话的是不是确定的别人。
// 声纹没开、没认出来、或者认出来的就是主人，都不算「别人」。
func gateIsOtherSpeaker(speaker *SpeakerMatch, ownerID string) bool {
	if speaker == nil || speaker.ID == "" {
		return false
	}
	if ownerID != "" && speaker.ID == ownerID {
		return false
	}
	// 新出现的匿名声音还没有档案，不能因此否定主人（换设备、感冒都会这样）。
	if speaker.IsNew {
		return false
	}
	return true
}

// Judge 给出这段文字该不该交给她。
//
// 顺序是有意的：先排除别人，再看有没有喊名字，最后看是不是在跟她说话。
// 别人聊天时提到她的名字不该叫醒她，所以「别人」这一条排在最前面。
func Judge(input GateInput) GateDecision {
	text := strings.TrimSpace(input.Text)
	if text == "" {
		return GateDecision{Reason: "空内容"}
	}
	if gateIsOtherSpeaker(input.Speaker, input.OwnerID) {
		return GateDecision{Reason: "别人在说话"}
	}
	normalized := gateNormalize(text)
	for _, word := range input.Words {
		if gateMentionsWord(normalized, word) {
			return GateDecision{Addressed: true, Reason: "叫了我的名字"}
		}
	}
	for _, phrase := range gateRequestPhrases {
		if strings.Contains(normalized, gateNormalize(phrase)) {
			return GateDecision{Addressed: true, Reason: "在直接跟我说话"}
		}
	}
	if gateIsQuestion(text) && (strings.Contains(normalized, "你") || strings.Contains(normalized, "您")) {
		return GateDecision{Addressed: true, Reason: "在问我"}
	}
	if gateIsQuestion(text) && strings.Contains(normalized, "我") {
		// 没人称代词但有疑问语气、还提到自己，大概率是在问她。
		return GateDecision{Addressed: true, Reason: "在问我的事"}
	}
	if input.SheAsked && len([]rune(normalized)) <= 24 {
		return GateDecision{Addressed: true, Reason: "在回答我刚才的问题"}
	}
	return GateDecision{Reason: "听起来不是跟我说的"}
}
