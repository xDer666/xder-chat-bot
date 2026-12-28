// Package history converts stored chat messages into the model conversation history.
package history

import (
	"encoding/json"
	"fmt"
	"strings"
	"time"

	"xder-chat-bot/server/internal/domain"
)

var weekdayNames = [...]string{"星期日", "星期一", "星期二", "星期三", "星期四", "星期五", "星期六"}

// FormatMessageTimestamp renders a stored UTC timestamp in the server's local
// zone, with an explicit numeric offset and weekday for unambiguous reasoning.
func FormatMessageTimestamp(createdAt string, location *time.Location) string {
	parsed, err := time.Parse(time.RFC3339Nano, createdAt)
	if err != nil {
		return ""
	}
	if location == nil {
		location = time.Local
	}
	local := parsed.In(location)
	return fmt.Sprintf("%s %s %s（UTC%s）", local.Format("2006-01-02"), weekdayNames[local.Weekday()], local.Format("15:04:05"), local.Format("-07:00"))
}

// FormatTimeAnchor renders the one time coordinate a turn gets: the local wall
// clock, plus the previous turn's stamp when the gap is long enough to matter.
// It replaces the per-message stamps in the history, which cost roughly 12k
// tokens on a long session while carrying no extra answer quality.
func FormatTimeAnchor(now time.Time, previous time.Time) string {
	if now.IsZero() {
		return ""
	}
	local := now.In(time.Local)
	text := fmt.Sprintf("[现在 %s %s %s（UTC%s）", local.Format("01-02"), weekdayNames[local.Weekday()], local.Format("15:04"), local.Format("-07:00"))
	if !previous.IsZero() {
		if gap := local.Sub(previous.In(time.Local)); gap > 30*time.Minute {
			text += "，上一轮 " + previous.In(time.Local).Format("01-02 15:04")
		}
	}
	return text + "]"
}

// speakerProfileMetadata builds model-only metadata for the voice turn the
// user is speaking right now. The stored message remains the user's raw text.
// Only public profile fields are read; biometric data never enters prompting.
func speakerProfileMetadata(details domain.SpeakerProfileDetails, location *time.Location) string {
	record := struct {
		Name        string `json:"name"`
		Description string `json:"description"`
		UpdatedAt   string `json:"updatedAt,omitempty"`
	}{Name: details.Name, Description: details.Description}
	if details.UpdatedAt != "" {
		record.UpdatedAt = FormatMessageTimestamp(details.UpdatedAt, location)
	}
	encoded, err := json.Marshal(record)
	if err != nil {
		return ""
	}
	return "[系统元数据·当前说话人声纹档案] " + string(encoded)
}

// UserText keeps image-only turns meaningful in text-only contexts without
// giving memory, compaction or diagnostics access to the attachments.
func UserText(content string, imageCount int) string {
	if imageCount > 0 && strings.TrimSpace(content) == "" {
		return "[图片]"
	}
	return content
}

// BuildConversationHistory converts stored messages into model messages without
// extra metadata. Compaction and memory keep this content-only view.
func BuildConversationHistory(messages []domain.Message, joiner string) []domain.ModelMessage {
	return BuildConversationHistoryWithMetadata(messages, joiner, nil, nil)
}

// BuildConversationHistoryWithMetadata converts stored messages into model
// messages and optionally adds server-only context that is never persisted:
// each original user message gets its recorded send time, and the latest user
// message gets the current speaker's public voiceprint profile so the model can
// see the old impression before revising it. A nil location disables metadata.
func BuildConversationHistoryWithMetadata(messages []domain.Message, joiner string, location *time.Location, speakers domain.SpeakerDirectory) []domain.ModelMessage {
	return buildConversationHistory(messages, joiner, location, speakers, 0)
}

// BuildTextChatHistory opts an ordinary user-initiated chat into the most
// recent four images across the entire unsummarized conversation.
func BuildTextChatHistory(messages []domain.Message, joiner string, location *time.Location, speakers domain.SpeakerDirectory) []domain.ModelMessage {
	return buildConversationHistory(messages, joiner, location, speakers, 4)
}

func buildConversationHistory(messages []domain.Message, joiner string, location *time.Location, speakers domain.SpeakerDirectory, imageLimit int) []domain.ModelMessage {
	lastUserIndex := -1
	imageCount := 0
	for index := range messages {
		if messages[index].Role == "user" {
			lastUserIndex = index
			imageCount += len(messages[index].Images)
		}
	}
	// Older clients could supply audio without setting the voice message type.
	if lastUserIndex >= 0 && (messages[lastUserIndex].Audio != nil || messages[lastUserIndex].CallID != "") {
		imageLimit = 0
	}
	skipImages := max(0, imageCount-imageLimit)
	result := make([]domain.ModelMessage, 0, len(messages))
	for index, message := range messages {
		if message.Role == "user" {
			// Skip oldest attachments, not whole turns: keep captions, message
			// boundaries and the original order even when the cutoff splits a turn.
			skip := min(skipImages, len(message.Images))
			skipImages -= skip
			images := append([]string(nil), message.Images[skip:]...)
			if skip > 0 && strings.TrimSpace(message.Content) != "" {
				message.Content = "[图片]\n" + message.Content
			}
			message.Content = UserText(message.Content, len(message.Images))
			content := message.Content
			if message.SpeakerID != "" {
				label := "[" + domain.SpeakerLabel(message.SpeakerID)
				if message.SpeakerName != "" {
					label += "（" + message.SpeakerName + "）"
				}
				label += "] "
				content = label + message.Content
			}
			// 逐条发送时间已从历史里移除：长会话里几百行时间戳要吃上万 token，
			// 而模型真正需要的只是「现在几点、上一轮隔了多久」，由 FormatTimeAnchor
			// 在每轮末尾注入一条即可。声纹档案仍然只挂在本轮这条消息上。
			if location != nil && index == lastUserIndex && speakers != nil && message.SpeakerID != "" {
				if details, ok := speakers.ProfileDetails(message.SpeakerID); ok {
					if profile := speakerProfileMetadata(details, location); profile != "" {
						content = profile + "\n" + content
					}
				}
			}
			result = append(result, domain.ModelMessage{Role: "user", Content: content, Images: images})
			continue
		}
		if message.Content == "" || message.Status == domain.MessageStatusFailed {
			continue
		}
		if n := len(result); n > 0 && result[n-1].Role == "assistant" {
			result[n-1].Content += joiner + message.Content
			continue
		}
		result = append(result, domain.ModelMessage{Role: "assistant", Content: message.Content})
	}
	return result
}
