package api

import (
	"errors"
	"fmt"
	"net/http"

	"xder-chat-bot/server/internal/approval"
	"xder-chat-bot/server/internal/domain"
)

func (s *Server) handleListToolApprovals(writer http.ResponseWriter, characterID string) error {
	character, err := s.store.GetCharacter(characterID)
	if err != nil {
		return fmt.Errorf("api: get character: %w", err)
	}
	if character == nil {
		return domain.NewRequestError(http.StatusNotFound, "Character not found")
	}
	respondJSON(writer, http.StatusOK, map[string]any{"approvals": s.approvals.Pending(character.ID)})
	return nil
}

func (s *Server) handleDecideToolApproval(writer http.ResponseWriter, request *http.Request, characterID, approvalID string) error {
	raw, err := jsonRequestBody(request)
	if err != nil {
		return err
	}
	object, err := decodeJSONObject(raw, "decision")
	if err != nil {
		return err
	}
	decisionRaw, present := object["decision"]
	if !present || len(object) != 1 {
		return invalidRequest()
	}
	decision, err := decodeString(decisionRaw)
	if err != nil || (decision != "approve" && decision != "deny") {
		return invalidRequest()
	}
	character, err := s.store.GetCharacter(characterID)
	if err != nil {
		return fmt.Errorf("api: get character: %w", err)
	}
	if character == nil {
		return domain.NewRequestError(http.StatusNotFound, "Character not found")
	}
	if err := s.approvals.Decide(character.ID, approvalID, decision == "approve"); err != nil {
		if errors.Is(err, approval.ErrNotFound) {
			return domain.NewRequestError(http.StatusNotFound, "Approval request not found or already resolved")
		}
		return err
	}
	respondJSON(writer, http.StatusOK, map[string]any{"ok": true})
	return nil
}
