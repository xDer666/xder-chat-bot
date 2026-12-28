package api

import (
	"context"
	"encoding/json"
	"io"
	"mime"
	"net/http"
	"strings"

	"xder-chat-bot/server/internal/domain"
)

type parsedBodyKind uint8

const (
	bodyNone parsedBodyKind = iota
	bodyJSON
	bodyText
	bodyBuffer
)

// parsedBody is the result of the global content-type parser stage. Fastify
// runs this stage before route validation and handlers for every body-bearing
// method, so unsupported media types and malformed JSON win over handler errors.
type parsedBody struct {
	kind parsedBodyKind
	raw  []byte
}

type parsedBodyContextKey struct{}

func withParsedBody(request *http.Request, body *parsedBody) *http.Request {
	return request.WithContext(context.WithValue(request.Context(), parsedBodyContextKey{}, body))
}

func requestBody(request *http.Request) *parsedBody {
	if request != nil {
		if body, ok := request.Context().Value(parsedBodyContextKey{}).(*parsedBody); ok && body != nil {
			return body
		}
	}
	return &parsedBody{kind: bodyNone}
}

func requestMethodHasBody(method string) bool {
	switch strings.ToUpper(method) {
	case http.MethodPost, http.MethodPut, http.MethodPatch, http.MethodDelete, http.MethodOptions, "QUERY":
		return true
	default:
		return false
	}
}

func bodyIsAbsent(request *http.Request) bool {
	return len(request.TransferEncoding) == 0 && request.ContentLength == 0
}

// requestBodyLimitOverride mirrors the route-level bodyLimit option in
// app.ts. Routes without an explicit option use each content-type parser's
// own limit (1 MiB JSON/text, 8 MiB audio/wav).
func requestBodyLimitOverride(method, path string) int64 {
	if !strings.EqualFold(method, http.MethodPost) {
		return 0
	}
	rest := strings.TrimPrefix(path, domain.APIPrefix)
	if !strings.HasPrefix(rest, "/") {
		return 0
	}
	segments := strings.Split(strings.TrimPrefix(rest, "/"), "/")
	if len(segments) == 3 && segments[0] == "sessions" && segments[1] != "" && segments[2] == "generations" {
		return generationBodyLimit
	}
	return 0
}

func readBoundedBody(request *http.Request, limit int64) ([]byte, error) {
	if request.ContentLength > limit {
		return nil, bodyTooLarge()
	}
	if request.Body == nil {
		return []byte{}, nil
	}
	data, err := io.ReadAll(io.LimitReader(request.Body, limit+1))
	if err != nil {
		return nil, invalidRequest()
	}
	if int64(len(data)) > limit {
		return nil, bodyTooLarge()
	}
	return data, nil
}

// preprocessRequestBody implements Fastify's built-in content-type stage for
// this API: application/json (JSON value or 400), text/plain (string),
// audio/wav (Buffer with 8 MiB limit), 415 for any other media type, and an
// unparsed body only when a body-bearing method has no payload at all.
func preprocessRequestBody(request *http.Request) (*parsedBody, error) {
	if !requestMethodHasBody(request.Method) {
		return &parsedBody{kind: bodyNone}, nil
	}
	contentTypes := request.Header.Values("Content-Type")
	if len(contentTypes) == 0 {
		if bodyIsAbsent(request) {
			return &parsedBody{kind: bodyNone}, nil
		}
		return nil, unsupportedMediaType()
	}
	if len(contentTypes) != 1 {
		return nil, unsupportedMediaType()
	}
	mediaType, _, err := mime.ParseMediaType(strings.TrimSpace(contentTypes[0]))
	if err != nil || mediaType == "" {
		return nil, unsupportedMediaType()
	}
	mediaType = strings.ToLower(mediaType)

	var kind parsedBodyKind
	var parserLimit int64
	switch mediaType {
	case "application/json":
		kind = bodyJSON
		parserLimit = defaultJSONBodyLimit
		if override := requestBodyLimitOverride(request.Method, request.URL.Path); override > 0 {
			parserLimit = override
		}
	case "text/plain":
		kind = bodyText
		parserLimit = defaultJSONBodyLimit
	case "audio/wav":
		kind = bodyBuffer
		parserLimit = voiceBodyLimit
	default:
		return nil, unsupportedMediaType()
	}
	raw, err := readBoundedBody(request, parserLimit)
	if err != nil {
		return nil, err
	}
	if kind == bodyJSON && (len(raw) == 0 || !json.Valid(raw)) {
		return nil, invalidRequest()
	}
	return &parsedBody{kind: kind, raw: raw}, nil
}

// jsonRequestBody returns the raw JSON only for a parsed application/json
// body. A string or Buffer body fails the object schema exactly like Fastify
// validation does (400 Invalid request).
func jsonRequestBody(request *http.Request) ([]byte, error) {
	body := requestBody(request)
	if body.kind != bodyJSON {
		return nil, invalidRequest()
	}
	return body.raw, nil
}

// bufferRequestBody mirrors Buffer.isBuffer(request.body) after the audio/wav
// buffer parser.
func bufferRequestBody(request *http.Request) ([]byte, bool) {
	body := requestBody(request)
	if body.kind != bodyBuffer {
		return nil, false
	}
	return body.raw, true
}
