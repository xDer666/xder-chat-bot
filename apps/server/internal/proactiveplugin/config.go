package proactiveplugin

import (
	"encoding/json"
	"fmt"
	"strings"
	"time"
	_ "time/tzdata"

	"xder-chat-bot/server/internal/plugin"
)

const (
	defaultGrowthPerHour  = 0.08
	defaultDriveThreshold = 0.80
)

// Config controls one character's autonomous life. Only private diary/note
// writing is offered as a self-action in v1; no external tool is exposed here.
type Config struct {
	Enabled               bool
	TargetSessionID       string
	MaxPerDay             int
	MaxUnanswered         int
	QuietMinutes          int
	MinGapMinutes         int
	QuietStart            string
	QuietEnd              string
	MaxSilentPerDay       int
	SilentCooldownMinutes int
	ActionCooldownMinutes int
	AllowSelfActions      bool
	DrivePerHourPercent   float64
	DriveThresholdPercent float64
	CheckIntervalSeconds  int
	ModelTimeoutSeconds   int
	Timezone              string
	Location              *time.Location
	LogLevel              string
}

func numberPtr(v float64) *float64 { return &v }

func ConfigFields() []plugin.ConfigField {
	return []plugin.ConfigField{
		{Key: "enabled", Label: "启用主动生活", Description: "总开关。开启后她会根据自己的劲儿、真实对话、作息和额度决定是否主动来找你，或写私密日记/便条；仍可选择什么都不做。", Type: "boolean", Default: true, Group: "主动"},
		{Key: "allowSelfActions", Label: "允许私人行动", Description: "允许她在自己的私密目录写日记或便条；不会发到外部、不改聊天记录、不调用任意电脑工具。", Type: "boolean", Default: true, Group: "主动"},
		{Key: "targetSessionId", Label: "主动联系会话 ID（高级）", Description: "留空自动选择当前人物最近更新的会话；填写后只向该会话主动开口。", Type: "string", Default: "", Placeholder: "留空自动", Advanced: true, Group: "主动"},
		{Key: "maxPerDay", Label: "每天主动开口上限", Description: "真正发出主动消息才计数，允许 0–12；沉默和写日记不占这个额度。", Type: "number", Default: float64(2), Min: numberPtr(0), Max: numberPtr(12), Group: "联系节奏"},
		{Key: "maxUnanswered", Label: "连续未回复上限", Description: "主人连续未回应多少次主动消息后停止再发，直到主人重新说话；退回期间仍可写自己的东西。", Type: "number", Default: float64(4), Min: numberPtr(1), Max: numberPtr(12), Group: "联系节奏"},
		{Key: "quietMinutes", Label: "聊后安静分钟", Description: "距离上次真实对话不足该时长不主动开口，默认 360 分钟。", Type: "number", Default: float64(360), Min: numberPtr(1), Max: numberPtr(4320), Group: "联系节奏"},
		{Key: "minGapMinutes", Label: "两次主动最短间隔", Description: "距上次主动开口至少多久，默认 90 分钟；未回复时会继续倍增。", Type: "number", Default: float64(90), Min: numberPtr(10), Max: numberPtr(4320), Group: "联系节奏"},
		{Key: "quietStart", Label: "免打扰开始", Description: "HH:MM，可跨午夜；开始与结束都留空表示不设置。", Type: "string", Default: "23:30", Placeholder: "23:30", Group: "联系节奏"},
		{Key: "quietEnd", Label: "免打扰结束", Description: "HH:MM；此区间内不会产生任何自主动作。", Type: "string", Default: "08:00", Placeholder: "08:00", Group: "联系节奏"},
		{Key: "maxSilentPerDay", Label: "每日非开口唤醒上限", Description: "选择沉默、写日记/便条或调用失败共用此上限，防止后台空转和刷模型。", Type: "number", Default: float64(4), Min: numberPtr(0), Max: numberPtr(24), Group: "节制"},
		{Key: "silentCooldownMinutes", Label: "沉默后间隔分钟", Description: "一次沉默之后至少隔多久才再次醒来，默认 30。", Type: "number", Default: float64(30), Min: numberPtr(1), Max: numberPtr(720), Group: "节制"},
		{Key: "actionCooldownMinutes", Label: "私人行动后间隔分钟", Description: "写完日记或便条后至少隔多久才再次醒来，默认 60。", Type: "number", Default: float64(60), Min: numberPtr(1), Max: numberPtr(720), Group: "节制"},
		{Key: "drivePerHourPercent", Label: "劲儿自然增长速度", Description: "每小时增加的百分点，默认 8；真实对话会提供初始少量劲儿，忽略和拒绝会拖慢。", Type: "number", Default: float64(8), Min: numberPtr(1), Max: numberPtr(100), Advanced: true, Group: "内在驱动"},
		{Key: "driveThresholdPercent", Label: "主动醒来阈值", Description: "劲儿达到多少百分点才考虑醒来，默认 80；连续空醒会临时提高门槛。", Type: "number", Default: float64(80), Min: numberPtr(10), Max: numberPtr(100), Advanced: true, Group: "内在驱动"},
		{Key: "checkIntervalSeconds", Label: "后台检查间隔（秒）", Description: "只在内存中做廉价闸门判断；通过后才调用模型。默认 30 秒。", Type: "number", Default: float64(30), Min: numberPtr(5), Max: numberPtr(3600), Advanced: true, Group: "运行"},
		{Key: "modelTimeoutSeconds", Label: "模型超时（秒）", Description: "单次自主回合调用模型的上限；超时记为失败并退避。", Type: "number", Default: float64(45), Min: numberPtr(10), Max: numberPtr(180), Advanced: true, Group: "运行"},
		{Key: "timezone", Label: "作息时区", Description: "IANA 时区，例如 Asia/Shanghai；留空使用服务器本地时区。", Type: "string", Default: "Asia/Shanghai", Advanced: true, Group: "运行"},
		{Key: "logLevel", Label: "日志级别", Type: "select", Default: "info", Options: []plugin.ConfigOption{{Value: "debug", Label: "调试"}, {Value: "info", Label: "信息"}, {Value: "warn", Label: "警告"}, {Value: "error", Label: "错误"}}, Group: "运行"},
	}
}

