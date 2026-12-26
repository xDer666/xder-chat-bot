package voiceplugin

import (
	"encoding/json"
	"fmt"

	"xder-chat-bot/server/internal/plugin"
)

// Config is the typed configuration of one character voice plugin instance.
type Config struct {
	MessagesEnabled    bool
	CallsEnabled       bool
	VoiceprintEnabled  bool
	DefaultInstruction string
	VoiceID            string
	Seed               int
	// CfgScale 是带情绪的一轮使用的 Breeze cfg_scale：1.0 等于关闭引导，
	// 只有 2 到 3 才会让语气指令和 (laugh) 这类内联标签真正生效。
	// 中性句子不走这个值，固定回落到 1.0（见 tone.go 的 requiredCfgScale）。
	CfgScale       float64
	WarmOnStart    bool
	LogLevel       string
	MatchThreshold float64
	LearnThreshold float64
	MergeThreshold float64
	// MicNoiseSuppression / MicEchoCancellation 是浏览器采集开关，默认全关：
	// WebRTC APM 的降噪会把判定为噪声的 10 ms 帧整帧置成数字零，录音里出现
	// 9~29 ms 的空洞，语音听起来一卡一卡、识别也被切碎。两项只传给前端
	// getUserMedia，服务端不参与音频处理。
	MicNoiseSuppression bool
	MicEchoCancellation bool
}

func floatPtr(v float64) *float64 { return &v }

// ConfigFields is the schema rendered by the character plugin center.
func ConfigFields() []plugin.ConfigField {
	return []plugin.ConfigField{
		{Key: "messagesEnabled", Label: "语音条", Description: "允许发送语音消息、识别、合成语音条并让角色选择语音回复。", Type: "boolean", Default: true, Group: "功能"},
		{Key: "callsEnabled", Label: "实时语音通话", Description: "允许拨号、实时边生成边播放、来电判定与通话记录。", Type: "boolean", Default: true, Group: "功能"},
		{Key: "voiceprintEnabled", Label: "声纹识别", Description: "识别本人声音、学习姓名并在该人物下维护独立声纹档案。", Type: "boolean", Default: true, Group: "功能"},
		{Key: "defaultInstruction", Label: "默认语气指令", Description: "角色本轮没有给 tone 时使用的朗读语气。", Type: "string", Default: "Speak clearly and naturally.", Group: "声音"},
		{Key: "voiceId", Label: "默认音色 ID", Description: "留空使用本机默认音色 dafeiyu；只影响当前人物。", Type: "string", Default: "", Placeholder: "dafeiyu", Group: "声音"},
		{Key: "cfgScale", Label: "情绪合成强度", Description: "Breeze 的 cfg_scale：官方默认 1.0 等于关闭引导，只有 2 到 3 才会让语气指令与 (laugh) 这类内联标签真正生效。实测 2.5 比 1.0 语速慢约 25%、基频起伏反而更平，所以它不是越大越夸张。只在带情绪的一轮使用，普通中性句子会自动回落到 1.0。", Type: "number", Default: defaultEmotionalCfgScale, Min: floatPtr(minCfgScale), Max: floatPtr(maxCfgScale), Advanced: true, Group: "声音"},
		{Key: "seed", Label: "合成 Seed", Description: "固定合成随机种子以保持角色音色稳定。", Type: "number", Default: float64(42), Min: floatPtr(0), Max: floatPtr(2147483647), Advanced: true, Group: "声音"},
		{Key: "warmOnStart", Label: "启动时预热引擎", Description: "该人物启用 voice 时预热共享 TTS/ASR 引擎；多人启用时复用池化实例。", Type: "boolean", Default: true, Group: "资源"},
		{Key: "micNoiseSuppression", Label: "浏览器降噪", Description: "默认关闭。开着时浏览器（WebRTC APM）会把判定为噪声的 10 ms 音频帧整帧置成数字零，录音里出现 9~29 ms 的空洞：听起来一卡一卡，识别也会被切碎。关掉之后底噪会一起录进去，但 SenseVoice 对底噪鲁棒，裸音频更利于识别。", Type: "boolean", Default: false, Group: "采集"},
		{Key: "micEchoCancellation", Label: "浏览器回声消除", Description: "默认关闭。用耳机时应该关闭；如果你用外放（扬声器）而不是耳机，打开它可以避免角色的语音回灌进麦克风。回声消除同样会改写波形，排查录音问题时先关掉。", Type: "boolean", Default: false, Group: "采集"},
		{Key: "matchThreshold", Label: "声纹匹配阈值", Description: "余弦相似度达到该值视为同一声音。默认 0.40。", Type: "number", Default: 0.40, Min: floatPtr(0.20), Max: floatPtr(0.95), Advanced: true, Group: "声纹"},
		{Key: "learnThreshold", Label: "声纹学习阈值", Description: "达到该值才更新声纹中心；应不低于匹配阈值。默认 0.50。", Type: "number", Default: 0.50, Min: floatPtr(0.20), Max: floatPtr(0.98), Advanced: true, Group: "声纹"},
		{Key: "mergeThreshold", Label: "旧档案合并阈值", Description: "初始化时合并高度相似匿名档案所需的相似度。默认 0.38。", Type: "number", Default: 0.38, Min: floatPtr(0.20), Max: floatPtr(0.95), Advanced: true, Group: "声纹"},
		{Key: "logLevel", Label: "日志级别", Type: "select", Default: "info", Options: []plugin.ConfigOption{{Value: "debug", Label: "调试"}, {Value: "info", Label: "信息"}, {Value: "warn", Label: "警告"}, {Value: "error", Label: "错误"}}, Group: "诊断"},
	}
}

