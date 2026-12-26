package store

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"strings"
	"time"

	"xder-chat-bot/server/internal/domain"
)

const voiceCallColumns = "id, session_id, status, started_at, connected_at, ended_at, duration_ms"

func scanVoiceCall(scanner rowScanner) (domain.VoiceCallRecord, error) {
	var record domain.VoiceCallRecord
	var sessionID, connectedAt, endedAt sql.NullString
	var status string
	if err := scanner.Scan(&record.ID, &sessionID, &status, &record.StartedAt, &connectedAt, &endedAt, &record.DurationMs); err != nil {
		return domain.VoiceCallRecord{}, err
	}
	record.SessionID = sessionID.String
	record.Status = domain.VoiceCallStatus(status)
	record.ConnectedAt = connectedAt.String
	record.EndedAt = endedAt.String
	record.Clips = make([]domain.VoiceCallClip, 0)
	return record, nil
}

func (s *Store) listVoiceCallClips(callID string) ([]domain.VoiceCallClip, error) {
	rows, err := s.db.QueryContext(context.Background(),
		"SELECT id, role, kind, created_at, speaker_id, speaker_name, audio_id, audio_duration_ms FROM voice_call_clips WHERE call_id = ? AND audio_id IS NOT NULL ORDER BY position", callID)
	if err != nil {
		return nil, fmt.Errorf("list voice call clips: %w", err)
	}
	defer rows.Close()
	clips := make([]domain.VoiceCallClip, 0)
	for rows.Next() {
		var clip domain.VoiceCallClip
		var speakerID, speakerName sql.NullString
		var audioID string
		var duration int
		if err := rows.Scan(&clip.ID, &clip.Role, &clip.Kind, &clip.CreatedAt, &speakerID, &speakerName, &audioID, &duration); err != nil {
			return nil, fmt.Errorf("scan voice call clip: %w", err)
		}
		clip.SpeakerID = speakerID.String
		clip.SpeakerName = speakerName.String
		clip.Audio = &domain.MessageAudio{ID: audioID, DurationMs: duration}
		clips = append(clips, clip)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("iterate voice call clips: %w", err)
	}
	return clips, nil
}

func (s *Store) getVoiceCall(id string) (*domain.VoiceCallRecord, error) {
	record, err := scanVoiceCall(s.db.QueryRowContext(context.Background(),
		"SELECT "+voiceCallColumns+" FROM voice_calls WHERE id = ?", id))
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, fmt.Errorf("get voice call: %w", err)
	}
	clips, err := s.listVoiceCallClips(id)
	if err != nil {
		return nil, err
	}
	record.Clips = clips
	return &record, nil
}

func (s *Store) listVoiceCalls(sessionID string) ([]domain.VoiceCallRecord, error) {
	rows, err := s.db.QueryContext(context.Background(),
		"SELECT "+voiceCallColumns+" FROM voice_calls WHERE session_id = ? ORDER BY started_at, rowid", sessionID)
	if err != nil {
		return nil, fmt.Errorf("list voice calls: %w", err)
	}
	records := make([]domain.VoiceCallRecord, 0)
	for rows.Next() {
		record, scanErr := scanVoiceCall(rows)
		if scanErr != nil {
			rows.Close()
			return nil, fmt.Errorf("scan voice call: %w", scanErr)
		}
		records = append(records, record)
	}
	if err := rows.Err(); err != nil {
		rows.Close()
		return nil, fmt.Errorf("iterate voice calls: %w", err)
	}
	if err := rows.Close(); err != nil {
		return nil, fmt.Errorf("close voice calls: %w", err)
	}
	for index := range records {
		clips, clipErr := s.listVoiceCallClips(records[index].ID)
		if clipErr != nil {
			return nil, clipErr
		}
		records[index].Clips = clips
	}
	return records, nil
}

// CreateVoiceCall starts one dial attempt. A NULL session keeps the record
// hidden until a brand-new conversation creates its first utterance and
// attaches the call through UpdateVoiceCall (or StartGeneration's callID).
func (s *Store) CreateVoiceCall(sessionID string) (domain.VoiceCallRecord, error) {
	return s.CreateVoiceCallForCharacter(domain.DefaultCharacterID, sessionID)
}

