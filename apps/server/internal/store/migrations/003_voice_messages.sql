-- Voice messages keep their transcript in content and their playable WAV in the data directory.
ALTER TABLE messages ADD COLUMN audio_id TEXT;
ALTER TABLE messages ADD COLUMN audio_duration_ms INTEGER CHECK (audio_duration_ms IS NULL OR audio_duration_ms >= 0);
CREATE UNIQUE INDEX messages_audio_id ON messages(audio_id) WHERE audio_id IS NOT NULL;
