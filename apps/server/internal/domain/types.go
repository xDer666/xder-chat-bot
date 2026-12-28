// Package domain holds the API DTOs and the ports shared by the Go backend packages.
// JSON field names must stay compatible with packages/contracts/src/index.ts.
package domain

import (
	"context"
	"encoding/json"
	"fmt"
	"strconv"
	"strings"
)

const (
	APIPrefix              = "/api/v1"
	MessageLimit           = 12000
	DefaultContextWindow   = 100000
	MinContextWindowTokens = 8000
	MaxContextWindowTokens = 2000000
)

// ContextBudgetPercents mirrors contextBudgetPercents in the frontend contract.
var ContextBudgetPercents = struct {
	OutputReserve   int
	CompressTrigger int
	CompactTarget   int
	RecentRaw       int
	Summary         int
	MemoryRecall    int
}{OutputReserve: 8, CompressTrigger: 80, CompactTarget: 60, RecentRaw: 45, Summary: 8, MemoryRecall: 2}

type ModelMode string

const (
	ModelModeMock   ModelMode = "mock"
	ModelModeOpenAI ModelMode = "openai"
)

type MessageStatus string

const (
	MessageStatusStreaming MessageStatus = "streaming"
	MessageStatusComplete  MessageStatus = "complete"
	MessageStatusStopped   MessageStatus = "stopped"
	MessageStatusFailed    MessageStatus = "failed"
)

type Session struct {
	ID          string `json:"id"`
	Title       string `json:"title"`
	UpdatedAt   string `json:"updatedAt"`
	CharacterID string `json:"characterId,omitempty"`
}

const DefaultCharacterID = "00000000-0000-4000-8000-000000000001"

// Character is a persona card. Sessions and installed plugin instances belong
// to exactly one character, which is the isolation boundary for data, tools,
// skills, logs and configuration.
type Character struct {
	ID        string `json:"id"`
	Name      string `json:"name"`
	Slug      string `json:"slug"`
	CreatedAt string `json:"createdAt"`
	UpdatedAt string `json:"updatedAt"`
}

// CharacterPluginBinding is one character's installed copy/config of a plugin
// package. Package code is read-only and shared; bindings are never shared.
type CharacterPluginBinding struct {
	CharacterID string `json:"characterId"`
	PluginID    string `json:"pluginId"`
	Version     string `json:"version"`
	Enabled     bool   `json:"enabled"`
	ConfigJSON  string `json:"-"`
	InstalledAt string `json:"installedAt"`
	UpdatedAt   string `json:"updatedAt"`
}

type MessageAudio struct {
	ID         string `json:"id"`
	DurationMs int    `json:"durationMs"`
}

type Message struct {
	ID          string        `json:"id"`
	Role        string        `json:"role"`
	Content     string        `json:"content"`
	Status      MessageStatus `json:"status"`
	CreatedAt   string        `json:"createdAt"`
	SpeakerID   string        `json:"speakerId,omitempty"`
	SpeakerName string        `json:"speakerName,omitempty"`
	Audio       *MessageAudio `json:"audio,omitempty"`
	// Images are user-provided attachments and are valid only when Role is "user".
	Images []string `json:"images,omitempty"`
	// CallID associates call turns with a voice call record. It is internal:
	// public session details expose call records instead of these raw turns.
	CallID string `json:"-"`
}

type SessionDetail struct {
	Session  Session           `json:"session"`
	Messages []Message         `json:"messages"`
	Calls    []VoiceCallRecord `json:"calls"`
}

// PositionedMessage is a stored message plus its stable SQLite insertion position.
type PositionedMessage struct {
	Message
	Position int
}

type SessionWithPositions struct {
	Session  Session
	Messages []PositionedMessage
}

type SessionSettings struct {
	ContextWindowTokens int `json:"contextWindowTokens"`
}

type ContextSummary struct {
	SummarizedThrough int    `json:"summarizedThrough"`
	Summary           string `json:"summary"`
	SummaryTokens     int    `json:"summaryTokens"`
	SourceModel       string `json:"sourceModel"`
	PromptVersion     string `json:"promptVersion"`
	UpdatedAt         string `json:"updatedAt"`
}

type ContextSummaryInput struct {
	SummarizedThrough int
	Summary           string
	SummaryTokens     int
	SourceModel       string
	PromptVersion     string
}

// ModelSettingsRequest is both the PUT payload and the persisted representation.
// APIKey is nil when absent; an empty or whitespace-only value is stored as no key.
type ModelSettingsRequest struct {
	Mode    ModelMode `json:"mode"`
	BaseURL string    `json:"baseUrl,omitempty"`
	Model   string    `json:"model,omitempty"`
	APIKey  *string   `json:"apiKey,omitempty"`
}