// CreateVoiceCallForCharacter creates a dial attempt owned by characterID.
func (s *Store) CreateVoiceCallForCharacter(characterID, sessionID string) (domain.VoiceCallRecord, error) {
	if characterID == "" {
		characterID = domain.DefaultCharacterID
	}
	id, err := newUUID()
	if err != nil {
		return domain.VoiceCallRecord{}, err
	}
	now := nowUTC()
	ctx := context.Background()
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return domain.VoiceCallRecord{}, fmt.Errorf("begin create voice call: %w", err)
	}
	defer tx.Rollback()
	var storedSession any
	if sessionID != "" {
		session, err := getSessionByID(ctx, tx, sessionID)
		if err != nil {
			return domain.VoiceCallRecord{}, err
		}
		if session == nil {
			return domain.VoiceCallRecord{}, domain.NewRequestError(404, "Session not found")
		}
		if session.CharacterID != "" && session.CharacterID != characterID {
			return domain.VoiceCallRecord{}, domain.NewRequestError(403, "Session belongs to another character")
		}
		storedSession = sessionID
	}
	if _, err := tx.ExecContext(ctx,
		"INSERT INTO voice_calls (id, session_id, status, started_at, duration_ms, character_id) VALUES (?, ?, 'ringing', ?, 0, ?)",
		id, storedSession, now, characterID); err != nil {
		return domain.VoiceCallRecord{}, fmt.Errorf("insert voice call: %w", err)
	}
	if sessionID != "" {
		if _, err := tx.ExecContext(ctx, "UPDATE sessions SET updated_at = ? WHERE id = ?", now, sessionID); err != nil {
			return domain.VoiceCallRecord{}, fmt.Errorf("touch session for voice call: %w", err)
		}
	}
	if err := tx.Commit(); err != nil {
		return domain.VoiceCallRecord{}, fmt.Errorf("commit create voice call: %w", err)
	}
	return domain.VoiceCallRecord{ID: id, SessionID: sessionID, Status: domain.VoiceCallRinging, StartedAt: now, Clips: make([]domain.VoiceCallClip, 0)}, nil
}

func isTerminalVoiceCallStatus(status domain.VoiceCallStatus) bool {
	return status == domain.VoiceCallCompleted || status == domain.VoiceCallCancelled || status == domain.VoiceCallDeclined || status == domain.VoiceCallMissed
}

func storeDurationMs(start, end string) int {
	started, startErr := time.Parse(timestampLayout, start)
	ended, endErr := time.Parse(timestampLayout, end)
	if startErr != nil || endErr != nil {
		return 0
	}
	duration := ended.Sub(started).Milliseconds()
	if duration < 0 {
		return 0
	}
	return int(duration)
}

// UpdateVoiceCall advances the call state machine and/or attaches a new
// session. Repeated terminal reports are idempotent; once ended a call cannot
// transition to a different state.
func (s *Store) UpdateVoiceCall(id string, nextStatus domain.VoiceCallStatus, attachSessionID string) (domain.VoiceCallRecord, bool, error) {
	return s.updateVoiceCallScoped("", id, nextStatus, attachSessionID)
}

// UpdateVoiceCallForCharacter is the scoped variant used by native plugins.
func (s *Store) UpdateVoiceCallForCharacter(characterID, id string, nextStatus domain.VoiceCallStatus, attachSessionID string) (domain.VoiceCallRecord, bool, error) {
	return s.updateVoiceCallScoped(characterID, id, nextStatus, attachSessionID)
}

