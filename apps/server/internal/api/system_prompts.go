package api

import (
	"fmt"
	"net/http"
	"strings"

	"xder-chat-bot/server/internal/domain"
)

func (s *Server) checkedPromptCharacter(characterID string) error {
	if !uuidPattern.MatchString(strings.ToLower(characterID)) { return invalidRequest() }
	character, err := s.store.GetCharacter(characterID)
	if err != nil { return fmt.Errorf("api: get prompt character: %w", err) }
	if character == nil { return domain.NewRequestError(http.StatusNotFound, "Character not found") }
	return nil
}

func (s *Server) handleGetSystemPrompts(writer http.ResponseWriter, characterID string) error {
	if err := s.checkedPromptCharacter(characterID); err != nil { return err }
	settings, err := s.prompts.Get(characterID)
	if err != nil { return fmt.Errorf("api: read system prompts: %w", err) }
	respondJSON(writer, http.StatusOK, settings)
	return nil
}

func (s *Server) handlePutSystemPrompts(writer http.ResponseWriter, request *http.Request, characterID string) error {
	if err := s.checkedPromptCharacter(characterID); err != nil { return err }
	raw, err := jsonRequestBody(request)
	if err != nil { return err }
	object, err := decodeJSONObject(raw, "corePrompt", "bubblePrompt")
	if err != nil { return err }
	coreRaw, hasCore := object["corePrompt"]
	bubbleRaw, hasBubble := object["bubblePrompt"]
	if !hasCore || !hasBubble { return invalidRequest() }
	core, coreErr := decodeString(coreRaw)
	bubble, bubbleErr := decodeString(bubbleRaw)
	if coreErr != nil || bubbleErr != nil { return invalidRequest() }
	settings, err := s.prompts.Update(characterID, core, bubble)
	if err != nil { return domain.NewRequestError(http.StatusBadRequest, err.Error()) }
	respondJSON(writer, http.StatusOK, settings)
	return nil
}