// DefaultConfig returns the package defaults independent of any saved character.
func DefaultConfig() Config {
	return Config{MessagesEnabled: true, CallsEnabled: true, VoiceprintEnabled: true, DefaultInstruction: "Speak clearly and naturally.", Seed: 42, CfgScale: defaultEmotionalCfgScale, WarmOnStart: true, LogLevel: "info", MatchThreshold: 0.40, LearnThreshold: 0.50, MergeThreshold: 0.38, MicNoiseSuppression: false, MicEchoCancellation: false}
}

// ParseConfig validates raw persisted JSON against ConfigFields and returns typed values.
func ParseConfig(raw json.RawMessage) (Config, error) {
	cfg := DefaultConfig()
	input := map[string]any{}
	if len(raw) > 0 && string(raw) != "{}" {
		if err := json.Unmarshal(raw, &input); err != nil {
			return cfg, fmt.Errorf("decode voice config: %w", err)
		}
	}
	normalized, err := plugin.NormalizeConfig(ConfigFields(), input, nil)
	if err != nil {
		return cfg, err
	}
	cfg.MessagesEnabled = normalized["messagesEnabled"].(bool)
	cfg.CallsEnabled = normalized["callsEnabled"].(bool)
	cfg.VoiceprintEnabled = normalized["voiceprintEnabled"].(bool)
	cfg.DefaultInstruction = normalized["defaultInstruction"].(string)
	cfg.VoiceID = normalized["voiceId"].(string)
	cfg.Seed = int(normalized["seed"].(float64))
	cfg.CfgScale = normalized["cfgScale"].(float64)
	cfg.WarmOnStart = normalized["warmOnStart"].(bool)
	cfg.LogLevel = normalized["logLevel"].(string)
	cfg.MatchThreshold = normalized["matchThreshold"].(float64)
	cfg.LearnThreshold = normalized["learnThreshold"].(float64)
	cfg.MergeThreshold = normalized["mergeThreshold"].(float64)
	cfg.MicNoiseSuppression = normalized["micNoiseSuppression"].(bool)
	cfg.MicEchoCancellation = normalized["micEchoCancellation"].(bool)
	if cfg.LearnThreshold < cfg.MatchThreshold {
		return cfg, fmt.Errorf("learnThreshold must be >= matchThreshold")
	}
	if cfg.MergeThreshold > cfg.MatchThreshold {
		return cfg, fmt.Errorf("mergeThreshold must be <= matchThreshold")
	}
	return cfg, nil
}
