package voiceplugin

// 通话里哪些话值得交给模型。
//
// 「这句是不是在跟我说」由她结合上下文判断（提示词里给了不出声的出口），
// 这里只挡连模型都不必看的输入：空内容，和声纹确认是别人在说话。
// 挡在前面是为了省钱：别人的闲聊进了模型就是一次完整请求。

import "xder-chat-bot/server/internal/voice"

// judge 返回这段文字要不要交给模型，以及原因（只进日志）。
func (p *Plugin) judge(text string, speaker *voice.SpeakerMatch) (bool, string) {
	decision := voice.Judge(voice.GateInput{
		Text:    text,
		Speaker: speaker,
		OwnerID: p.speakers.OwnerID(),
	})
	return decision.Deliver, decision.Reason
}
