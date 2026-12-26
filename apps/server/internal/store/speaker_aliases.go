package store

import (
	"context"
	"fmt"
)

// RemapSpeakerIDs rewrites historical speaker references after automatic
// voiceprint profile merges. The operation is idempotent: old IDs disappear
// after the first successful run, and running it again affects no rows.
func (s *Store) RemapSpeakerIDs(aliases map[string]string) error {
	return s.remapSpeakerIDsScoped("", aliases)
}

// RemapSpeakerIDsForCharacter updates aliases only on messages and call clips
// owned by one character, preventing identical user-N IDs in another character
// from being rewritten by mistake.
func (s *Store) RemapSpeakerIDsForCharacter(characterID string, aliases map[string]string) error {
	if characterID == "" {
		return s.RemapSpeakerIDs(aliases)
	}
	return s.remapSpeakerIDsScoped(characterID, aliases)
}

func (s *Store) remapSpeakerIDsScoped(characterID string, aliases map[string]string) error {
	if len(aliases) == 0 {
		return nil
	}
	ctx := context.Background()
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return fmt.Errorf("begin speaker remap: %w", err)
	}
	defer tx.Rollback()
	for previous, canonical := range aliases {
		if previous == "" || canonical == "" || previous == canonical {
			continue
		}
		if characterID == "" {
			if _, err := tx.ExecContext(ctx, "UPDATE messages SET speaker_id = ? WHERE speaker_id = ?", canonical, previous); err != nil {
				return fmt.Errorf("remap message speaker %s: %w", previous, err)
			}
			if _, err := tx.ExecContext(ctx, "UPDATE voice_call_clips SET speaker_id = ? WHERE speaker_id = ?", canonical, previous); err != nil {
				return fmt.Errorf("remap clip speaker %s: %w", previous, err)
			}
		} else {
			if _, err := tx.ExecContext(ctx, "UPDATE messages SET speaker_id = ? WHERE speaker_id = ? AND session_id IN (SELECT id FROM sessions WHERE character_id = ?)", canonical, previous, characterID); err != nil {
				return fmt.Errorf("remap message speaker %s: %w", previous, err)
			}
			if _, err := tx.ExecContext(ctx, "UPDATE voice_call_clips SET speaker_id = ? WHERE speaker_id = ? AND call_id IN (SELECT id FROM voice_calls WHERE character_id = ?)", canonical, previous, characterID); err != nil {
				return fmt.Errorf("remap clip speaker %s: %w", previous, err)
			}
		}
	}
	if err := tx.Commit(); err != nil {
		return fmt.Errorf("commit speaker remap: %w", err)
	}
	return nil
}
