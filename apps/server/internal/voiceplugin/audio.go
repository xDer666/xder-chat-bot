package voiceplugin

import (
	"fmt"
	"net/http"
	"regexp"
	"strconv"
	"strings"

	"xder-chat-bot/server/internal/domain"
)

var byteRangePattern = regexp.MustCompile(`^bytes=([0-9]*)-([0-9]*)$`)

func parseByteRange(header string, size int) (int, int, bool) {
	match := byteRangePattern.FindStringSubmatch(strings.TrimSpace(header))
	if match == nil || size <= 0 {
		return 0, 0, false
	}
	startText, endText := match[1], match[2]
	if startText == "" && endText == "" {
		return 0, 0, false
	}
	const maxSafeInteger = uint64(9007199254740991)
	parseSafe := func(text string) (uint64, bool) {
		value, err := strconv.ParseUint(text, 10, 64)
		if err != nil || value > maxSafeInteger {
			return 0, false
		}
		return value, true
	}
	if startText == "" {
		suffix, ok := parseSafe(endText)
		if !ok || suffix == 0 {
			return 0, 0, false
		}
		start := 0
		if suffix < uint64(size) {
			start = size - int(suffix)
		}
		return start, size - 1, true
	}
	start, ok := parseSafe(startText)
	if !ok || start >= uint64(size) {
		return 0, 0, false
	}
	var end uint64
	if endText == "" {
		end = uint64(size - 1)
	} else {
		end, ok = parseSafe(endText)
		if !ok || end < start {
			return 0, 0, false
		}
	}
	if end >= uint64(size) {
		end = uint64(size - 1)
	}
	return int(start), int(end), true
}

func (p *Plugin) handlePutMessageAudio(writer responseRecorder, request *http.Request, messageID string) error {
	record, err := p.options.Store.GetMessageRecord(messageID)
	if err != nil {
		return fmt.Errorf("api: get message record: %w", err)
	}
	if record == nil {
		return domain.NewRequestError(http.StatusNotFound, "Message not found")
	}
	if record.Role != "assistant" {
		return domain.NewRequestError(http.StatusBadRequest, "Only an assistant message can receive voice output")
	}
	owner, err := p.options.Store.MessageCharacterID(messageID)
	if err != nil {
		return fmt.Errorf("api: resolve message character: %w", err)
	}
	if owner != p.characterID {
		return domain.NewRequestError(http.StatusNotFound, "Message not found")
	}
	audio, isBuffer := bufferRequestBody(request)
	if !isBuffer {
		return domain.NewRequestError(http.StatusBadRequest, "Expected an audio/wav body")
	}
	saved, err := p.audio.SaveWAV(audio)
	if err != nil {
		return domain.NewRequestError(http.StatusBadRequest, err.Error())
	}
	previous, found, err := p.options.Store.ReplaceMessageAudio(messageID, saved)
	if err != nil {
		p.audio.Remove(saved.ID)
		return fmt.Errorf("api: replace message audio: %w", err)
	}
	if !found {
		p.audio.Remove(saved.ID)
		return domain.NewRequestError(http.StatusNotFound, "Message not found")
	}
	if previous != "" {
		p.audio.Remove(previous)
	}
	respondJSON(writer, http.StatusOK, saved)
	return nil
}

func (p *Plugin) handleGetVoiceAudio(writer responseRecorder, request *http.Request, audioID string) error {
	audio, found, err := p.audio.Read(audioID)
	if err != nil {
		return fmt.Errorf("api: read voice audio: %w", err)
	}
	if !found {
		return domain.NewRequestError(http.StatusNotFound, "Voice audio not found")
	}
	header := writer.Header()
	header.Set("Accept-Ranges", "bytes")
	header.Set("Cache-Control", "private, max-age=3600")
	header.Set("Content-Type", "audio/wav")
	size := len(audio)

	rangeValues := request.Header.Values("Range")
	rangeHeader := ""
	if len(rangeValues) > 0 {
		rangeHeader = strings.Join(rangeValues, ", ")
	}
	if rangeHeader == "" {
		header.Set("Content-Length", strconv.Itoa(size))
		writer.WriteHeader(http.StatusOK)
		_, _ = writer.Write(audio)
		return nil
	}
	start, end, ok := parseByteRange(rangeHeader, size)
	if !ok {
		header.Set("Content-Range", fmt.Sprintf("bytes */%d", size))
		header.Set("Content-Length", "0")
		writer.WriteHeader(http.StatusRequestedRangeNotSatisfiable)
		return nil
	}
	header.Set("Content-Range", fmt.Sprintf("bytes %d-%d/%d", start, end, size))
	header.Set("Content-Length", strconv.Itoa(end-start+1))
	writer.WriteHeader(http.StatusPartialContent)
	_, _ = writer.Write(audio[start : end+1])
	return nil
}
