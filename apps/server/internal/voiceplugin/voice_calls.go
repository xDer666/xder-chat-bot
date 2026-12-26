package voiceplugin

import (
	"fmt"
	"net/http"

	"xder-chat-bot/server/internal/domain"
)

func (p *Plugin) handleCreateVoiceCall(writer responseRecorder, request *http.Request) error {
	raw, err := jsonRequestBody(request)
	if err != nil {
		return err
	}
	object, err := decodeJSONObject(raw, "sessionId")
	if err != nil {
		return err
	}
	sessionID := ""
	if sessionRaw, present := object["sessionId"]; present {
		value, err := decodeString(sessionRaw)
		if err != nil || (value != "" && !uuidPattern.MatchString(value)) {
			return invalidRequest()
		}
		sessionID = value
	}
	record, err := p.options.Store.CreateVoiceCallForCharacter(p.characterID, sessionID)
	if err != nil {
		return err
	}
	respondJSON(writer, http.StatusCreated, record)
	return nil
}

func (p *Plugin) handleUpdateVoiceCall(writer responseRecorder, request *http.Request, callID string) error {
	raw, err := jsonRequestBody(request)
	if err != nil {
		return err
	}
	object, err := decodeJSONObject(raw, "status", "sessionId")
	if err != nil {
		return err
	}
	if len(object) == 0 {
		return invalidRequest()
	}
	status := domain.VoiceCallStatus("")
	if statusRaw, present := object["status"]; present {
		value, err := decodeString(statusRaw)
		if err != nil {
			return invalidRequest()
		}
		status = domain.VoiceCallStatus(value)
		switch status {
		case domain.VoiceCallActive, domain.VoiceCallCompleted, domain.VoiceCallCancelled, domain.VoiceCallDeclined, domain.VoiceCallMissed:
		default:
			return invalidRequest()
		}
	}
	sessionID := ""
	if sessionRaw, present := object["sessionId"]; present {
		value, err := decodeString(sessionRaw)
		if err != nil || !uuidPattern.MatchString(value) {
			return invalidRequest()
		}
		sessionID = value
	}
	record, found, err := p.options.Store.UpdateVoiceCallForCharacter(p.characterID, callID, status, sessionID)
	if err != nil {
		return err
	}
	if !found {
		return domain.NewRequestError(http.StatusNotFound, "Voice call not found")
	}
	respondJSON(writer, http.StatusOK, record)
	return nil
}

func (p *Plugin) handleCreateVoiceCallClip(writer responseRecorder, request *http.Request, callID string) error {
	raw, err := jsonRequestBody(request)
	if err != nil {
		return err
	}
	object, err := decodeJSONObject(raw, "role", "kind", "speakerId", "speakerName")
	if err != nil {
		return err
	}
	roleRaw, hasRole := object["role"]
	kindRaw, hasKind := object["kind"]
	if !hasRole || !hasKind {
		return invalidRequest()
	}
	role, err := decodeString(roleRaw)
	if err != nil || (role != "user" && role != "assistant") {
		return invalidRequest()
	}
	kind, err := decodeString(kindRaw)
	if err != nil || (kind != "greeting" && kind != "turn") || (kind == "greeting" && role != "assistant") {
		return invalidRequest()
	}
	speakerID := ""
	if speakerRaw, present := object["speakerId"]; present {
		value, err := decodeString(speakerRaw)
		if err != nil || (value != "" && !speakerIDPattern.MatchString(value)) {
			return invalidRequest()
		}
		speakerID = value
	}
	speakerName := ""
	if nameRaw, present := object["speakerName"]; present {
		value, err := decodeString(nameRaw)
		if err != nil || runeLength(value) > 80 {
			return invalidRequest()
		}
		speakerName = value
	}
	if role != "user" && (speakerID != "" || speakerName != "") {
		return invalidRequest()
	}
	clip, err := p.options.Store.CreateVoiceCallClipForCharacter(p.characterID, callID, role, kind, speakerID, speakerName)
	if err != nil {
		return err
	}
	respondJSON(writer, http.StatusCreated, clip)
	return nil
}

func (p *Plugin) handlePutVoiceCallClipAudio(writer responseRecorder, request *http.Request, clipID string) error {
	audio, isBuffer := bufferRequestBody(request)
	if !isBuffer {
		return domain.NewRequestError(http.StatusBadRequest, "Expected an audio/wav body")
	}
	saved, err := p.audio.SaveWAV(audio)
	if err != nil {
		return domain.NewRequestError(http.StatusBadRequest, err.Error())
	}
	previous, found, err := p.options.Store.ReplaceVoiceCallClipAudioForCharacter(p.characterID, clipID, saved)
	if err != nil {
		p.audio.Remove(saved.ID)
		return fmt.Errorf("api: replace voice call clip audio: %w", err)
	}
	if !found {
		p.audio.Remove(saved.ID)
		return domain.NewRequestError(http.StatusNotFound, "Voice call clip not found")
	}
	if previous != "" {
		p.audio.Remove(previous)
	}
	respondJSON(writer, http.StatusOK, saved)
	return nil
}
