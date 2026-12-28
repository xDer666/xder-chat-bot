-- Older messages and turns without attachments keep NULL.
ALTER TABLE messages ADD COLUMN images_json TEXT CHECK (
  images_json IS NULL OR (
    role = 'user' AND audio_id IS NULL AND call_id IS NULL
    AND json_type(images_json) = 'array' AND json_array_length(images_json) BETWEEN 1 AND 4
  )
);
