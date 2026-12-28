package api

import (
	"bytes"
	"encoding/base64"
	"encoding/json"
	"image"
	_ "image/jpeg"
	_ "image/png"
	"strings"
)

const (
	maxMessageImages     = 4
	maxMessageImageBytes = 1 << 20
	maxMessageTotalBytes = 3 << 20
	maxMessageImageSide  = 4096
	maxMessagePixels     = 12_000_000
)

// The surrounding JSON object has already been parsed. Read its array one
// element at a time to bound allocations even for an array of tiny values.
func decodeMessageImages(raw json.RawMessage) ([]string, error) {
	decoder := json.NewDecoder(bytes.NewReader(raw))
	if token, err := decoder.Token(); err != nil || token != json.Delim('[') {
		return nil, invalidRequest()
	}
	var images []string
	remaining := maxMessageTotalBytes
	for decoder.More() {
		var url string
		if len(images) == maxMessageImages || decoder.Decode(&url) != nil {
			return nil, invalidRequest()
		}
		size := messageImageSize(url, remaining)
		if size == 0 {
			return nil, invalidRequest()
		}
		remaining -= size
		images = append(images, url)
	}
	if len(images) == 0 {
		return nil, invalidRequest()
	}
	return images, nil
}

// Return the decoded size, or zero for invalid input. Never report raw data
// or decoder errors, which can contain fragments of the supplied image.
func messageImageSize(url string, remaining int) int {
	header, payload, ok := strings.Cut(url, ",")
	if !ok || payload == "" || len(payload) > base64.StdEncoding.EncodedLen(min(maxMessageImageBytes, remaining)) {
		return 0
	}
	var want string
	switch header {
	case "data:image/png;base64":
		want = "png"
	case "data:image/jpeg;base64":
		want = "jpeg"
	default:
		return 0
	}
	// Strict still ignores CR and LF; canonical data URLs allow neither.
	if strings.ContainsAny(payload, "\r\n") {
		return 0
	}
	data, err := base64.StdEncoding.Strict().DecodeString(payload)
	if err != nil || len(data) > maxMessageImageBytes || len(data) > remaining {
		return 0
	}
	config, format, err := image.DecodeConfig(bytes.NewReader(data))
	if err != nil || format != want || config.Width < 1 || config.Height < 1 ||
		config.Width > maxMessageImageSide || config.Height > maxMessageImageSide ||
		config.Width*config.Height > maxMessagePixels {
		return 0
	}
	// Check dimensions before allocating pixels, then reject truncated bodies.
	decoded, format, err := image.Decode(bytes.NewReader(data))
	if err != nil || format != want || decoded.Bounds().Size() != image.Pt(config.Width, config.Height) {
		return 0
	}
	return len(data)
}