type ModelSettings struct {
	Mode      ModelMode `json:"mode"`
	BaseURL   string    `json:"baseUrl,omitempty"`
	Model     string    `json:"model,omitempty"`
	HasAPIKey bool      `json:"hasApiKey"`
}

type Status struct {
	Mode ModelMode `json:"mode"`
}

// MessageType tells the model what kind of incoming message it is handling:
// a text message, an asynchronous voice message (语音条), or a live voice call.
type MessageType string

const (
	MessageTypeText         MessageType = "text"
	MessageTypeVoiceMessage MessageType = "voice_message"
	MessageTypeVoiceCall    MessageType = "voice_call"
)

type GenerationRequest struct {
	Content string `json:"content"`
	// Images are accepted for text generations and become attachments on the user message.
	Images       []string    `json:"images,omitempty"`
	GenerationID string      `json:"generationId"`
	MessageType  MessageType `json:"messageType,omitempty"`
	VoiceReply   bool        `json:"voiceReply,omitempty"`
	CallID       string      `json:"callId,omitempty"`
	AudioBase64  string      `json:"audioBase64,omitempty"`
	SpeakerID    string      `json:"speakerId,omitempty"`
	SpeakerName  string      `json:"speakerName,omitempty"`
}

type StopResult struct {
	Stopping bool `json:"stopping"`
}

// ChatEvent is serialized as one `event: chat` SSE frame.
// Text is a pointer so a delta event always contains `text`, even when empty.
type ChatEvent struct {
	Type        string    `json:"type"`
	User        *Message  `json:"user,omitempty"`
	Instruction *string   `json:"instruction,omitempty"`
	Mode        *string   `json:"mode,omitempty"`
	Assistant   *Message  `json:"assistant,omitempty"`
	Text        *string   `json:"text,omitempty"`
	Message     *Message  `json:"message,omitempty"`
	Messages    []Message `json:"messages,omitempty"`
}

type VoiceEngineState string

const (
	VoiceStateMissing  VoiceEngineState = "missing"
	VoiceStateStopped  VoiceEngineState = "stopped"
	VoiceStateStarting VoiceEngineState = "starting"
	VoiceStateLoading  VoiceEngineState = "loading"
	VoiceStateReady    VoiceEngineState = "ready"
	VoiceStateError    VoiceEngineState = "error"
)

type VoiceServiceStatus struct {
	State   VoiceEngineState `json:"state"`
	Message string           `json:"message,omitempty"`
}

type VoiceDefaults struct {
	Instruction string `json:"instruction"`
	Seed        int    `json:"seed"`
	VoiceID     string `json:"voiceId,omitempty"`
}

type VoiceStatus struct {
	Breeze   VoiceServiceStatus `json:"breeze"`
	ASR      VoiceServiceStatus `json:"asr"`
	Defaults VoiceDefaults      `json:"defaults"`
}

type VoiceTranscription struct {
	Text        string `json:"text"`
	ElapsedMs   int    `json:"elapsedMs"`
	SpeakerID   string `json:"speakerId,omitempty"`
	SpeakerName string `json:"speakerName,omitempty"`
	// Emotion 和 Event 是转写模型一次识别顺带给出的语气与声音事件，
	// 只回有信息量的值：中性语气和普通的「在说话」都不回，省得调用方再判一遍。
	Emotion string `json:"emotion,omitempty"`
	Event   string `json:"event,omitempty"`
	// Addressed 只在通话模式（请求带 gate=1）时出现：
	// true 表示这段该交给她，false 表示听起来不是跟她说的，客户端应安静丢掉。
	// 语音条由用户自己按开关，不带这个字段。
	Addressed *bool `json:"addressed,omitempty"`
	// PrefixMerged 表示这段已经接上了之前没说给她听的前半句，Text 就是合并后的整句。
	PrefixMerged bool   `json:"prefixMerged,omitempty"`
	GateReason   string `json:"gateReason,omitempty"`
}

type VoiceSpeechRequest struct {
	Text        string `json:"text"`
	Instruction string `json:"instruction,omitempty"`
	Seed        *int   `json:"seed,omitempty"`
}

type VoiceCloneRequest struct {
	RefText     string `json:"refText"`
	AudioBase64 string `json:"audioBase64"`
	Description string `json:"description,omitempty"`
}

type VoiceCloneResult struct {
	VoiceID string `json:"voiceId"`
}

