package hostplugin

import (
	"encoding/json"
	"fmt"

	"xder-chat-bot/server/internal/plugin"
)

// Config controls only diagnostic verbosity. Tool behaviour is intentionally
// fixed and read-only: there is no shell, workspace write path or auto-approval
// switch in this plugin.
type Config struct {
	LogLevel string
}

func ConfigFields() []plugin.ConfigField {
	return []plugin.ConfigField{
		{Key: "logLevel", Label: "日志级别", Type: "select", Default: "info", Options: []plugin.ConfigOption{{Value: "debug", Label: "调试"}, {Value: "info", Label: "信息"}, {Value: "warn", Label: "警告"}, {Value: "error", Label: "错误"}}, Group: "诊断"},
	}
}

func DefaultConfig() Config { return Config{LogLevel: "info"} }

// ParseConfig accepts the legacy terminal configuration shape and projects it
// onto the small host-tool schema. Existing character bindings therefore keep
// working after the plugin is upgraded without preserving any shell settings.
func ParseConfig(raw json.RawMessage) (Config, error) {
	cfg := DefaultConfig()
	if len(raw) == 0 {
		return cfg, nil
	}
	var input map[string]any
	if err := json.Unmarshal(raw, &input); err != nil {
		return cfg, fmt.Errorf("decode host tools config: %w", err)
	}
	selected := map[string]any{}
	if value, ok := input["logLevel"]; ok {
		selected["logLevel"] = value
	}
	normalized, err := plugin.NormalizeConfig(ConfigFields(), selected, nil)
	if err != nil {
		return cfg, err
	}
	cfg.LogLevel = normalized["logLevel"].(string)
	return cfg, nil
}
