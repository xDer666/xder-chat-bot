CREATE TABLE sessions (
  id TEXT PRIMARY KEY COLLATE NOCASE NOT NULL,
  title TEXT NOT NULL,
  updated_at TEXT NOT NULL
) STRICT;

CREATE TABLE messages (
  position INTEGER PRIMARY KEY,
  id TEXT NOT NULL UNIQUE COLLATE NOCASE,
  session_id TEXT NOT NULL COLLATE NOCASE REFERENCES sessions(id) ON DELETE CASCADE,
  role TEXT NOT NULL CHECK (role IN ('user', 'assistant')),
  content TEXT NOT NULL,
  status TEXT NOT NULL CHECK (status IN ('streaming', 'complete', 'stopped', 'failed')),
  created_at TEXT NOT NULL
) STRICT;

CREATE INDEX messages_by_session ON messages (session_id, position);
CREATE UNIQUE INDEX one_active_generation_per_session ON messages (session_id)
  WHERE status = 'streaming';