func DefaultConfig() Config {
	cfg := Config{Enabled: true, AllowSelfActions: true, MaxPerDay: 2, MaxUnanswered: 4, QuietMinutes: 360, MinGapMinutes: 90, QuietStart: "23:30", QuietEnd: "08:00", MaxSilentPerDay: 4, SilentCooldownMinutes: 30, ActionCooldownMinutes: 60, DrivePerHourPercent: 8, DriveThresholdPercent: 80, CheckIntervalSeconds: 30, ModelTimeoutSeconds: 45, Timezone: "Asia/Shanghai", LogLevel: "info"}
	return cfg
}

func parseClock(value string) error {
	value = strings.TrimSpace(value)
	if _, err := time.Parse("15:04", value); err != nil {
		return fmt.Errorf("must use HH:MM")
	}
	return nil
}

func ParseConfig(raw json.RawMessage) (Config, error) {
	cfg := DefaultConfig()
	input := map[string]any{}
	if len(raw) > 0 && string(raw) != "{}" {
		if err := json.Unmarshal(raw, &input); err != nil {
			return cfg, fmt.Errorf("decode proactive config: %w", err)
		}
	}
	normalized, err := plugin.NormalizeConfig(ConfigFields(), input, nil)
	if err != nil {
		return cfg, err
	}
	cfg.Enabled = normalized["enabled"].(bool)
	cfg.AllowSelfActions = normalized["allowSelfActions"].(bool)
	cfg.TargetSessionID = strings.TrimSpace(normalized["targetSessionId"].(string))
	cfg.MaxPerDay = int(normalized["maxPerDay"].(float64))
	cfg.MaxUnanswered = int(normalized["maxUnanswered"].(float64))
	cfg.QuietMinutes = int(normalized["quietMinutes"].(float64))
	cfg.MinGapMinutes = int(normalized["minGapMinutes"].(float64))
	cfg.QuietStart = strings.TrimSpace(normalized["quietStart"].(string))
	cfg.QuietEnd = strings.TrimSpace(normalized["quietEnd"].(string))
	cfg.MaxSilentPerDay = int(normalized["maxSilentPerDay"].(float64))
	cfg.SilentCooldownMinutes = int(normalized["silentCooldownMinutes"].(float64))
	cfg.ActionCooldownMinutes = int(normalized["actionCooldownMinutes"].(float64))
	cfg.DrivePerHourPercent = normalized["drivePerHourPercent"].(float64)
	cfg.DriveThresholdPercent = normalized["driveThresholdPercent"].(float64)
	cfg.CheckIntervalSeconds = int(normalized["checkIntervalSeconds"].(float64))
	cfg.ModelTimeoutSeconds = int(normalized["modelTimeoutSeconds"].(float64))
	cfg.Timezone = strings.TrimSpace(normalized["timezone"].(string))
	cfg.LogLevel = normalized["logLevel"].(string)
	if (cfg.QuietStart == "") != (cfg.QuietEnd == "") {
		return cfg, fmt.Errorf("quietStart and quietEnd must both be set or both be blank")
	}
	if cfg.QuietStart != "" {
		if err := parseClock(cfg.QuietStart); err != nil {
			return cfg, fmt.Errorf("quietStart %w", err)
		}
		if err := parseClock(cfg.QuietEnd); err != nil {
			return cfg, fmt.Errorf("quietEnd %w", err)
		}
	}
	if cfg.TargetSessionID != "" && (len(cfg.TargetSessionID) < 36 || len(cfg.TargetSessionID) > 64) {
		return cfg, fmt.Errorf("targetSessionId must be a session UUID or blank")
	}
	location := time.Local
	if cfg.Timezone != "" {
		loaded, loadErr := time.LoadLocation(cfg.Timezone)
		if loadErr != nil {
			return cfg, fmt.Errorf("timezone: %w", loadErr)
		}
		location = loaded
	}
	cfg.Location = location
	return cfg, nil
}
