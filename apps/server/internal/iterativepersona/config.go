package iterativepersona

import (
	"encoding/json"
	"fmt"

	"xder-chat-bot/server/internal/plugin"
)

// Config controls the self-authored persona document for one character.
type Config struct {
	Enabled       bool
	AllowSelfEdit bool
	LogLevel      string
}

func ConfigFields() []plugin.ConfigField {
	return []plugin.ConfigField{
		{Key: "enabled", Label: "启用迭代人格", Description: "总开关。开启后，这份由模型亲自维护的迭代人格会在每次对话作为系统提示携带。", Type: "boolean", Default: true, Group: "迭代人格"},
		{Key: "allowSelfEdit", Label: "允许模型自我编辑", Description: "允许她自己调用 iterative_persona_edit 替换或追加迭代人格。关闭后仍携带当前文档，但不提供编辑工具，模型只能遵循现有内容。", Type: "boolean", Default: true, Group: "迭代人格"},
		{Key: "logLevel", Label: "日志级别", Type: "select", Default: "info", Options: []plugin.ConfigOption{{Value: "debug", Label: "调试"}, {Value: "info", Label: "信息"}, {Value: "warn", Label: "警告"}, {Value: "error", Label: "错误"}}, Group: "运行"},
	}
}

func DefaultConfig() Config { return Config{Enabled: true, AllowSelfEdit: true, LogLevel: "info"} }

func ParseConfig(raw json.RawMessage) (Config, error) {
	cfg := DefaultConfig()
	input := map[string]any{}
	if len(raw) > 0 && string(raw) != "{}" {
		if err := json.Unmarshal(raw, &input); err != nil {
			return cfg, fmt.Errorf("decode iterative persona config: %w", err)
		}
	}
	normalized, err := plugin.NormalizeConfig(ConfigFields(), input, nil)
	if err != nil {
		return cfg, err
	}
	cfg.Enabled = normalized["enabled"].(bool)
	cfg.AllowSelfEdit = normalized["allowSelfEdit"].(bool)
	cfg.LogLevel = normalized["logLevel"].(string)
	return cfg, nil
}