func (s *Store) updateVoiceCallScoped(characterID, id string, nextStatus domain.VoiceCallStatus, attachSessionID string) (domain.VoiceCallRecord, bool, error) {
	ctx := context.Background()
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return domain.VoiceCallRecord{}, false, fmt.Errorf("begin update voice call: %w", err)
	}
	defer tx.Rollback()
	var owner sql.NullString
	if characterID != "" {
		if err := tx.QueryRowContext(ctx, "SELECT character_id FROM voice_calls WHERE id = ?", id).Scan(&owner); errors.Is(err, sql.ErrNoRows) {
			return domain.VoiceCallRecord{}, false, nil
		} else if err != nil {
			return domain.VoiceCallRecord{}, false, err
		}
		if owner.String != characterID {
			return domain.VoiceCallRecord{}, false, domain.NewRequestError(403, "Voice call belongs to another character")
		}
	}
	current, err := scanVoiceCall(tx.QueryRowContext(ctx, "SELECT "+voiceCallColumns+" FROM voice_calls WHERE id = ?", id))
	if errors.Is(err, sql.ErrNoRows) {
		return domain.VoiceCallRecord{}, false, nil
	}
	if err != nil {
		return domain.VoiceCallRecord{}, false, fmt.Errorf("load voice call: %w", err)
	}
	now := nowUTC()
	sessionID := current.SessionID
	if attachSessionID != "" && !strings.EqualFold(sessionID, attachSessionID) {
		if sessionID != "" {
			return domain.VoiceCallRecord{}, false, domain.NewRequestError(409, "Voice call belongs to another session")
		}
		session, err := getSessionByID(ctx, tx, attachSessionID)
		if err != nil {
			return domain.VoiceCallRecord{}, false, err
		}
		if session == nil {
			return domain.VoiceCallRecord{}, false, domain.NewRequestError(404, "Session not found")
		}
		if characterID != "" && session.CharacterID != "" && session.CharacterID != characterID {
			return domain.VoiceCallRecord{}, false, domain.NewRequestError(403, "Session belongs to another character")
		}
		sessionID = attachSessionID
	}
	status := current.Status
	connectedAt := current.ConnectedAt
	endedAt := current.EndedAt
	durationMs := current.DurationMs
	if nextStatus != "" && nextStatus != current.Status {
		if current.Status == domain.VoiceCallRinging {
			switch nextStatus {
			case domain.VoiceCallActive:
				status = nextStatus
				connectedAt = now
			case domain.VoiceCallCancelled, domain.VoiceCallDeclined, domain.VoiceCallMissed:
				status = nextStatus
				endedAt = now
			default:
				return domain.VoiceCallRecord{}, false, domain.NewRequestError(409, "Invalid voice call transition")
			}
		} else if current.Status == domain.VoiceCallActive && isTerminalVoiceCallStatus(nextStatus) {
			status = nextStatus
			endedAt = now
			connectedFrom := connectedAt
			if connectedFrom == "" {
				connectedFrom = current.StartedAt
			}
			durationMs = storeDurationMs(connectedFrom, now)
		} else if isTerminalVoiceCallStatus(current.Status) {
			return domain.VoiceCallRecord{}, false, domain.NewRequestError(409, "Voice call has already ended")
		} else {
			return domain.VoiceCallRecord{}, false, domain.NewRequestError(409, "Invalid voice call transition")
		}
	}
	if _, err := tx.ExecContext(ctx,
		"UPDATE voice_calls SET session_id = ?, status = ?, connected_at = ?, ended_at = ?, duration_ms = ? WHERE id = ?",
		nullableStoreString(sessionID), string(status), nullableStoreString(connectedAt), nullableStoreString(endedAt), durationMs, id); err != nil {
		return domain.VoiceCallRecord{}, false, fmt.Errorf("update voice call: %w", err)
	}
	if sessionID != "" && (current.SessionID == "" || status != current.Status) {
		if _, err := tx.ExecContext(ctx, "UPDATE sessions SET updated_at = ? WHERE id = ?", now, sessionID); err != nil {
			return domain.VoiceCallRecord{}, false, fmt.Errorf("touch session for voice call update: %w", err)
		}
	}
	if err := tx.Commit(); err != nil {
		return domain.VoiceCallRecord{}, false, fmt.Errorf("commit update voice call: %w", err)
	}
	record, err := s.getVoiceCall(id)
	if err != nil {
		return domain.VoiceCallRecord{}, false, err
	}
	if record == nil {
		return domain.VoiceCallRecord{}, false, nil
	}
	return *record, true, nil
}

func nullableStoreString(value string) any {
	if value == "" {
		return nil
	}
	return value
}

// CreateVoiceCallClip reserves the chronological slot for a greeting or turn.
// Audio is attached separately after synthesis/recording is available.
func (s *Store) CreateVoiceCallClip(callID, role, kind, speakerID, speakerName string) (domain.VoiceCallClip, error) {
	return s.CreateVoiceCallClipForCharacter("", callID, role, kind, speakerID, speakerName)
}

