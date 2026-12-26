-- 010: voice call records also belong to a character, including pre-session calls.
ALTER TABLE voice_calls ADD COLUMN character_id TEXT COLLATE NOCASE REFERENCES characters(id) ON DELETE RESTRICT;
UPDATE voice_calls SET character_id = (SELECT character_id FROM sessions WHERE sessions.id = voice_calls.session_id) WHERE character_id IS NULL AND session_id IS NOT NULL;
UPDATE voice_calls SET character_id = '00000000-0000-4000-8000-000000000001' WHERE character_id IS NULL;
CREATE INDEX voice_calls_by_character ON voice_calls (character_id, started_at);
