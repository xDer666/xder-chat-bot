package api

import (
	"bytes"
	"encoding/json"
	"errors"
	"io"
	"math"
	"net/http"
	"regexp"
	"strconv"
	"unicode/utf8"

	"xder-chat-bot/server/internal/domain"
)

var (
	uuidPattern      = regexp.MustCompile(`^[0-9a-f]{8}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{12}$`)
	speakerIDPattern = regexp.MustCompile(`^user-[1-9][0-9]*$`)
)

func invalidRequest() error {
	return domain.NewRequestError(http.StatusBadRequest, "Invalid request")
}

func bodyTooLarge() error {
	return domain.NewRequestError(http.StatusRequestEntityTooLarge, "Invalid request")
}

func unsupportedMediaType() error {
	return domain.NewRequestError(http.StatusUnsupportedMediaType, "Invalid request")
}

func decodeJSONObject(raw []byte, allowed ...string) (map[string]json.RawMessage, error) {
	decoder := json.NewDecoder(bytes.NewReader(raw))
	var object map[string]json.RawMessage
	if err := decoder.Decode(&object); err != nil || object == nil {
		return nil, invalidRequest()
	}
	var trailing any
	if err := decoder.Decode(&trailing); err != io.EOF {
		return nil, invalidRequest()
	}
	allow := make(map[string]struct{}, len(allowed))
	for _, key := range allowed {
		allow[key] = struct{}{}
	}
	for key := range object {
		if _, ok := allow[key]; !ok {
			return nil, invalidRequest()
		}
	}
	return object, nil
}

func decodeScalar(raw json.RawMessage) (any, error) {
	decoder := json.NewDecoder(bytes.NewReader(raw))
	decoder.UseNumber()
	var value any
	if err := decoder.Decode(&value); err != nil {
		return nil, err
	}
	var trailing any
	if err := decoder.Decode(&trailing); err != io.EOF {
		return nil, errors.New("trailing JSON value")
	}
	return value, nil
}

func decodeString(raw json.RawMessage) (string, error) {
	value, err := decodeScalar(raw)
	if err != nil {
		return "", err
	}
	text, ok := value.(string)
	if !ok {
		return "", errors.New("expected string")
	}
	return text, nil
}

func decodeBool(raw json.RawMessage) (bool, error) {
	value, err := decodeScalar(raw)
	if err != nil {
		return false, err
	}
	boolean, ok := value.(bool)
	if !ok {
		return false, errors.New("expected boolean")
	}
	return boolean, nil
}

func decodeInteger(raw json.RawMessage, minimum, maximum int64) (int, error) {
	value, err := decodeScalar(raw)
	if err != nil {
		return 0, err
	}
	number, ok := value.(json.Number)
	if !ok {
		return 0, errors.New("expected integer")
	}
	parsed, err := strconv.ParseFloat(number.String(), 64)
	if err != nil || math.IsNaN(parsed) || math.IsInf(parsed, 0) || math.Trunc(parsed) != parsed {
		return 0, errors.New("expected integer")
	}
	if parsed < float64(minimum) || parsed > float64(maximum) {
		return 0, errors.New("integer out of range")
	}
	return int(parsed), nil
}

func runeLength(value string) int {
	return utf8.RuneCountInString(value)
}

func stringWithin(value string, minimum, maximum int) bool {
	length := runeLength(value)
	return length >= minimum && length <= maximum
}

func decodeModelSettingsRequest(raw []byte) (domain.ModelSettingsRequest, error) {
	object, err := decodeJSONObject(raw, "mode", "baseUrl", "model", "apiKey")
	if err != nil {
		return domain.ModelSettingsRequest{}, err
	}
	modeRaw, ok := object["mode"]
	if !ok {
		return domain.ModelSettingsRequest{}, invalidRequest()
	}
	modeText, err := decodeString(modeRaw)
	if err != nil {
		return domain.ModelSettingsRequest{}, invalidRequest()
	}
	switch domain.ModelMode(modeText) {
	case domain.ModelModeMock:
		if len(object) != 1 {
			return domain.ModelSettingsRequest{}, invalidRequest()
		}
		return domain.ModelSettingsRequest{Mode: domain.ModelModeMock}, nil
	case domain.ModelModeOpenAI:
		baseRaw, hasBase := object["baseUrl"]
		modelRaw, hasModel := object["model"]
		if !hasBase || !hasModel {
			return domain.ModelSettingsRequest{}, invalidRequest()
		}
		baseURL, err := decodeString(baseRaw)
		if err != nil {
			return domain.ModelSettingsRequest{}, invalidRequest()
		}
		model, err := decodeString(modelRaw)
		if err != nil {
			return domain.ModelSettingsRequest{}, invalidRequest()
		}
		request := domain.ModelSettingsRequest{
			Mode:    domain.ModelModeOpenAI,
			BaseURL: baseURL,
			Model:   model,
		}
		if keyRaw, present := object["apiKey"]; present {
			apiKey, err := decodeString(keyRaw)
			if err != nil {
				return domain.ModelSettingsRequest{}, invalidRequest()
			}
			request.APIKey = &apiKey
		}
		return request, nil
	default:
		return domain.ModelSettingsRequest{}, invalidRequest()
	}
}

