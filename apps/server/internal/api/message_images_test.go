package api

import (
	"bytes"
	"encoding/base64"
	"encoding/json"
	"image"
	"image/jpeg"
	"image/png"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"

	"xder-chat-bot/server/internal/domain"
)

func TestDecodeGenerationImages(t *testing.T) {
	frame := image.NewGray(image.Rect(0, 0, 2, 2))
	var p, j bytes.Buffer
	if err := png.Encode(&p, frame); err != nil {
		t.Fatal(err)
	}
	if err := jpeg.Encode(&j, frame, nil); err != nil {
		t.Fatal(err)
	}
	const pngPrefix = "data:image/png;base64,"
	first := pngPrefix + base64.StdEncoding.EncodeToString(p.Bytes())
	second := "data:image/jpeg;base64," + base64.StdEncoding.EncodeToString(j.Bytes())
	want := []string{first, second}
	decode := func(images any, extra map[string]any) (domain.GenerationRequest, error) {
		t.Helper()
		input := map[string]any{"generationId": testUUID(t), "content": "", "images": images}
		for key, value := range extra {
			input[key] = value
		}
		raw, err := json.Marshal(input)
		if err != nil {
			t.Fatal(err)
		}
		return decodeGenerationRequest(raw)
	}
	req, err := decode(want, nil)
	if err != nil || req.MessageType != domain.MessageTypeText || req.Content != "" || !slices.Equal(req.Images, want) {
		t.Fatalf("image-only request failed: %v", err)
	}
	if _, err := decode(want, map[string]any{"content": "比较", "messageType": "text"}); err != nil {
		t.Fatal(err)
	}
	for i, invalid := range []any{
		nil, first, []string{}, []any{nil}, []any{false}, []string{""},
		[]string{first, second, first, second, first},
		[]string{"https://example.invalid/image.png"},
		[]string{strings.Replace(first, "image/png", "image/jpeg", 1)},
		[]string{strings.Replace(first, "image/png", "image/svg+xml", 1)},
		[]string{first + "\n"}, []string{first + "!"},
		[]string{pngPrefix + base64.StdEncoding.EncodeToString(p.Bytes()[:p.Len()-12])},
	} {
		if _, err := decode(invalid, map[string]any{"content": "hi"}); err == nil {
			t.Errorf("accepted invalid image case %d", i)
		}
	}
	for _, mixed := range []map[string]any{
		{"messageType": "voice_message"}, {"messageType": "voice_call"},
		{"messageType": "text", "voice": true}, {"messageType": "text", "voiceMode": "message"},
		{"audioBase64": "AA=="}, {"callId": testUUID(t)}, {"speakerId": "user-1"}, {"speakerName": ""},
	} {
		if _, err := decode(want, mixed); err == nil {
			t.Error("accepted images with voice metadata")
		}
	}
	if messageImageSize(first, p.Len()-1) != 0 {
		t.Error("accepted an image over the remaining byte budget")
	}
}

func TestGenerationImageBodyLimitIsJSONOnly(t *testing.T) {
	path := domain.APIPrefix + "/sessions/" + testUUID(t) + "/generations"
	parse := func(route, mediaType string, size int) error {
		body := strings.NewReader(strings.Repeat(" ", size-2) + "{}")
		request := httptest.NewRequest(http.MethodPost, route, body)
		request.Header.Set("Content-Type", mediaType)
		_, err := preprocessRequestBody(request)
		return err
	}
	if err := parse(path, "application/json", 5<<20); err != nil {
		t.Fatal(err)
	}
	if parse(path, "application/json", (5<<20)+1) == nil || parse(path, "text/plain", 2<<20) == nil ||
		parse(path+"/"+testUUID(t)+"/stop", "application/json", 2<<20) == nil {
		t.Error("body limit escaped the generation JSON route")
	}
}
