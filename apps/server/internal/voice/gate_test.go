package voice

import "testing"

func TestJudgeDeliversOwnerSpeech(t *testing.T) {
	// 是否冲她说的，交给模型按上下文判断，这里一律放行。
	decision := Judge(GateInput{Text: "今天好热啊", OwnerID: "user-1"})
	if !decision.Deliver {
		t.Fatalf("主人的话应该交给模型，实际：%s", decision.Reason)
	}
}

func TestJudgeDeliversUnknownSpeaker(t *testing.T) {
	// 换设备或感冒会让声纹对不上，陌生声音不能当成别人挡掉。
	fresh := &SpeakerMatch{ID: "user-21", IsNew: true}
	if decision := Judge(GateInput{Text: "大肥鱼", Speaker: fresh, OwnerID: "user-1"}); !decision.Deliver {
		t.Fatalf("陌生声音应该放行，实际：%s", decision.Reason)
	}
}

func TestJudgeDropsOtherSpeaker(t *testing.T) {
	other := &SpeakerMatch{ID: "user-15", Name: "老妈"}
	if decision := Judge(GateInput{Text: "大肥鱼这名字挺好玩", Speaker: other, OwnerID: "user-1"}); decision.Deliver {
		t.Fatalf("确认是别人在说话应该挡掉，实际：%s", decision.Reason)
	}
}

func TestJudgeDropsEmpty(t *testing.T) {
	if decision := Judge(GateInput{Text: "   ", OwnerID: "user-1"}); decision.Deliver {
		t.Fatalf("空内容不该交给模型，实际：%s", decision.Reason)
	}
}
