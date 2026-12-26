-- 011: 模型接入从全局单例改成按人物保存（每张人物卡一份）。
-- 旧表用 CHECK (id = 1) 把整库锁死成一行，做不到一人一份；新表改用 character_id
-- 做主键。旧行迁到默认人物（00000000-0000-4000-8000-000000000001）名下，然后删旧表、
-- 把新表改名为 model_settings，沿用原来的字段名与 CHECK 约束。
-- 整个过程跑在迁移事务里：任何一步失败都整体回滚，不会留下半截表。
CREATE TABLE model_settings_v2 (
  character_id TEXT PRIMARY KEY COLLATE NOCASE NOT NULL REFERENCES characters(id) ON DELETE CASCADE,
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

INSERT INTO model_settings_v2 (character_id, mode, base_url, model, api_key, updated_at)
SELECT '00000000-0000-4000-8000-000000000001', mode, base_url, model, api_key, updated_at
FROM model_settings
WHERE id = 1;

DROP TABLE model_settings;

ALTER TABLE model_settings_v2 RENAME TO model_settings;
