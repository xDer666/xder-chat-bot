-- Additive per-character context settings and derived rolling summaries.
-- Raw messages are never rewritten by compaction.
CREATE TABLE session_settings (
  session_id TEXT PRIMARY KEY NOT NULL COLLATE NOCASE REFERENCES sessions(id) ON DELETE CASCADE,
  context_window_tokens INTEGER NOT NULL CHECK (context_window_tokens BETWEEN 8000 AND 2000000),
  updated_at TEXT NOT NULL
) STRICT;

CREATE TABLE session_context_summaries (
  session_id TEXT PRIMARY KEY NOT NULL COLLATE NOCASE REFERENCES sessions(id) ON DELETE CASCADE,
  summarized_through_position INTEGER NOT NULL,
  summary TEXT NOT NULL,
  summary_tokens INTEGER NOT NULL CHECK (summary_tokens >= 0),
  source_model TEXT NOT NULL,
  prompt_version TEXT NOT NULL,
  updated_at TEXT NOT NULL
) STRICT;
