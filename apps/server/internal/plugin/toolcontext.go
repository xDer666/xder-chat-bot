package plugin

import (
	"context"
	"strings"
	"sync"
	"sync/atomic"
)

// Reply mode values a tool may request for the current generation turn. They
// match the mode strings of the SSE replyMode event, so the chat host can
// forward a tool decision to the browser without translating it.
const (
	ReplyModeText  = "text"
	ReplyModeVoice = "voice"
)

// ToolCallContext is host-owned provenance attached to a model tool call. The
// model supplies tool arguments, never these values, so tools can bind an
// operation to the current character, session and voice speaker safely.
type ToolCallContext struct {
	CharacterID string
	SessionID   string
	MessageID   string
	SpeakerID   string
	// ReplyHint is how a tool tells the host how this turn should be answered.
	// The tool knows it just switched the turn to a voice bubble, and neither
	// the model's arguments nor its prose carries a machine-readable signal for
	// that, so it has to travel through the value semantics of this struct: the
	// pointer is shared with the generation that created it, while the struct
	// itself is still passed by value. Nil means this turn did not hand the
	// reply shape to tools (for example a host that skips the tool loop).
	ReplyHint *ReplyHint
}

// ReplyHint carries the reply shape a tool requested for the current turn from
// the tool-execution phase (inside chat/tools.go) to the body phase (the SSE
// event emitter in chat/generations.go).
//
// Tools run and are read from different phases of one turn, so the state is
// mutex-guarded: a future concurrent tool runner must not be able to hand the
// host half a decision.
type ReplyHint struct {
	// decided 让「有没有工具表过态」变成无锁判断：事件循环每收到一包正文都会问
	// 一次，不该为了一个绝大多数回合都是 false 的检查去摸互斥锁。
	decided atomic.Bool
	mu      sync.Mutex
	mode    string
	tone    string
	tool    string
}

// ReplyHintState is one consistent snapshot of a ReplyHint. The zero value
// means no tool requested anything, which is the ordinary text-chat case.
type ReplyHintState struct {
	Mode    string
	Tone    string
	Tool    string
	Decided bool
}

// NewReplyHint creates the empty per-turn hint holder. It never returns nil so
// callers never need a nil check before handing it to a tool.
func NewReplyHint() *ReplyHint { return &ReplyHint{} }

// RequestVoiceMode records that this turn should answer with one synthesized
// voice message. tone is optional performance guidance for the synthesizer and
// never reaches the user or the stored history.
func (h *ReplyHint) RequestVoiceMode(tool, tone string) {
	if h == nil {
		return
	}
	h.mu.Lock()
	defer h.mu.Unlock()
	h.mode = ReplyModeVoice
	h.tone = strings.TrimSpace(tone)
	h.tool = tool
	h.decided.Store(true)
}

// RequestTextMode lets a tool take the choice back within the same turn. No
// tool uses it yet; it exists so the extension point is symmetric and a future
// tool never needs a second field to counteract RequestVoiceMode.
func (h *ReplyHint) RequestTextMode(tool string) {
	if h == nil {
		return
	}
	h.mu.Lock()
	defer h.mu.Unlock()
	h.mode = ReplyModeText
	h.tone = ""
	h.tool = tool
	h.decided.Store(true)
}

// State returns a snapshot of the current request. The undecided fast path takes
// no lock because the hot caller is the delta loop.
func (h *ReplyHint) State() ReplyHintState {
	if h == nil || !h.decided.Load() {
		return ReplyHintState{}
	}
	h.mu.Lock()
	defer h.mu.Unlock()
	return ReplyHintState{Mode: h.mode, Tone: h.tone, Tool: h.tool, Decided: h.mode != ""}
}

// Decided reports whether a tool already chose the reply mode for this turn.
// The host uses it to keep the tool's choice authoritative over the JSON
// control header and legacy 【回复：…】 tags the model may still emit.
func (h *ReplyHint) Decided() bool {
	return h != nil && h.decided.Load()
}

type toolCallContextKey struct{}

func WithToolCallContext(ctx context.Context, scope ToolCallContext) context.Context {
	return context.WithValue(ctx, toolCallContextKey{}, scope)
}

func ToolCallContextFrom(ctx context.Context) (ToolCallContext, bool) {
	if ctx == nil {
		return ToolCallContext{}, false
	}
	scope, ok := ctx.Value(toolCallContextKey{}).(ToolCallContext)
	return scope, ok
}