// VoiceCallRequest is the optional body for POST /voice/call-request. The
// decision call is answered in context by the model and never persisted as a
// chat message.
type VoiceCallRequest struct {
	SessionID string `json:"sessionId,omitempty"`
}

// VoiceCallEndRequest reports how an outgoing call ended so the companion can
// be told in hidden model context on her next turn.
type VoiceCallEndRequest struct {
	SessionID string `json:"sessionId,omitempty"`
	Reason    string `json:"reason"`
}

// VoiceCallDecision is the companion's answer to an incoming voice call:
// Decision is "accept" or "reject"; Reply is the line she says (a greeting
// when accepting, a short reason when rejecting).
type VoiceCallDecision struct {
	Decision string `json:"decision"`
	Reply    string `json:"reply"`
	Tone     string `json:"tone,omitempty"`
}

type VoiceCallStatus string

const (
	VoiceCallRinging   VoiceCallStatus = "ringing"
	VoiceCallActive    VoiceCallStatus = "active"
	VoiceCallCompleted VoiceCallStatus = "completed"
	VoiceCallCancelled VoiceCallStatus = "cancelled"
	VoiceCallDeclined  VoiceCallStatus = "declined"
	VoiceCallMissed    VoiceCallStatus = "missed"
)

// VoiceCallClip is one playable turn inside a voice call. The greeting is an
// assistant clip; every later user utterance and assistant reply follows in
// chronological order. Only clips whose WAV has been stored are returned.
type VoiceCallClip struct {
	ID          string        `json:"id"`
	Role        string        `json:"role"`
	Kind        string        `json:"kind"`
	CreatedAt   string        `json:"createdAt"`
	SpeakerID   string        `json:"speakerId,omitempty"`
	SpeakerName string        `json:"speakerName,omitempty"`
	Audio       *MessageAudio `json:"audio,omitempty"`
}

// VoiceCallRecord is the single chat bubble representing one dial attempt.
// SessionID stays empty until a brand-new conversation acquires its first
// utterance; the record is then attached and becomes visible in that chat.
type VoiceCallRecord struct {
	ID          string          `json:"id"`
	SessionID   string          `json:"sessionId,omitempty"`
	Status      VoiceCallStatus `json:"status"`
	StartedAt   string          `json:"startedAt"`
	ConnectedAt string          `json:"-"`
	EndedAt     string          `json:"endedAt,omitempty"`
	DurationMs  int             `json:"durationMs"`
	Clips       []VoiceCallClip `json:"clips"`
}

type MemoryStatus struct {
	Enabled   bool   `json:"enabled"`
	Available bool   `json:"available"`
	URL       string `json:"url"`
}

type ErrorResponse struct {
	Error string `json:"error"`
}

// RequestError maps a domain failure to an HTTP status. Handlers use errors.As.
type RequestError struct {
	StatusCode int
	Message    string
}

func (e *RequestError) Error() string          { return e.Message }
func (e *RequestError) DiagnosticName() string { return "RequestError" }
func (e *RequestError) DiagnosticFields() map[string]any {
	return map[string]any{"statusCode": e.StatusCode}
}

func NewRequestError(status int, message string) error {
	return &RequestError{StatusCode: status, Message: message}
}

// ModelMessage is one message sent to the language model.
type ModelMessage struct {
	Role    string `json:"role"`
	Content string `json:"content"`
	// Images are carried only by user-role prompts and encoded by the model adapter.
	Images     []string        `json:"-"`
	ToolCalls  []ModelToolCall `json:"tool_calls,omitempty"`
	ToolCallID string          `json:"tool_call_id,omitempty"`
}

// ModelToolSpec describes one function tool offered to an OpenAI-compatible
// model. Parameters is a JSON Schema object. Handlers stay in the host plugin
// registry and are never serialized to the model or browser.
type ModelToolSpec struct {
	Name        string
	Description string
	Parameters  json.RawMessage
}

// ModelToolCall is one fully assembled function call returned by the model.
type ModelToolCall struct {
	ID       string `json:"id"`
	Type     string `json:"type"`
	Function struct {
		Name      string `json:"name"`
		Arguments string `json:"arguments"`
	} `json:"function"`
}

// ToolStreamResult is the final content and any function calls produced by
// one model completion round with tools enabled.
type ToolStreamResult struct {
	Content   string
	ToolCalls []ModelToolCall
}

