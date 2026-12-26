package store

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"strings"

	"xder-chat-bot/server/internal/domain"
)

func (s *Store) ListCharacters() ([]domain.Character, error) {
	rows, err := s.db.QueryContext(context.Background(), "SELECT id, name, slug, created_at, updated_at FROM characters ORDER BY created_at, rowid")
	if err != nil {
		return nil, fmt.Errorf("list characters: %w", err)
	}
	defer rows.Close()
	out := make([]domain.Character, 0)
	for rows.Next() {
		var c domain.Character
		if err := rows.Scan(&c.ID, &c.Name, &c.Slug, &c.CreatedAt, &c.UpdatedAt); err != nil {
			return nil, fmt.Errorf("scan character: %w", err)
		}
		out = append(out, c)
	}
	return out, rows.Err()
}

func (s *Store) GetCharacter(id string) (*domain.Character, error) {
	var c domain.Character
	err := s.db.QueryRowContext(context.Background(), "SELECT id, name, slug, created_at, updated_at FROM characters WHERE id = ?", id).Scan(&c.ID, &c.Name, &c.Slug, &c.CreatedAt, &c.UpdatedAt)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, fmt.Errorf("get character: %w", err)
	}
	return &c, nil
}

// CreateCharacter adds a new persona card. It starts with no plugins installed.
func (s *Store) CreateCharacter(name, slug string) (domain.Character, error) {
	id, err := newUUID()
	if err != nil {
		return domain.Character{}, err
	}
	name = strings.TrimSpace(name)
	slug = strings.TrimSpace(slug)
	if slug == "" {
		slug = "character-" + strings.ToLower(id[:8])
	}
	now := nowUTC()
	c := domain.Character{ID: id, Name: name, Slug: slug, CreatedAt: now, UpdatedAt: now}
	if _, err := s.db.ExecContext(context.Background(), "INSERT INTO characters (id, name, slug, created_at, updated_at) VALUES (?, ?, ?, ?, ?)", c.ID, c.Name, c.Slug, c.CreatedAt, c.UpdatedAt); err != nil {
		return domain.Character{}, fmt.Errorf("create character: %w", err)
	}
	return c, nil
}

func (s *Store) ListCharacterPlugins(characterID string) ([]domain.CharacterPluginBinding, error) {
	rows, err := s.db.QueryContext(context.Background(), "SELECT character_id, plugin_id, version, enabled, config_json, installed_at, updated_at FROM character_plugins WHERE character_id = ? ORDER BY installed_at, plugin_id", characterID)
	if err != nil {
		return nil, fmt.Errorf("list character plugins: %w", err)
	}
	defer rows.Close()
	out := make([]domain.CharacterPluginBinding, 0)
	for rows.Next() {
		var b domain.CharacterPluginBinding
		var enabled int
		if err := rows.Scan(&b.CharacterID, &b.PluginID, &b.Version, &enabled, &b.ConfigJSON, &b.InstalledAt, &b.UpdatedAt); err != nil {
			return nil, fmt.Errorf("scan character plugin: %w", err)
		}
		b.Enabled = enabled != 0
		out = append(out, b)
	}
	return out, rows.Err()
}

func (s *Store) GetCharacterPlugin(characterID, pluginID string) (*domain.CharacterPluginBinding, error) {
	var b domain.CharacterPluginBinding
	var enabled int
	err := s.db.QueryRowContext(context.Background(), "SELECT character_id, plugin_id, version, enabled, config_json, installed_at, updated_at FROM character_plugins WHERE character_id = ? AND plugin_id = ?", characterID, pluginID).Scan(&b.CharacterID, &b.PluginID, &b.Version, &enabled, &b.ConfigJSON, &b.InstalledAt, &b.UpdatedAt)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, fmt.Errorf("get character plugin: %w", err)
	}
	b.Enabled = enabled != 0
	return &b, nil
}

