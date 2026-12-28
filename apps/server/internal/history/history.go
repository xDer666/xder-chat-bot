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
			if location != nil && strings.TrimSpace(message.Content) != "" {
				prefixes := make([]string, 0, 2)
				if stamp := FormatMessageTimestamp(message.CreatedAt, location); stamp != "" {
					prefixes = append(prefixes, "[发送时间："+stamp+"]")
				}
				if index == lastUserIndex && speakers != nil && message.SpeakerID != "" {
					if details, ok := speakers.ProfileDetails(message.SpeakerID); ok {
						if profile := speakerProfileMetadata(details, location); profile != "" {
							prefixes = append(prefixes, profile)
						}
					}
				}
				if len(prefixes) > 0 {
					content = strings.Join(prefixes, "\n") + "\n" + content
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
