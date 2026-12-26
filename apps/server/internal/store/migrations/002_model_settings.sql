CREATE TABLE model_settings (
  id INTEGER PRIMARY KEY CHECK (id = 1),
  mode TEXT NOT NULL CHECK (mode IN ('mock', 'openai')),
  base_url TEXT,
  model TEXT,
  api_key TEXT,
  updated_at TEXT NOT NULL,
  CHECK (
    (mode = 'mock' AND base_url IS NULL AND model IS NULL AND api_key IS NULL)
    OR
    (
      mode = 'openai'
      AND base_url IS NOT NULL AND length(trim(base_url)) > 0
      AND model IS NOT NULL AND length(trim(model)) > 0
      AND (api_key IS NULL OR length(api_key) > 0)
    )
  )
) STRICT;
