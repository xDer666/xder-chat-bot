-- 009: character cards become the ownership boundary for sessions and plugin bindings.
CREATE TABLE characters (
  id TEXT PRIMARY KEY COLLATE NOCASE NOT NULL,
  name TEXT NOT NULL,
  slug TEXT NOT NULL UNIQUE COLLATE NOCASE,
  created_at TEXT NOT NULL,
  updated_at TEXT NOT NULL
) STRICT;

INSERT INTO characters (id, name, slug, created_at, updated_at)
VALUES ('00000000-0000-4000-8000-000000000001', '大肥鱼', 'dafeiyu', strftime('%Y-%m-%dT%H:%M:%fZ','now'), strftime('%Y-%m-%dT%H:%M:%fZ','now'));

ALTER TABLE sessions ADD COLUMN character_id TEXT COLLATE NOCASE REFERENCES characters(id) ON DELETE RESTRICT;
UPDATE sessions SET character_id = '00000000-0000-4000-8000-000000000001' WHERE character_id IS NULL;
CREATE INDEX sessions_by_character ON sessions (character_id, updated_at DESC);

CREATE TABLE character_plugins (
  character_id TEXT NOT NULL COLLATE NOCASE REFERENCES characters(id) ON DELETE CASCADE,
  plugin_id TEXT NOT NULL,
  version TEXT NOT NULL,
  enabled INTEGER NOT NULL DEFAULT 1 CHECK (enabled IN (0, 1)),
  config_json TEXT NOT NULL DEFAULT '{}',
  installed_at TEXT NOT NULL,
  updated_at TEXT NOT NULL,
  PRIMARY KEY (character_id, plugin_id)
) STRICT;

INSERT INTO character_plugins (character_id, plugin_id, version, enabled, config_json, installed_at, updated_at)
VALUES ('00000000-0000-4000-8000-000000000001', 'voice', '2.0.0', 1, '{}', strftime('%Y-%m-%dT%H:%M:%fZ','now'), strftime('%Y-%m-%dT%H:%M:%fZ','now'));
