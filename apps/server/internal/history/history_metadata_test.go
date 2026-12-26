package history

import (
	"reflect"
	"testing"
	"time"

	"xder-chat-bot/server/internal/domain"
)

type metadataDirectory map[string]domain.SpeakerProfileDetails

func (metadataDirectory) LearnName(string, string) {}
func (metadataDirectory) DisplayName(string) string { return "" }
func (m metadataDirectory) ProfileDetails(id string) (domain.SpeakerProfileDetails, bool) {
	value, ok := m[id]
	return value, ok
}

func TestBuildConversationHistoryWithMetadata(t *testing.T) {
	zone := time.FixedZone("UTC+08:00", 8*3600)
	profiles := metadataDirectory{"user-1": {Name: "小明", Description: "主人的朋友，喜欢夜跑", UpdatedAt: "2026-12-24T21:00:00.000Z"}}
	messages := []domain.Message{
		{ID: "u1", Role: "user", Content: "昨晚聊到的计划", Status: domain.MessageStatusComplete, CreatedAt: "2026-12-24T13:01:02.000Z", SpeakerID: "user-1", SpeakerName: "小明"},
		{ID: "a1", Role: "assistant", Content: "记得", Status: domain.MessageStatusComplete, CreatedAt: "2026-12-24T13:01:03.000Z"},
		{ID: "u2", Role: "user", Content: "我现在在回家的路上", Status: domain.MessageStatusComplete, CreatedAt: "2026-12-24T22:30:05.000Z", SpeakerID: "user-1", SpeakerName: "小明"},
		{ID: "a2", Role: "assistant", Content: "", Status: domain.MessageStatusStreaming, CreatedAt: "2026-12-24T22:30:05.000Z"},
	}
	got := BuildConversationHistoryWithMetadata(messages, "\n", zone, profiles)
	want := []domain.ModelMessage{
		{Role: "user", Content: "[发送时间：2026-12-24 星期四 21:01:02（UTC+08:00）]\n[用户一（小明）] 昨晚聊到的计划"},
		{Role: "assistant", Content: "记得"},
		{Role: "user", Content: "[发送时间：2026-12-25 星期五 06:30:05（UTC+08:00）]\n[系统元数据·当前说话人声纹档案] {\"name\":\"小明\",\"description\":\"主人的朋友，喜欢夜跑\",\"updatedAt\":\"2026-12-25 星期五 05:00:00（UTC+08:00）\"}\n[用户一（小明）] 我现在在回家的路上"},
	}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("BuildConversationHistoryWithMetadata() = %#v, want %#v", got, want)
	}
	if messages[0].Content != "昨晚聊到的计划" || messages[2].Content != "我现在在回家的路上" {
		t.Fatalf("metadata must not mutate stored messages: %#v", messages)
	}
	plain := BuildConversationHistory(messages, "\n")
	if plain[0].Content != "[用户一（小明）] 昨晚聊到的计划" {
		t.Fatalf("content-only history changed: %#v", plain[0])
	}
}

func TestBuildConversationHistoryWithMetadataPlainTextAndInvalidTime(t *testing.T) {
	zone := time.FixedZone("UTC-05:00", -5*3600)
	messages := []domain.Message{
		{Role: "user", Content: "没有时间字段", Status: domain.MessageStatusComplete},
		{Role: "assistant", Content: "好", Status: domain.MessageStatusComplete, CreatedAt: "2026-12-24T22:30:05.000Z"},
		{Role: "user", Content: "现在", Status: domain.MessageStatusComplete, CreatedAt: "2026-12-24T22:30:05.000Z"},
		{Role: "user", Content: "", Status: domain.MessageStatusComplete, CreatedAt: "2026-12-24T22:30:05.000Z"},
	}
	got := BuildConversationHistoryWithMetadata(messages, "\n", zone, nil)
	if got[0].Content != "没有时间字段" {
		t.Fatalf("invalid/missing time must be omitted, got %q", got[0].Content)
	}
	if got[1].Content != "好" {
		t.Fatalf("assistant timestamp must not be presented as a user send time: %q", got[1].Content)
	}
	if got[2].Content != "[发送时间：2026-12-24 星期四 17:30:05（UTC-05:00）]\n现在" {
		t.Fatalf("local timestamp = %q", got[2].Content)
	}
	if got[3].Content != "" {
		t.Fatalf("empty user content must not become metadata-only input: %q", got[3].Content)
	}
}