func (s *Store) InstallCharacterPlugin(binding domain.CharacterPluginBinding) error {
	if binding.ConfigJSON == "" {
		binding.ConfigJSON = "{}"
	}
	now := nowUTC()
	_, err := s.db.ExecContext(context.Background(), `INSERT INTO character_plugins (character_id, plugin_id, version, enabled, config_json, installed_at, updated_at)
		VALUES (?, ?, ?, ?, ?, ?, ?)
		ON CONFLICT (character_id, plugin_id) DO UPDATE SET version = excluded.version, enabled = excluded.enabled, config_json = excluded.config_json, updated_at = excluded.updated_at`,
		binding.CharacterID, binding.PluginID, binding.Version, boolInt(binding.Enabled), binding.ConfigJSON, now, now)
	if err != nil {
		return fmt.Errorf("install character plugin: %w", err)
	}
	return nil
}

func boolInt(value bool) int {
	if value {
		return 1
	}
	return 0
}

func (s *Store) SetCharacterPluginEnabled(characterID, pluginID string, enabled bool) (bool, error) {
	result, err := s.db.ExecContext(context.Background(), "UPDATE character_plugins SET enabled = ?, updated_at = ? WHERE character_id = ? AND plugin_id = ?", boolInt(enabled), nowUTC(), characterID, pluginID)
	if err != nil {
		return false, fmt.Errorf("set character plugin enabled: %w", err)
	}
	n, _ := result.RowsAffected()
	return n > 0, nil
}

func (s *Store) UpdateCharacterPluginConfig(characterID, pluginID, configJSON string) (bool, error) {
	result, err := s.db.ExecContext(context.Background(), "UPDATE character_plugins SET config_json = ?, updated_at = ? WHERE character_id = ? AND plugin_id = ?", configJSON, nowUTC(), characterID, pluginID)
	if err != nil {
		return false, fmt.Errorf("update character plugin config: %w", err)
	}
	n, _ := result.RowsAffected()
	return n > 0, nil
}

func (s *Store) UninstallCharacterPlugin(characterID, pluginID string) (bool, error) {
	result, err := s.db.ExecContext(context.Background(), "DELETE FROM character_plugins WHERE character_id = ? AND plugin_id = ?", characterID, pluginID)
	if err != nil {
		return false, fmt.Errorf("uninstall character plugin: %w", err)
	}
	n, _ := result.RowsAffected()
	return n > 0, nil
}

// MessageCharacterID reports the owning character of a persisted message.
func (s *Store) MessageCharacterID(messageID string) (string, error) {
	var id sql.NullString
	err := s.db.QueryRowContext(context.Background(), "SELECT s.character_id FROM messages m JOIN sessions s ON s.id = m.session_id WHERE m.id = ?", messageID).Scan(&id)
	if errors.Is(err, sql.ErrNoRows) {
		return "", nil
	}
	return id.String, err
}

func (s *Store) VoiceCallCharacterID(callID string) (string, error) {
	var id sql.NullString
	err := s.db.QueryRowContext(context.Background(), "SELECT character_id FROM voice_calls WHERE id = ?", callID).Scan(&id)
	if errors.Is(err, sql.ErrNoRows) {
		return "", nil
	}
	return id.String, err
}

func (s *Store) VoiceCallClipCharacterID(clipID string) (string, error) {
	var id sql.NullString
	err := s.db.QueryRowContext(context.Background(), "SELECT vc.character_id FROM voice_call_clips cc JOIN voice_calls vc ON vc.id = cc.call_id WHERE cc.id = ?", clipID).Scan(&id)
	if errors.Is(err, sql.ErrNoRows) {
		return "", nil
	}
	return id.String, err
}

// ValidateGenerationCall prevents a generation in one character from attaching
// or completing another character voice-call record.
func (s *Store) ValidateGenerationCall(characterID, sessionID, callID string) error {
	if callID == "" {
		return nil
	}
	var owner, attached sql.NullString
	err := s.db.QueryRowContext(context.Background(), "SELECT character_id, session_id FROM voice_calls WHERE id = ?", callID).Scan(&owner, &attached)
	if errors.Is(err, sql.ErrNoRows) {
		return domain.NewRequestError(404, "Voice call not found")
	}
	if err != nil {
		return err
	}
	if owner.String != characterID {
		return domain.NewRequestError(403, "Voice call belongs to another character")
	}
	if attached.Valid && attached.String != "" && attached.String != sessionID {
		return domain.NewRequestError(409, "Voice call belongs to another session")
	}
	return nil
}