// CreateVoiceCallClipForCharacter enforces the call's character ownership when characterID is non-empty.
func (s *Store) CreateVoiceCallClipForCharacter(characterID, callID, role, kind, speakerID, speakerName string) (domain.VoiceCallClip, error) {
	if role != "user" && role != "assistant" {
		return domain.VoiceCallClip{}, domain.NewRequestError(400, "Invalid clip role")
	}
	if kind != "greeting" && kind != "turn" {
		return domain.VoiceCallClip{}, domain.NewRequestError(400, "Invalid clip kind")
	}
	id, err := newUUID()
	if err != nil {
		return domain.VoiceCallClip{}, err
	}
	now := nowUTC()
	ctx := context.Background()
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return domain.VoiceCallClip{}, fmt.Errorf("begin create voice call clip: %w", err)
	}
	defer tx.Rollback()
	var exists int
	var owner sql.NullString
	if err := tx.QueryRowContext(ctx, "SELECT 1, character_id FROM voice_calls WHERE id = ?", callID).Scan(&exists, &owner); errors.Is(err, sql.ErrNoRows) {
		return domain.VoiceCallClip{}, domain.NewRequestError(404, "Voice call not found")
	} else if err != nil {
		return domain.VoiceCallClip{}, fmt.Errorf("check voice call for clip: %w", err)
	}
	if characterID != "" && owner.String != characterID {
		return domain.VoiceCallClip{}, domain.NewRequestError(403, "Voice call belongs to another character")
	}
	var position int
	if err := tx.QueryRowContext(ctx, "SELECT COALESCE(MAX(position), 0) + 1 FROM voice_call_clips WHERE call_id = ?", callID).Scan(&position); err != nil {
		return domain.VoiceCallClip{}, fmt.Errorf("choose voice call clip position: %w", err)
	}
	var storedSpeakerID, storedSpeakerName any
	if role == "user" && speakerID != "" {
		storedSpeakerID = speakerID
	}
	if role == "user" && speakerName != "" {
		storedSpeakerName = speakerName
	}
	if _, err := tx.ExecContext(ctx,
		"INSERT INTO voice_call_clips (id, call_id, position, role, kind, created_at, speaker_id, speaker_name) VALUES (?, ?, ?, ?, ?, ?, ?, ?)",
		id, callID, position, role, kind, now, storedSpeakerID, storedSpeakerName); err != nil {
		return domain.VoiceCallClip{}, fmt.Errorf("insert voice call clip: %w", err)
	}
	if err := tx.Commit(); err != nil {
		return domain.VoiceCallClip{}, fmt.Errorf("commit create voice call clip: %w", err)
	}
	result := domain.VoiceCallClip{ID: id, Role: role, Kind: kind, CreatedAt: now}
	if role == "user" {
		result.SpeakerID = speakerID
		result.SpeakerName = speakerName
	}
	return result, nil
}

// ReplaceVoiceCallClipAudio attaches a stored WAV to a reserved clip and
// returns the previous audio ID ("" when none) for best-effort cleanup.
func (s *Store) ReplaceVoiceCallClipAudio(clipID string, audio domain.MessageAudio) (previousAudioID string, found bool, err error) {
	return s.ReplaceVoiceCallClipAudioForCharacter("", clipID, audio)
}

func (s *Store) ReplaceVoiceCallClipAudioForCharacter(characterID, clipID string, audio domain.MessageAudio) (previousAudioID string, found bool, err error) {
	ctx := context.Background()
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return "", false, fmt.Errorf("begin replace voice call clip audio: %w", err)
	}
	defer tx.Rollback()
	var previous, owner sql.NullString
	err = tx.QueryRowContext(ctx, "SELECT cc.audio_id, vc.character_id FROM voice_call_clips cc JOIN voice_calls vc ON vc.id = cc.call_id WHERE cc.id = ?", clipID).Scan(&previous, &owner)
	if errors.Is(err, sql.ErrNoRows) {
		return "", false, nil
	}
	if err != nil {
		return "", false, fmt.Errorf("get previous voice call clip audio: %w", err)
	}
	if characterID != "" && owner.String != characterID {
		return "", false, domain.NewRequestError(403, "Voice call clip belongs to another character")
	}
	result, err := tx.ExecContext(ctx, "UPDATE voice_call_clips SET audio_id = ?, audio_duration_ms = ? WHERE id = ?", audio.ID, audio.DurationMs, clipID)
	if err != nil {
		return "", false, fmt.Errorf("replace voice call clip audio: %w", err)
	}
	changed, err := result.RowsAffected()
	if err != nil {
		return "", false, fmt.Errorf("read voice call clip audio update count: %w", err)
	}
	if changed != 1 {
		return "", false, errors.New("Voice call clip audio update did not affect one row")
	}
	if err := tx.Commit(); err != nil {
		return "", false, fmt.Errorf("commit replace voice call clip audio: %w", err)
	}
	return previous.String, true, nil
}