// ModelStream streams text deltas synchronously. Returning a non-nil error
// aborts the stream; cancellation is delivered through ctx.
type ModelStream interface {
	Stream(ctx context.Context, messages []ModelMessage, emit func(delta string) error) error
	// Observe returns a copy of this stream that reports each upstream attempt.
	Observe(observer ModelObserver) ModelStream
}

// ToolModelStream is an optional capability of a model adapter. Adapters that
// do not implement it continue to use the text-only ModelStream path.
type ToolModelStream interface {
	StreamWithTools(ctx context.Context, messages []ModelMessage, tools []ModelToolSpec, emit func(delta string) error) (ToolStreamResult, error)
}

// ModelAttemptObservation mirrors ModelAttemptObservation in src/model.ts.
// Pointer fields are omitted when the attempt failed before receiving a response.
type ModelAttemptObservation struct {
	Kind            string  `json:"kind"`
	Attempt         int     `json:"attempt"`
	ReasoningEffort *string `json:"reasoningEffort"`
	DurationMs      float64 `json:"durationMs"`
	Status          *int    `json:"status,omitempty"`
	OK              *bool   `json:"ok,omitempty"`
	MediaType       *string `json:"mediaType,omitempty"`
	HasBody         *bool   `json:"hasBody,omitempty"`
	Error           any     `json:"error,omitempty"`
}

type ModelObserver func(ModelAttemptObservation)

// ModelUsage is the token accounting one OpenAI-compatible provider reported for
// one completion. 它是唯一可信的用量来源：本地 EstimateTokens 是保守口径（实测
// 比上游报的多约三分之一），既算不准成本，也看不出 prompt 前缀缓存有没有命中。
type ModelUsage struct {
	PromptTokens     int
	CompletionTokens int
	TotalTokens      int
	// CachedTokens 是输入里命中上游前缀缓存的部分。它和 PromptTokens 的比值就是
	// 缓存命中率：命中率掉到 0 说明请求前缀被改坏了（例如每轮都变的内容被塞到了
	// 提示词最前面），这是线上唯一能直接看到「缓存没生效」的证据。
	CachedTokens int
}

// ModelUsageReport 汇总一次生成里所有补全轮次的真实用量。一次生成可能因为工具
// 循环连发几轮，每轮各有一份 usage，所以这里是累加值而不是最后一轮的值。
type ModelUsageReport struct {
	Usage  ModelUsage
	Rounds int
	// FirstPromptTokens 只算第一轮的输入。本地估算只覆盖第一轮请求（拟合后的
	// messages，不含工具 schema），估算偏差只能拿它来对比。
	FirstPromptTokens int
	// StreamOptionsDropped 表示这一轮没有向上游要 usage：上游拒绝过
	// stream_options，或者这个 endpoint 已经被记为不支持，只能退回本地估算。
	StreamOptionsDropped bool
}

// UsageReporter is an optional capability of a model adapter: 上游的 usage 帧只在
// 流末尾出现，而 Stream 的返回值只有 error，所以用可选接口把「这一轮的真实用量」
// 留给调用方按需读取，而不是改 ModelStream 的签名、把所有假实现和 mock 都逼着改
// 一遍。未实现的适配器（例如 mock）就拿不到真实数字，表现为 Rounds == 0。
type UsageReporter interface {
	UsageReport() ModelUsageReport
}

// DiagnosticError lets an error contribute structured, redaction-safe fields
// to local diagnostics without making diagnostics import domain packages.
type DiagnosticError interface {
	error
	DiagnosticName() string
	DiagnosticFields() map[string]any
}

// VoiceAudioStorage stores WAV attachments outside SQLite.
type VoiceAudioStorage interface {
	SaveWAV(wav []byte) (MessageAudio, error)
	Remove(id string)
}

// SpeakerProfileDetails is the human-readable, non-biometric part of one
// voiceprint profile. Embeddings, samples, aliases and storage paths are
// deliberately absent so this can be included in model context.
type SpeakerProfileDetails struct {
	Name        string
	Description string
	UpdatedAt   string
}

// SpeakerDirectory is the best-effort local voiceprint directory used by chat.
type SpeakerDirectory interface {
	LearnName(speakerID, text string)
	DisplayName(speakerID string) string
	ProfileDetails(speakerID string) (SpeakerProfileDetails, bool)
}

// RememberedTurn is one completed user/assistant turn to persist in memory.
type RememberedTurn struct {
	SessionID           string
	CreatedAt           string
	UserMessageID       string
	AssistantMessageIDs []string
	UserText            string
	AssistantText       string
}

type MemoryRecallStatus string

