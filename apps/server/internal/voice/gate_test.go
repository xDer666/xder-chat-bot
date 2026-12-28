package voice

import "testing"

var gateWords = []string{"大肥鱼", "肥鱼", "鲸鲸", "欧金金"}

func TestJudgeAddressed(t *testing.T) {
	cases := []string{
		"大肥鱼帮我看一下这个是什么意思",
		"这是啥意思呀？大肥鱼，你帮我查查",
		"你帮我看看这个",
		"在吗",
		"你在干嘛",
		"鲸鲸你说啥",
	}
	for _, text := range cases {
		if decision := Judge(GateInput{Text: text, Words: gateWords, OwnerID: "user-1"}); !decision.Addressed {
			t.Fatalf("%q 应该交给她，实际：%s", text, decision.Reason)
		}
	}
}

func TestJudgeIgnored(t *testing.T) {
	cases := []string{
		"今天好热啊",
		"这个菜真不错",
		"我昨天去了趟超市",
	}
	for _, text := range cases {
		if decision := Judge(GateInput{Text: text, Words: gateWords, OwnerID: "user-1"}); decision.Addressed {
			t.Fatalf("%q 不该交给她，实际：%s", text, decision.Reason)
		}
	}
}

func TestJudgeOtherSpeakerWins(t *testing.T) {
	other := &SpeakerMatch{ID: "user-15", Name: "老妈"}
	decision := Judge(GateInput{Text: "大肥鱼这名字挺好玩", Words: gateWords, Speaker: other, OwnerID: "user-1"})
	if decision.Addressed {
		t.Fatalf("别人提到名字不该叫醒她，实际：%s", decision.Reason)
	}
}

func TestJudgeUnknownSpeakerIsTreatedAsOwner(t *testing.T) {
	// 换设备或感冒会让声纹对不上，这时新出现的匿名声音不能被当成别人。
	fresh := &SpeakerMatch{ID: "user-21", IsNew: true}
	decision := Judge(GateInput{Text: "大肥鱼", Words: gateWords, Speaker: fresh, OwnerID: "user-1"})
	if !decision.Addressed {
		t.Fatalf("陌生声音喊名字应该叫醒她，实际：%s", decision.Reason)
	}
}

func TestJudgeAnswersHerQuestion(t *testing.T) {
	decision := Judge(GateInput{Text: "还行吧", Words: gateWords, OwnerID: "user-1", SheAsked: true})
	if !decision.Addressed {
		t.Fatalf("她问完话简短回答应该接，实际：%s", decision.Reason)
	}
	plain := Judge(GateInput{Text: "还行吧", Words: gateWords, OwnerID: "user-1"})
	if plain.Addressed {
		t.Fatalf("她没问问题时不该接，实际：%s", plain.Reason)
	}
}
