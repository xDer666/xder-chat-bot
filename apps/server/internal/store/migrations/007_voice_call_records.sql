-- Voice call records are single chat bubbles; raw call turns stay in messages for model history.
CREATE TABLE voice_calls (
  id TEXT PRIMARY KEY NOT NULL,
  session_id TEXT COLLATE NOCASE REFERENCES sessions(id) ON DELETE CASCADE,
  status TEXT NOT NULL CHECK (status IN ('ringing', 'active', 'completed', 'cancelled', 'declined', 'missed')),
  started_at TEXT NOT NULL,
  connected_at TEXT,
  ended_at TEXT,
  duration_ms INTEGER NOT NULL DEFAULT 0 CHECK (duration_ms >= 0)
) STRICT;
CREATE INDEX voice_calls_by_session ON voice_calls(session_id, started_at);

CREATE TABLE voice_call_clips (
  id TEXT PRIMARY KEY NOT NULL,
  call_id TEXT NOT NULL COLLATE NOCASE REFERENCES voice_calls(id) ON DELETE CASCADE,
  position INTEGER NOT NULL,
  role TEXT NOT NULL CHECK (role IN ('user', 'assistant')),
  kind TEXT NOT NULL CHECK (kind IN ('greeting', 'turn')),
  created_at TEXT NOT NULL,
  audio_id TEXT,
  audio_duration_ms INTEGER CHECK (audio_duration_ms IS NULL OR audio_duration_ms >= 0),
  CHECK ((audio_id IS NULL) = (audio_duration_ms IS NULL)),
  UNIQUE (call_id, position)
) STRICT;
CREATE INDEX voice_call_clips_by_call ON voice_call_clips(call_id, position);
CREATE UNIQUE INDEX voice_call_clips_audio_id ON voice_call_clips(audio_id) WHERE audio_id IS NOT NULL;

-- New call generations carry this marker so public session details can omit
-- their raw transcript rows; old messages keep NULL and remain unchanged.
ALTER TABLE messages ADD COLUMN call_id TEXT;
CREATE INDEX messages_by_call ON messages(call_id) WHERE call_id IS NOT NULL;
