-- Speaker attribution snapshots for call voice bars; `speaker_name` is the display label (learned name, familiar voice, or unknown voice).
ALTER TABLE voice_call_clips ADD COLUMN speaker_id TEXT;
ALTER TABLE voice_call_clips ADD COLUMN speaker_name TEXT;
