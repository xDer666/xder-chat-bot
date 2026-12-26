import type { PluginEntry } from "@xder/contracts";

// 面板和通用配置共用这些声明，不必提前加载面板组件来判断字段归属。
export const VOICE_SWITCHES = [
  {
    key: "messagesEnabled",
    label: "语音条",
    description: "允许发送语音消息、识别、合成语音条并让角色选择语音回复。",
  },
  {
    key: "callsEnabled",
    label: "实时语音通话",
    description: "允许拨号、实时边生成边播放、来电判定与通话记录。",
  },
  {
    key: "voiceprintEnabled",
    label: "声纹识别",
    description: "识别本人声音、学习姓名，并在该人物下维护独立声纹档案。",
  },
  {
    key: "warmOnStart",
    label: "启动时预热引擎",
    description: "该人物启用 voice 时预热共享 TTS/ASR 引擎。",
  },
];

/**
 * 浏览器采集开关。两项默认关闭：WebRTC APM 的降噪会把判定为噪声的 10 ms 帧
 * 整帧置成数字零，录音里留下 9~29 ms 的空洞（一卡一卡），识别也被切碎。
 */
export const MIC_SWITCHES = [
  {
    key: "micNoiseSuppression",
    label: "浏览器降噪",
    description: "噪声较大时再开启。关闭可减少声音断续，但会保留环境音。",
  },
  {
    key: "micEchoCancellation",
    label: "浏览器回声消除",
    description: "外放时可减少回声；使用耳机或排查录音问题时建议关闭。",
  },
] as const;

// 标签只负责界面文案；类型、上下限、选项和默认值以插件清单为准。
export const PROACTIVE_LABELS: Record<string, string> = {
  enabled: "启用主动生活",
  allowSelfActions: "允许写私密日记和便条",
  quietStart: "免打扰开始",
  quietEnd: "免打扰结束",
  quietMinutes: "聊天后等待（分钟）",
  minGapMinutes: "两次主动联系至少间隔（分钟）",
  maxPerDay: "每天最多主动联系（次）",
  maxUnanswered: "连续未回复上限（次）",
  maxSilentPerDay: "每天未发消息的活动上限（次）",
  silentCooldownMinutes: "保持沉默后等待（分钟）",
  actionCooldownMinutes: "写完日记或便条后等待（分钟）",
  drivePerHourPercent: "每小时增加（百分点）",
  driveThresholdPercent: "基础唤醒门槛（%）",
  timezone: "作息时区",
  targetSessionId: "目标会话 ID",
  checkIntervalSeconds: "后台检查间隔（秒）",
  modelTimeoutSeconds: "模型超时（秒）",
  logLevel: "日志级别",
};

export const PERSONA_KEYS = ["enabled", "allowSelfEdit", "logLevel"] as const;

const panelKeys = new Map<string, ReadonlySet<string>>([
  ["voice", new Set([...VOICE_SWITCHES, ...MIC_SWITCHES].map(({ key }) => key))],
  ["proactive", new Set(Object.keys(PROACTIVE_LABELS))],
  ["iterative-persona", new Set(PERSONA_KEYS)],
]);

export function sharedConfigFields(plugin: PluginEntry) {
  const owned = panelKeys.get(plugin.id);
  return plugin.configSchema.filter(({ key }) => !owned?.has(key));
}
