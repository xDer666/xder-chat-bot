package voice

// 通话里哪些话根本不该进模型。
//
// 判断「这句是不是冲我说的」最终由她按上下文决定（提示词里给了明确的不出声出口），
// 因为这类判断靠的是有没有接得上，关键词规则做不到。
// 这里只挡两类连模型都不必看的输入：空内容，和声纹已经确认是别人在说话。
// 挡在前面是为了省钱和延迟——别人的闲聊进了模型就是一次完整请求。

import "strings"

// GateInput 是一次判断需要的全部信息。
type GateInput struct {
	// Text 是这一段转写出来的文字。
	Text string
	// Speaker 是声纹识别结果，nil 表示没开声纹或没认出来。
	Speaker *SpeakerMatch
	// OwnerID 是主人自己的声纹编号；为空表示还没建立主人档案。
	OwnerID string
}

// GateDecision 是判断结果。
type GateDecision struct {
	// Deliver 表示这段可以交给模型。
	Deliver bool
	// Reason 只用于日志和排查，不展示给用户。
	Reason string
}

// gateIsOtherSpeaker 判断说话的是不是确定的别人。
// 声纹没开、没认出来、或者认出来的就是主人，都不算「别人」；
// 新出现的匿名声音也不算——换设备、感冒都会让声纹对不上，不能因此否定主人。
func gateIsOtherSpeaker(speaker *SpeakerMatch, ownerID string) bool {
	if speaker == nil || speaker.ID == "" {
		return false
	}
	if ownerID != "" && speaker.ID == ownerID {
		return false
	}
	if speaker.IsNew {
		return false
	}
	return true
}

// Judge 决定这段文字要不要交给模型。
//
// 只有两种情况挡掉：空内容，和已经确认是别人在说话。
// 其余一律放行，由她在提示词约束下结合上下文决定出不出声。
func Judge(input GateInput) GateDecision {
	if strings.TrimSpace(input.Text) == "" {
		return GateDecision{Reason: "空内容"}
	}
	if gateIsOtherSpeaker(input.Speaker, input.OwnerID) {
		return GateDecision{Reason: "确认是别人在说话"}
	}
	return GateDecision{Deliver: true, Reason: "交给模型按上下文判断"}
}
