-- Voice messages are attributed to anonymous, locally learned speaker clusters.
ALTER TABLE messages ADD COLUMN speaker_id TEXT;
