package history

import (
	"reflect"
	"testing"

	"xder-chat-bot/server/internal/domain"
)

func TestBuildConversationHistory(t *testing.T) {
	tests := []struct {
		name     string
		messages []domain.Message
		joiner   string
		want     []domain.ModelMessage
	}{
		{
			name: "labels speakers, merges consecutive assistants and skips empty or failed replies",
			messages: []domain.Message{
				{Role: "user", Content: "你好", SpeakerID: "user-1", SpeakerName: "小明"},
				{Role: "user", Content: "喂", SpeakerID: "user-2"},
				{Role: "assistant", Content: "在的", Status: domain.MessageStatusComplete},
				{Role: "assistant", Content: "怎么了", Status: domain.MessageStatusComplete},
				{Role: "assistant", Content: "失败的回复", Status: domain.MessageStatusFailed},
				{Role: "assistant", Content: "", Status: domain.MessageStatusComplete},
				{Role: "user", Content: ""},
				{Role: "assistant", Content: "最后", Status: domain.MessageStatusComplete},
			},
			joiner: "\n",
			want: []domain.ModelMessage{
				{Role: "user", Content: "[用户一（小明）] 你好"},
				{Role: "user", Content: "[用户二] 喂"},
				{Role: "assistant", Content: "在的\n怎么了"},
				{Role: "user", Content: ""},
				{Role: "assistant", Content: "最后"},
			},
		},
		{
			name: "uses a custom joiner for consecutive assistants",
			messages: []domain.Message{
				{Role: "assistant", Content: "第一段", Status: domain.MessageStatusComplete},
				{Role: "assistant", Content: "第二段", Status: domain.MessageStatusStopped},
			},
			joiner: " / ",
			want:   []domain.ModelMessage{{Role: "assistant", Content: "第一段 / 第二段"}},
		},
		{
			name: "keeps an invalid speaker ID empty and still includes its name",
			messages: []domain.Message{
				{Role: "user", Content: "内容", SpeakerID: "not-a-user", SpeakerName: "名字"},
			},
			joiner: "\n",
			want:   []domain.ModelMessage{{Role: "user", Content: "[（名字）] 内容"}},
		},
		{
			name: "treats any non-user role with content as an assistant message",
			messages: []domain.Message{
				{Role: "system", Content: "规则", Status: domain.MessageStatusComplete},
			},
			joiner: "\n",
			want:   []domain.ModelMessage{{Role: "assistant", Content: "规则"}},
		},
		{
			name:     "empty input returns an empty slice",
			messages: nil,
			joiner:   "\n",
			want:     []domain.ModelMessage{},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got := BuildConversationHistory(tt.messages, tt.joiner)
			if !reflect.DeepEqual(got, tt.want) {
				t.Fatalf("BuildConversationHistory() = %#v, want %#v", got, tt.want)
			}
		})
	}
}