func decodeSessionSettingsRequest(raw []byte) (domain.SessionSettings, error) {
	object, err := decodeJSONObject(raw, "contextWindowTokens")
	if err != nil {
		return domain.SessionSettings{}, err
	}
	rawTokens, ok := object["contextWindowTokens"]
	if !ok {
		return domain.SessionSettings{}, invalidRequest()
	}
	tokens, err := decodeInteger(rawTokens, int64(domain.MinContextWindowTokens), int64(domain.MaxContextWindowTokens))
	if err != nil {
		return domain.SessionSettings{}, invalidRequest()
	}
	return domain.SessionSettings{ContextWindowTokens: tokens}, nil
}

func decodeGenerationRequest(raw []byte) (domain.GenerationRequest, error) {
	object, err := decodeJSONObject(raw, "content", "images", "generationId", "messageType", "voiceReply", "voice", "voiceMode", "callId", "audioBase64", "speakerId", "speakerName")
	if err != nil {
		return domain.GenerationRequest{}, err
	}
	contentRaw, hasContent := object["content"]
	generationRaw, hasGeneration := object["generationId"]
	if !hasContent || !hasGeneration {
		return domain.GenerationRequest{}, invalidRequest()
	}
	imagesRaw, hasImages := object["images"]
	content, err := decodeString(contentRaw)
	if err != nil || runeLength(content) > domain.MessageLimit || (content == "" && !hasImages) {
		return domain.GenerationRequest{}, invalidRequest()
	}
	generationID, err := decodeString(generationRaw)
	if err != nil || !uuidPattern.MatchString(generationID) {
		return domain.GenerationRequest{}, invalidRequest()
	}
	messageType := domain.MessageTypeText
	if typeRaw, present := object["messageType"]; present {
		value, err := decodeString(typeRaw)
		if err != nil {
			return domain.GenerationRequest{}, invalidRequest()
		}
		switch domain.MessageType(value) {
		case domain.MessageTypeText, domain.MessageTypeVoiceMessage, domain.MessageTypeVoiceCall:
			messageType = domain.MessageType(value)
		default:
			return domain.GenerationRequest{}, invalidRequest()
		}
	}
	_, hasMessageType := object["messageType"]
	// Legacy fields remain accepted for older clients; messageType wins if both are sent.
	if voiceRaw, present := object["voice"]; present {
		voice, err := decodeBool(voiceRaw)
		if err != nil || (hasImages && voice) {
			return domain.GenerationRequest{}, invalidRequest()
		}
		if !hasMessageType {
			if voice {
				messageType = domain.MessageTypeVoiceMessage
			} else {
				messageType = domain.MessageTypeText
			}
		}
	}
	if modeRaw, present := object["voiceMode"]; present {
		mode, err := decodeString(modeRaw)
		if err != nil || (mode != "message" && mode != "call") {
			return domain.GenerationRequest{}, invalidRequest()
		}
		if !hasMessageType {
			if mode == "call" {
				messageType = domain.MessageTypeVoiceCall
			} else {
				messageType = domain.MessageTypeVoiceMessage
			}
		}
	}
	request := domain.GenerationRequest{Content: content, GenerationID: generationID, MessageType: messageType}
	if replyRaw, present := object["voiceReply"]; present {
		request.VoiceReply, err = decodeBool(replyRaw)
		if err != nil {
			return domain.GenerationRequest{}, invalidRequest()
		}
	}
	if hasImages {
		if messageType != domain.MessageTypeText || object["voiceMode"] != nil || object["callId"] != nil ||
			object["audioBase64"] != nil || object["speakerId"] != nil || object["speakerName"] != nil {
			return domain.GenerationRequest{}, invalidRequest()
		}
		request.Images, err = decodeMessageImages(imagesRaw)
		if err != nil {
			return domain.GenerationRequest{}, err
		}
		return request, nil
	}
	if callRaw, present := object["callId"]; present {
		callID, err := decodeString(callRaw)
		if err != nil || !uuidPattern.MatchString(callID) || messageType != domain.MessageTypeVoiceCall {
			return domain.GenerationRequest{}, invalidRequest()
		}
		request.CallID = callID
	}
	if audioRaw, present := object["audioBase64"]; present {
		audio, err := decodeString(audioRaw)
		if err != nil || !stringWithin(audio, 1, 2000000) {
			return domain.GenerationRequest{}, invalidRequest()
		}
		request.AudioBase64 = audio
	}
	if speakerRaw, present := object["speakerId"]; present {
		speakerID, err := decodeString(speakerRaw)
		if err != nil || !speakerIDPattern.MatchString(speakerID) {
			return domain.GenerationRequest{}, invalidRequest()
		}
		request.SpeakerID = speakerID
	}
	if nameRaw, present := object["speakerName"]; present {
		speakerName, err := decodeString(nameRaw)
		if err != nil || runeLength(speakerName) > 80 {
			return domain.GenerationRequest{}, invalidRequest()
		}
		request.SpeakerName = speakerName
	}
	return request, nil
}

