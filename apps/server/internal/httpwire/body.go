// Package httpwire contains the strict HTTP body parser shared by the core API
// and native plugin routes. It deliberately mirrors the host's Fastify-era
// media type and size rules so moving a route into a plugin cannot weaken
// validation or change error precedence.
package httpwire

import (
	"context"
	"encoding/json"
	"io"
	"mime"
	"net/http"
	"strings"

	"xder-chat-bot/server/internal/domain"
)

type Kind uint8

const (
	KindNone Kind = iota
	KindJSON
	KindText
	KindBuffer
)

// Body is the already-read and classified request payload.
type Body struct {
	Kind Kind
	Raw  []byte
}

type contextKey struct{}

// WithBody attaches the parsed payload to a request context.
func WithBody(request *http.Request, body *Body) *http.Request {
	return request.WithContext(context.WithValue(request.Context(), contextKey{}, body))
}

// Of returns the parsed body attached by Preprocess.
func Of(request *http.Request) *Body {
	if request != nil {
		if body, ok := request.Context().Value(contextKey{}).(*Body); ok && body != nil {
			return body
		}
	}
	return &Body{Kind: KindNone}
}

func methodHasBody(method string) bool {
	switch strings.ToUpper(method) {
	case http.MethodPost, http.MethodPut, http.MethodPatch, http.MethodDelete, http.MethodOptions, "QUERY":
		return true
	default:
		return false
	}
}

func absent(request *http.Request) bool {
	return len(request.TransferEncoding) == 0 && request.ContentLength == 0
}

const (
	DefaultLimit    int64 = 1 << 20
	AudioLimit      int64 = 8 << 20
	GenerationLimit int64 = 4 << 20
)

func invalid() error { return domain.NewRequestError(http.StatusBadRequest, "Invalid request") }
func tooLarge() error {
	return domain.NewRequestError(http.StatusRequestEntityTooLarge, "Invalid request")
}
func unsupported() error {
	return domain.NewRequestError(http.StatusUnsupportedMediaType, "Invalid request")
}

// Preprocess reads a body-bearing request once. override, when positive,
// replaces the media type's default limit for this route.
func Preprocess(request *http.Request, override int64) (*Body, error) {
	if !methodHasBody(request.Method) {
		return &Body{Kind: KindNone}, nil
	}
	contentTypes := request.Header.Values("Content-Type")
	if len(contentTypes) == 0 {
		if absent(request) {
			return &Body{Kind: KindNone}, nil
		}
		return nil, unsupported()
	}
	if len(contentTypes) != 1 {
		return nil, unsupported()
	}
	mediaType, _, err := mime.ParseMediaType(strings.TrimSpace(contentTypes[0]))
	if err != nil || mediaType == "" {
		return nil, unsupported()
	}
	var kind Kind
	var limit int64
	switch strings.ToLower(mediaType) {
	case "application/json":
		kind, limit = KindJSON, DefaultLimit
	case "text/plain":
		kind, limit = KindText, DefaultLimit
	case "audio/wav":
		kind, limit = KindBuffer, AudioLimit
	default:
		return nil, unsupported()
	}
	if override > 0 {
		limit = override
	}
	if request.ContentLength > limit {
		return nil, tooLarge()
	}
	var raw []byte
	if request.Body != nil {
		raw, err = io.ReadAll(io.LimitReader(request.Body, limit+1))
		if err != nil {
			return nil, invalid()
		}
	}
	if int64(len(raw)) > limit {
		return nil, tooLarge()
	}
	if kind == KindJSON && (len(raw) == 0 || !json.Valid(raw)) {
		return nil, invalid()
	}
	return &Body{Kind: kind, Raw: raw}, nil
}

// JSON returns the raw JSON only for an application/json payload.
func JSON(request *http.Request) ([]byte, error) {
	body := Of(request)
	if body.Kind != KindJSON {
		return nil, invalid()
	}
	return body.Raw, nil
}

// Buffer returns the raw bytes only for an audio/wav payload.
func Buffer(request *http.Request) ([]byte, bool) {
	body := Of(request)
	if body.Kind != KindBuffer {
		return nil, false
	}
	return body.Raw, true
}

// None reports whether the request had no payload at all.
func None(request *http.Request) bool { return Of(request).Kind == KindNone }