const (
	MemoryRecallDisabled   MemoryRecallStatus = "disabled"
	MemoryRecallEmptyQuery MemoryRecallStatus = "empty-query"
	MemoryRecallCooldown   MemoryRecallStatus = "cooldown"
	MemoryRecallEmpty      MemoryRecallStatus = "empty"
	MemoryRecallHit        MemoryRecallStatus = "hit"
	MemoryRecallFailed     MemoryRecallStatus = "failed"
)

// MemoryRecallResult is the detailed result used by turn diagnostics.
type MemoryRecallResult struct {
	Text       string
	Status     MemoryRecallStatus
	DurationMs float64
	HTTPStatus *int
	Error      any
}

type MemoryWriteResult struct {
	OK          bool
	Status      string // disabled, empty, failed, stored
	DurationMs  float64
	HTTPStatus  *int
	ContentHash string
	Error       any
}

// MemoryService is the local XDer Memory adapter boundary.
type MemoryService interface {
	Enabled() bool
	Recall(ctx context.Context, sessionID, query string) (string, error)
	RecallDetailed(ctx context.Context, sessionID, query string) (MemoryRecallResult, error)
	Remember(turn RememberedTurn) (bool, error)
	RememberDetailed(turn RememberedTurn) (MemoryWriteResult, error)
	Status(ctx context.Context) MemoryStatus
	Shutdown()
}

// ContextStore is the portion of the SQLite store used by context compaction.
type ContextStore interface {
	GetSessionWithPositions(id string) (*SessionWithPositions, error)
	GetSessionSettings(id string) (SessionSettings, error)
	GetContextSummary(id string) (*ContextSummary, error)
	SaveContextSummary(id string, summary ContextSummaryInput) (bool, error)
}

// GenerationStore is the portion of the SQLite store used by the chat engine.
type GenerationStore interface {
	ContextStore
	HasMessage(id string) (bool, error)
	StartGeneration(sessionID, generationID, content string, audio *MessageAudio, speakerID, speakerName, callID string, images ...string) (Message, Message, error)
	FinishGeneration(sessionID string, messages []Message) error
}

// ContextCompactionEvent mirrors ContextCompactionEvent in src/contextWindow.ts.
// Not every field is meaningful for each Type (started, finished, failed).
type ContextCompactionEvent struct {
	Type          string
	SessionID     string
	GenerationID  string
	ModelName     string
	Changed       bool
	Reason        string
	Passes        int
	DurationMs    float64
	Boundary      *int
	SummaryTokens *int
	Error         any
}

type ContextCompactionObserver func(ContextCompactionEvent)

// ContextCompactionTrace carries the generation metadata and observer for one
// background compaction invocation.
type ContextCompactionTrace struct {
	GenerationID string
	OnEvent      ContextCompactionObserver
}

// DiagnosticModelInfo is the safe model summary stored in diagnostics.
// It never contains an API key.
type DiagnosticModelInfo struct {
	Mode      string `json:"mode"`
	Name      string `json:"name"`
	BaseURL   string `json:"baseUrl,omitempty"`
	HasAPIKey *bool  `json:"hasApiKey,omitempty"`
}

type GenerationDiagnosticContext struct {
	RequestID string
	Model     DiagnosticModelInfo
}

// MessageRecord is the lightweight lookup used when replacing a message's audio.
type MessageRecord struct {
	ID      string
	Role    string
	AudioID string
}

var chineseDigits = [...]string{"零", "一", "二", "三", "四", "五", "六", "七", "八", "九"}

// SpeakerLabel mirrors speakerLabel in packages/contracts: user-1 -> 用户一.
func SpeakerLabel(speakerID string) string {
	if !strings.HasPrefix(speakerID, "user-") {
		return ""
	}
	numeric := strings.TrimPrefix(speakerID, "user-")
	if numeric == "" || strings.HasPrefix(numeric, "0") {
		return ""
	}
	for _, r := range numeric {
		if r < '0' || r > '9' {
			return ""
		}
	}
	n, err := strconv.Atoi(numeric)
	if err != nil || n < 1 {
		return ""
	}
	if n < 10 {
		return "用户" + chineseDigits[n]
	}
	if n < 20 {
		rest := n % 10
		if rest == 0 {
			return "用户十"
		}
		return "用户十" + chineseDigits[rest]
	}
	if n < 100 {
		tens := n / 10
		rest := n % 10
		if rest == 0 {
			return fmt.Sprintf("用户%s十", chineseDigits[tens])
		}
		return fmt.Sprintf("用户%s十%s", chineseDigits[tens], chineseDigits[rest])
	}
	return fmt.Sprintf("用户%d", n)
}