func decodeVoiceCallEndRequest(raw []byte) (domain.VoiceCallEndRequest, error) {
	object, err := decodeJSONObject(raw, "sessionId", "reason")
	if err != nil {
		return domain.VoiceCallEndRequest{}, err
	}
	request := domain.VoiceCallEndRequest{}
	if sessionRaw, present := object["sessionId"]; present {
		sessionID, err := decodeString(sessionRaw)
		if err != nil || (sessionID != "" && !uuidPattern.MatchString(sessionID)) {
			return domain.VoiceCallEndRequest{}, invalidRequest()
		}
		request.SessionID = sessionID
	}
	reasonRaw, hasReason := object["reason"]
	if !hasReason {
		return domain.VoiceCallEndRequest{}, invalidRequest()
	}
	reason, err := decodeString(reasonRaw)
	if err != nil {
		return domain.VoiceCallEndRequest{}, invalidRequest()
	}
	switch reason {
	case "hangup", "declined", "missed", "cancelled":
		request.Reason = reason
	default:
		return domain.VoiceCallEndRequest{}, invalidRequest()
	}
	return request, nil
}

func decodeVoiceCallRequest(raw []byte) (domain.VoiceCallRequest, error) {
	object, err := decodeJSONObject(raw, "sessionId")
	if err != nil {
		return domain.VoiceCallRequest{}, err
	}
	request := domain.VoiceCallRequest{}
	if sessionRaw, present := object["sessionId"]; present {
		sessionID, err := decodeString(sessionRaw)
		if err != nil || (sessionID != "" && !uuidPattern.MatchString(sessionID)) {
			return domain.VoiceCallRequest{}, invalidRequest()
		}
		request.SessionID = sessionID
	}
	return request, nil
}

func decodeVoiceSpeechRequest(raw []byte) (domain.VoiceSpeechRequest, error) {
	object, err := decodeJSONObject(raw, "text", "instruction", "seed")
	if err != nil {
		return domain.VoiceSpeechRequest{}, err
	}
	textRaw, hasText := object["text"]
	if !hasText {
		return domain.VoiceSpeechRequest{}, invalidRequest()
	}
	text, err := decodeString(textRaw)
	if err != nil || !stringWithin(text, 1, domain.MessageLimit) {
		return domain.VoiceSpeechRequest{}, invalidRequest()
	}
	request := domain.VoiceSpeechRequest{Text: text}
	if instructionRaw, present := object["instruction"]; present {
		instruction, err := decodeString(instructionRaw)
		if err != nil || runeLength(instruction) > 1000 {
			return domain.VoiceSpeechRequest{}, invalidRequest()
		}
		request.Instruction = instruction
	}
	if seedRaw, present := object["seed"]; present {
		seed, err := decodeInteger(seedRaw, 0, 2147483647)
		if err != nil {
			return domain.VoiceSpeechRequest{}, invalidRequest()
		}
		request.Seed = &seed
	}
	return request, nil
}

func decodeVoiceCloneRequest(raw []byte) (domain.VoiceCloneRequest, error) {
	object, err := decodeJSONObject(raw, "refText", "audioBase64", "description")
	if err != nil {
		return domain.VoiceCloneRequest{}, err
	}
	refTextRaw, hasRefText := object["refText"]
	audioRaw, hasAudio := object["audioBase64"]
	if !hasRefText || !hasAudio {
		return domain.VoiceCloneRequest{}, invalidRequest()
	}
	refText, err := decodeString(refTextRaw)
	if err != nil || !stringWithin(refText, 1, 2000) {
		return domain.VoiceCloneRequest{}, invalidRequest()
	}
	audioBase64, err := decodeString(audioRaw)
	if err != nil || !stringWithin(audioBase64, 1, 14000000) {
		return domain.VoiceCloneRequest{}, invalidRequest()
	}
	request := domain.VoiceCloneRequest{
		RefText:     refText,
		AudioBase64: audioBase64,
	}
	if descriptionRaw, present := object["description"]; present {
		description, err := decodeString(descriptionRaw)
		if err != nil || runeLength(description) > 1000 {
			return domain.VoiceCloneRequest{}, invalidRequest()
		}
		request.Description = description
	}
	return request, nil
}
