package plugin

import "context"

// ToolCallContext is host-owned provenance attached to a model tool call. The
// model supplies tool arguments, never these values, so tools can bind an
// operation to the current character, session and voice speaker safely.
type ToolCallContext struct {
	CharacterID string
	SessionID   string
	MessageID   string
	SpeakerID   string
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
