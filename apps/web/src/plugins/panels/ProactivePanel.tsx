/**
 * 主动生活（proactive）插件专属设置面板。
 *
 * 只用两条既有通道，不新增后端接口：
 *   GET /api/v1/characters/:cid/plugins            目录条目、configSchema、config、diagnostics
 *   PUT /api/v1/characters/:cid/plugins/proactive/config  局部配置校验并热应用
 *
 * 所有展示项都对应 apps/server/internal/proactiveplugin 里真实存在的字段：
 *   ConfigFields() 的 18 个配置键，以及 Diagnostics() 返回的劲儿、阈值、额度、连续计数、
 *   最近 20 条决策记录（recent）和最近 12 条私密日记/便条（entries）。
 * 后端没有的能力（例如手动触发一轮自主回合、清空账本）这里不做。
 */
import {
  Alert,
  Badge,
  Button,
  NumberInput,
  Progress,
  Select,
  Skeleton,
  Switch,
  TextInput,
} from "@mantine/core";
import { useMutation, useQuery, useQueryClient } from "@tanstack/react-query";
import type { PluginCatalog, PluginConfigField } from "@xder/contracts";
import type { ReactNode } from "react";
import { useMemo, useState } from "react";
import { pluginApi, pluginCatalogKey } from "../api";
import styles from "./ProactivePanel.module.css";

const PLUGIN_ID = "proactive";
const CLOCK_PATTERN = /^([01]\d|2[0-3]):[0-5]\d$/;

type CatalogPlugin = PluginCatalog["plugins"][number];

/** diagnostics 里的单条自主回合记录（RunRecord）。 */
interface ProactiveRecord {
  at: string;
  outcome: string;
  reason?: string;
  messageId?: string;
  chars?: number;
  durationMs?: number;
}

/** diagnostics 里的一条私密日记/便条（Entry）。 */
interface ProactiveEntry {
  at: string;
  kind: string;
  text: string;
}

/** proactiveplugin.Diagnostics() 暴露的字段子集，全部可选以容忍版本差异。 */
interface ProactiveDiagnostics {
  active?: boolean;
  enabled?: boolean;
  allowSelfActions?: boolean;
  drivePercent?: number;
  thresholdPercent?: number;
  maxPerDay?: number;
  spokenToday?: number;
  maxSilentPerDay?: number;
  quietToday?: number;
  totalSpoken?: number;
  totalSilent?: number;
  totalActions?: number;
  totalFailures?: number;
  unanswered?: number;
  consecutiveSilent?: number;
  failureStreak?: number;
  lastSpokeAt?: string;
  lastWakeAt?: string;
  lastWakeKind?: string;
  lastOutcome?: string;
  lastGateReason?: string;
  lastGateAt?: string;
  recent?: ProactiveRecord[];
  entries?: ProactiveEntry[];
  recentRecordsLimit?: number;
  timezone?: string;
  mode?: string;
  tools?: string[];
  maxSpeechRunes?: number;
  maxDiaryRunes?: number;
  maxNoteRunes?: number;
}

/** 宿主传入的插件条目里本面板会用到的最少字段。 */
interface PanelEntryHint {
  installed?: boolean;
  enabled?: boolean;
  state?: string;
}

const EMPTY_SCHEMA: PluginConfigField[] = [];
/** 决策记录最多显示 10 条，私密记录最多 8 条，避免面板被长列表淹没。 */
const MAX_RECORDS = 10;
const MAX_ENTRIES = 8;

function asText(value: unknown): string | undefined {
  return typeof value === "string" ? value : undefined;
}

function asNumber(value: unknown): number | undefined {
  return typeof value === "number" && Number.isFinite(value) ? value : undefined;
}

function asBool(value: unknown): boolean | undefined {
  return typeof value === "boolean" ? value : undefined;
}

function asRecord(value: unknown): Record<string, unknown> | null {
  if (typeof value !== "object" || value === null || Array.isArray(value)) {
    return null;
  }
  return value as Record<string, unknown>;
}

function readEntryHint(entry: unknown): PanelEntryHint {
  const record = asRecord(entry);
  if (!record) return {};
  return {
    installed: asBool(record.installed),
    enabled: asBool(record.enabled),
    state: asText(record.state),
  };
}

function readRecords(value: unknown): ProactiveRecord[] {
  if (!Array.isArray(value)) return [];
  const out: ProactiveRecord[] = [];
  for (const item of value) {
    const record = asRecord(item);
    if (!record) continue;
    const at = asText(record.at);
    const outcome = asText(record.outcome);
    if (!at || !outcome) continue;
    out.push({
      at,
      outcome,
      reason: asText(record.reason),
      messageId: asText(record.messageId),
      chars: asNumber(record.chars),
      durationMs: asNumber(record.durationMs),
    });
  }
  return out;
}

function readPrivateEntries(value: unknown): ProactiveEntry[] {
  if (!Array.isArray(value)) return [];
  const out: ProactiveEntry[] = [];
  for (const item of value) {
    const record = asRecord(item);
    if (!record) continue;
    const at = asText(record.at);
    const kind = asText(record.kind);
    const text = asText(record.text);
    if (!at || !kind || text === undefined) continue;
    out.push({ at, kind, text });
  }
  return out;
}

function readDiagnostics(value: unknown): ProactiveDiagnostics | null {
  const record = asRecord(value);
  if (!record) return null;
  const limits = asRecord(record.limits);
  return {
    active: asBool(record.active),
    enabled: asBool(record.enabled),
    allowSelfActions: asBool(record.allowSelfActions),
    drivePercent: asNumber(record.drivePercent),
    thresholdPercent: asNumber(record.thresholdPercent),
    maxPerDay: asNumber(record.maxPerDay),
    spokenToday: asNumber(record.spokenToday),
    maxSilentPerDay: asNumber(record.maxSilentPerDay),
    quietToday: asNumber(record.quietToday),
    totalSpoken: asNumber(record.totalSpoken),
    totalSilent: asNumber(record.totalSilent),
    totalActions: asNumber(record.totalActions),
    totalFailures: asNumber(record.totalFailures),
    unanswered: asNumber(record.unanswered),
    consecutiveSilent: asNumber(record.consecutiveSilent),
    failureStreak: asNumber(record.failureStreak),
    lastSpokeAt: asText(record.lastSpokeAt),
    lastWakeAt: asText(record.lastWakeAt),
    lastWakeKind: asText(record.lastWakeKind),
    lastOutcome: asText(record.lastOutcome),
    lastGateReason: asText(record.lastGateReason),
    lastGateAt: asText(record.lastGateAt),
    recent: readRecords(record.recent),
    entries: readPrivateEntries(record.entries),
    recentRecordsLimit: asNumber(record.recentRecordsLimit),
    timezone: asText(record.timezone),
    mode: asText(record.mode),
    tools: Array.isArray(record.tools)
      ? record.tools.filter((item): item is string => typeof item === "string")
      : [],
    maxSpeechRunes: asNumber(limits?.maxSpeechRunes),
    maxDiaryRunes: asNumber(limits?.maxDiaryRunes),
    maxNoteRunes: asNumber(limits?.maxNoteRunes),
  };
}

const REASON_LABELS: Record<string, string> = {
  disabled: "总开关已关闭",
  stopped: "插件未运行",
  cancelled: "本轮已取消",
  quiet_hours: "当前在免打扰时段",
  no_conversation: "还没有真实对话",
  history_unavailable: "读不到历史会话",
  talked_recently: "刚聊过，先安静一会儿",
  daily_limit: "今日主动开口已达上限",
  non_speech_limit: "今日非开口唤醒已达上限",
  unanswered_backoff: "连续没得到回应，暂停主动开口",
  spoke_gap: "距上次主动开口还太近",
  silent_cooldown: "上次沉默后的冷却",
  action_cooldown: "上次写日记/便条后的冷却",
  failure_backoff: "上次失败后的退避",
  drive_not_ready: "心里的劲儿还没攒够",
  mock_model: "演示模型不会产生真实主动消息",
  session_busy: "当前会话正在回复，不插话",
  model_error: "模型调用失败，已退避",
  model_unavailable: "模型当前不可用",
  invalid_decision: "模型返回的自主决定无效",
  invalid_speech: "主动消息为空或过长",
  invalid_private_action: "私人记录为空或过长",
  self_action_disabled: "私人行动未开启",
  user_replied_during_generation: "你刚回了消息，本次主动消息作废",
  message_store_error: "主动消息写入失败",
  state_unavailable: "状态保存失败",
  duplicate_or_skip: "没有新的话要说",
  chosen_silence: "自己选择暂时不说",
  model_skip: "模型返回 SKIP",
};

const OUTCOME_LABELS: Record<string, string> = {
  sent: "主动开口",
  silent: "保持沉默",
  diary: "写了日记",
  note: "记了便条",
  failed: "本轮失败",
};

const OUTCOME_COLORS: Record<string, string> = {
  sent: "green",
  silent: "gray",
  diary: "blue",
  note: "teal",
  failed: "red",
};

const WAKE_KIND_LABELS: Record<string, string> = {
  speak: "开口",
  silent: "沉默",
  action: "私人行动",
  failed: "失败",
};

function reasonLabel(reason?: string): string {
  if (!reason) return "没有记录原因";
  return REASON_LABELS[reason] ?? reason;
}

function outcomeLabel(outcome?: string): string {
  if (!outcome) return "尚无记录";
  return OUTCOME_LABELS[outcome] ?? outcome;
}

function outcomeColor(outcome?: string): string {
  if (!outcome) return "gray";
  return OUTCOME_COLORS[outcome] ?? "gray";
}

function formatDate(date: Date, timeZone?: string): string {
  const options: Intl.DateTimeFormatOptions = {
    dateStyle: "short",
    timeStyle: "short",
  };
  if (timeZone) options.timeZone = timeZone;
  try {
    return new Intl.DateTimeFormat("zh-CN", options).format(date);
  } catch {
    return new Intl.DateTimeFormat("zh-CN", {
      dateStyle: "short",
      timeStyle: "short",
    }).format(date);
  }
}

function formatMoment(value?: string, timeZone?: string): string {
  if (!value) return "—";
  const date = new Date(value);
  if (Number.isNaN(date.getTime())) return value;
  return formatDate(date, timeZone);
}

function humanGap(iso?: string): string {
  if (!iso) return "还没有发生过";
  const date = new Date(iso);
  if (Number.isNaN(date.getTime())) return "—";
  const minutes = Math.floor((Date.now() - date.getTime()) / 60000);
  if (!Number.isFinite(minutes) || minutes < 0) return "—";
  if (minutes < 1) return "不到一分钟前";
  if (minutes < 60) return `${minutes} 分钟前`;
  const hours = Math.floor(minutes / 60);
  const rest = minutes % 60;
  if (hours < 24) {
    return rest === 0 ? `${hours} 小时前` : `${hours} 小时 ${rest} 分钟前`;
  }
  const days = Math.floor(hours / 24);
  return `${days} 天 ${hours % 24} 小时前`;
}

function clockMinutes(value: unknown): number | null {
  const text = asText(value)?.trim() ?? "";
  if (!CLOCK_PATTERN.test(text)) return null;
  const parts = text.split(":");
  const hour = Number(parts[0]);
  const minute = Number(parts[1]);
  if (!Number.isFinite(hour) || !Number.isFinite(minute)) return null;
  return hour * 60 + minute;
}

/** 与后端的 inQuietHours 一致：开始等于结束或不合法时视为不设置。 */
function inQuietHours(
  currentMinute: number,
  start: number,
  end: number,
): boolean {
  if (start === end) return false;
  return start < end
    ? currentMinute >= start && currentMinute < end
    : currentMinute >= start || currentMinute < end;
}

/** 按配置时区取“现在”的分钟数；时区无效时返回 null。 */
function zoneMinuteNow(timeZone: string): number | null {
  try {
    const parts = new Intl.DateTimeFormat("en-GB", {
      timeZone,
      hour: "2-digit",
      minute: "2-digit",
      hourCycle: "h23",
    }).formatToParts(new Date());
    let hour = Number.NaN;
    let minute = Number.NaN;
    for (const part of parts) {
      if (part.type === "hour") hour = Number(part.value);
      if (part.type === "minute") minute = Number(part.value);
    }
    if (!Number.isFinite(hour) || !Number.isFinite(minute)) return null;
    return ((hour % 24) * 60 + minute) % 1440;
  } catch {
    return null;
  }
}

function isTimeZone(value: string): boolean {
  try {
    new Intl.DateTimeFormat("en-US", { timeZone: value }).format(new Date());
    return true;
  } catch {
    return false;
  }
}

/** 未配置时区时后端用服务器本地时区；浏览器同一台机器时两者一致。 */
function localMinuteNow(): number {
  const now = new Date();
  return now.getHours() * 60 + now.getMinutes();
}

function pluginState(
  plugin: CatalogPlugin | null,
  hint: PanelEntryHint,
): { text: string; color: string } {
  if (!plugin) {
    if (hint.installed === false) return { text: "未安装", color: "gray" };
    return { text: "读取中", color: "gray" };
  }
  if (!plugin.installed) return { text: "未安装", color: "gray" };
  if (plugin.state === "error") return { text: "启动失败", color: "red" };
  if (!plugin.enabled) return { text: "已停用", color: "gray" };
  if (plugin.state === "active") return { text: "运行中", color: "green" };
  return { text: "等待启动", color: "yellow" };
}

/** 保存失败时把后端英文校验错误翻成中文；无法识别时原样返回。 */
function explainSaveError(message: string): string {
  const text = message.trim();
  if (!text) return "保存失败，请稍后重试。";
  if (text.includes("must both be set or both be blank")) {
    return "免打扰开始和结束必须同时填写，或者同时留空。";
  }
  if (text.includes("quietStart") && text.includes("HH:MM")) {
    return "免打扰开始时间请用 HH:MM 格式。";
  }
  if (text.includes("quietEnd") && text.includes("HH:MM")) {
    return "免打扰结束时间请用 HH:MM 格式。";
  }
  if (text.includes("targetSessionId")) {
    return "目标会话 ID 必须是会话 UUID，或留空自动选择。";
  }
  if (text.startsWith("timezone:")) {
    return "时区无法识别，请填写 IANA 时区，例如 Asia/Shanghai。";
  }
  if (text.includes("below minimum")) return "有数值小于允许的最小值。";
  if (text.includes("above maximum")) return "有数值大于允许的最大值。";
  if (text.includes("unsupported value")) return "某个选项的取值不被接受。";
  if (text.includes("unknown config key")) return "有设置项在当前版本中已不存在。";
  return text;
}

/** 与后端 ParseConfig 一致的关键校验，先在本地拦一遍。 */
function validateConfig(
  values: Record<string, unknown>,
  schema: PluginConfigField[],
): Record<string, string> {
  const errors: Record<string, string> = {};
  for (const field of schema) {
    if (field.type !== "number") continue;
    const raw = values[field.key];
    const value = typeof raw === "number" ? raw : Number(raw);
    if (!Number.isFinite(value)) {
      errors[field.key] = "请填写数字。";
      continue;
    }
    if (field.min !== undefined && value < field.min) {
      errors[field.key] = `不能小于 ${field.min}。`;
      continue;
    }
    if (field.max !== undefined && value > field.max) {
      errors[field.key] = `不能大于 ${field.max}。`;
    }
  }
  const start = asText(values.quietStart)?.trim() ?? "";
  const end = asText(values.quietEnd)?.trim() ?? "";
  if ((start === "") !== (end === "")) {
    errors.quietStart = "开始与结束必须同时填写，或同时留空。";
    errors.quietEnd = errors.quietStart;
  } else if (start !== "" && !CLOCK_PATTERN.test(start)) {
    errors.quietStart = "请用 HH:MM 格式，例如 23:30。";
  } else if (end !== "" && !CLOCK_PATTERN.test(end)) {
    errors.quietEnd = "请用 HH:MM 格式，例如 08:00。";
  }
  const target = asText(values.targetSessionId)?.trim() ?? "";
  if (target !== "" && (target.length < 36 || target.length > 64)) {
    errors.targetSessionId = "留空自动选择，或填写 36–64 位的会话 UUID。";
  }
  const timezone = asText(values.timezone)?.trim() ?? "";
  if (timezone !== "" && !isTimeZone(timezone)) {
    errors.timezone = "不是有效的 IANA 时区，例如 Asia/Shanghai。";
  }
  return errors;
}

function numberFrom(value: unknown, fallback: number): number {
  const parsed = typeof value === "number" ? value : Number(value);
  return Number.isFinite(parsed) ? parsed : fallback;
}

function Section({
  title,
  hint,
  children,
}: {
  title: string;
  hint?: string;
  children: ReactNode;
}) {
  return (
    <section className={styles.section} aria-label={title}>
      <header className={styles.sectionHead}>
        <h3>{title}</h3>
        {hint ? <p>{hint}</p> : null}
      </header>
      {children}
    </section>
  );
}

function Stat({
  label,
  value,
  hint,
}: {
  label: string;
  value: string;
  hint?: string;
}) {
  return (
    <div className={styles.stat}>
      <span>{label}</span>
      <strong>{value}</strong>
      {hint ? <small>{hint}</small> : null}
    </div>
  );
}

function SwitchField({
  field,
  value,
  disabled,
  onChange,
}: {
  field?: PluginConfigField;
  value: unknown;
  disabled: boolean;
  onChange: (next: boolean) => void;
}) {
  if (!field) return null;
  return (
    <Switch
      size="sm"
      label={field.label}
      description={field.description}
      checked={value === true}
      disabled={disabled}
      onChange={(event) => onChange(event.currentTarget.checked)}
    />
  );
}

function NumberField({
  field,
  value,
  error,
  disabled,
  onChange,
}: {
  field?: PluginConfigField;
  value: unknown;
  error?: string;
  disabled: boolean;
  onChange: (next: number) => void;
}) {
  if (!field) return null;
  const decimal = field.key.endsWith("Percent");
  const current = typeof value === "number" ? value : Number(value);
  return (
    <NumberInput
      label={field.label}
      description={field.description}
      value={Number.isFinite(current) ? current : ""}
      min={field.min}
      max={field.max}
      step={decimal ? 0.5 : 1}
      allowDecimal={decimal}
      error={error}
      disabled={disabled}
      onChange={(next) => {
        const parsed = typeof next === "number" ? next : Number(next);
        onChange(Number.isFinite(parsed) ? parsed : Number.NaN);
      }}
    />
  );
}

function TextField({
  field,
  value,
  error,
  disabled,
  onChange,
}: {
  field?: PluginConfigField;
  value: unknown;
  error?: string;
  disabled: boolean;
  onChange: (next: string) => void;
}) {
  if (!field) return null;
  const text = typeof value === "string" ? value : value == null ? "" : String(value);
  return (
    <TextInput
      label={field.label}
      description={field.description}
      placeholder={field.placeholder}
      value={text}
      error={error}
      disabled={disabled}
      onChange={(event) => onChange(event.currentTarget.value)}
    />
  );
}

function SelectField({
  field,
  value,
  error,
  disabled,
  onChange,
}: {
  field?: PluginConfigField;
  value: unknown;
  error?: string;
  disabled: boolean;
  onChange: (next: string) => void;
}) {
  if (!field) return null;
  const options = (field.options ?? []).map((option) => ({
    value: option.value,
    label: option.label,
  }));
  return (
    <Select
      label={field.label}
      description={field.description}
      data={options}
      value={typeof value === "string" ? value : null}
      allowDeselect={false}
      error={error}
      disabled={disabled}
      onChange={(next) => {
        if (next) onChange(next);
      }}
    />
  );
}

function DriveMeter({ drive, threshold }: { drive: number; threshold: number }) {
  const value = Math.max(0, Math.min(100, drive));
  const mark = Math.max(0, Math.min(100, threshold));
  const ready = drive + 1e-9 >= threshold;
  return (
    <div className={styles.meter}>
      <div className={styles.meterHead}>
        <strong className={styles.meterValue}>{drive.toFixed(1)}%</strong>
        <span className={styles.meterTarget}>醒来阈值 {threshold.toFixed(1)}%</span>
      </div>
      <div className={styles.meterTrack}>
        <Progress
          value={value}
          size={16}
          radius="xl"
          aria-label="心里的劲儿"
          className={styles.meterBar}
        />
        <span
          className={styles.meterMark}
          style={{ left: `${mark}%` }}
          aria-hidden="true"
        />
      </div>
      <p className={styles.meterHint}>
        {ready
          ? "劲儿已经到阈值，具备醒来条件；还要通过作息、额度和冷却闸门。"
          : `还差 ${(threshold - drive).toFixed(1)} 个百分点才到阈值，这期间她不会为开口而醒来。`}
      </p>
    </div>
  );
}

export interface ProactivePanelProps {
  characterId: string;
  /**
   * 宿主传入的插件目录条目。面板的数据一律从目录接口重新读取，这里只做一次弱读取，
   * 用于目录还在加载时先给出「已安装/已停用」的提示，因此按 unknown 接收。
   */
  entry?: unknown;
}

export function ProactivePanel({ characterId, entry }: ProactivePanelProps) {
  const queryClient = useQueryClient();
  const hint = readEntryHint(entry);
  const catalog = useQuery({
    queryKey: pluginCatalogKey(characterId),
    queryFn: ({ signal }) => pluginApi.catalog(characterId, signal),
    // 她把决定写进状态文件后只有轮询才能看到；停用时不必打扰服务端。
    refetchInterval: (query) =>
      query.state.data?.plugins.some(
        (item) => item.id === PLUGIN_ID && item.state === "active",
      )
        ? 5000
        : false,
  });
  const [draft, setDraft] = useState<{
    characterId: string;
    patch: Record<string, unknown>;
  } | null>(null);
  const save = useMutation({
    mutationFn: (patch: Record<string, unknown>) =>
      pluginApi.updateConfig(PLUGIN_ID, patch, characterId),
    onSuccess: (data) => {
      queryClient.setQueryData(pluginCatalogKey(characterId), data);
      setDraft(null);
    },
  });
  const plugin: CatalogPlugin | null =
    catalog.data?.plugins.find((item) => item.id === PLUGIN_ID) ?? null;
  const diagnostics = readDiagnostics(plugin?.diagnostics);
  const schema = plugin?.configSchema ?? EMPTY_SCHEMA;
  // 只把当前人物的草稿当有效草稿，切换人物时旧草稿自动失效。
  const patch = draft && draft.characterId === characterId ? draft.patch : null;
  const config = plugin?.config;
  const values = useMemo<Record<string, unknown>>(
    () => ({ ...(config ?? {}), ...(patch ?? {}) }),
    [config, patch],
  );
  const errors = useMemo(() => validateConfig(values, schema), [values, schema]);
  const dirtyKeys = patch ? Object.keys(patch) : [];
  const dirty = dirtyKeys.length > 0;
  const invalid = Object.keys(errors).length > 0;
  const disabled = save.isPending;
  const field = (key: string) => schema.find((item) => item.key === key);
  const setValue = (key: string, value: unknown) => {
    setDraft((old) => {
      const base = old && old.characterId === characterId ? old.patch : {};
      return { characterId, patch: { ...base, [key]: value } };
    });
  };
  const resetDraft = () => {
    setDraft(null);
    save.reset();
  };
  const submit = () => {
    if (!patch) return;
    save.mutate(patch);
  };
  const status = pluginState(plugin, hint);
  const timezoneText = asText(values.timezone)?.trim() ?? "";
  const zoneMinute = timezoneText ? zoneMinuteNow(timezoneText) : localMinuteNow();
  const quietStartText = asText(values.quietStart)?.trim() ?? "";
  const quietEndText = asText(values.quietEnd)?.trim() ?? "";
  const quietStartMinute = clockMinutes(quietStartText);
  const quietEndMinute = clockMinutes(quietEndText);
  // 与后端一致：起止相同或留空都视为不设免打扰。
  const quietNow =
    zoneMinute !== null &&
    quietStartMinute !== null &&
    quietEndMinute !== null
      ? inQuietHours(zoneMinute, quietStartMinute, quietEndMinute)
      : null;
  const clockText =
    zoneMinute === null
      ? ""
      : `${String(Math.floor(zoneMinute / 60)).padStart(2, "0")}:${String(zoneMinute % 60).padStart(2, "0")}`;
  const records = [...(diagnostics?.recent ?? [])].reverse().slice(0, MAX_RECORDS);
  const entries = [...(diagnostics?.entries ?? [])].reverse().slice(0, MAX_ENTRIES);
  const limitPerDay = numberFrom(values.maxPerDay, diagnostics?.maxPerDay ?? 0);
  const limitSilent = numberFrom(
    values.maxSilentPerDay,
    diagnostics?.maxSilentPerDay ?? 0,
  );
  const limitUnanswered = numberFrom(values.maxUnanswered, 0);
  const spokenLeft = Math.max(limitPerDay - (diagnostics?.spokenToday ?? 0), 0);
  let content: ReactNode;
  if (catalog.isPending && !plugin) {
    content = (
      <div className={styles.skeletonWrap}>
        <Skeleton height={70} radius="md" />
        <Skeleton height={150} radius="md" />
        <Skeleton height={180} radius="md" />
        <p className={styles.note}>正在读取主动生活状态…</p>
      </div>
    );
  } else if (catalog.isError) {
    content = (
      <Alert color="red" title="主动生活状态读取失败">
        {catalog.error.message}
        <div className={styles.retryRow}>
          <Button
            size="xs"
            variant="default"
            onClick={() => void catalog.refetch()}
          >
            重试
          </Button>
        </div>
      </Alert>
    );
  } else if (!plugin) {
    content = (
      <Alert color="gray" title="这个人物没有可用的主动生活插件">
        在人物插件中心安装并启用「主动生活」后，这里会显示她的劲儿、额度和最近的决定。
      </Alert>
    );
  } else if (!plugin.installed) {
    content = (
      <Alert color="gray" title="还没有安装到当前人物">
        安装后会创建这个人物自己的状态文件、额度与私密记录，其他人物的数据互不可见。
      </Alert>
    );
  } else {
    content = (
      <>
        {!plugin.enabled ? (
          <Alert color="yellow" title="插件已在人物插件中心停用">
            设置仍然可以修改，会在启用后生效；停用期间不积累劲儿，也不会有新的决策记录。
          </Alert>
        ) : null}
        {plugin.error ? (
          <Alert color="red" title="插件启动失败">
            {plugin.error}
          </Alert>
        ) : null}
        {save.isError ? (
          <Alert color="red" title="保存失败">
            {explainSaveError(save.error.message)}
          </Alert>
        ) : null}
        {save.isSuccess && !dirty ? (
          <Alert color="green" title="已保存并应用">
            新的节奏已经生效；已积累的劲儿、今日额度和历史记录不会被重置。
          </Alert>
        ) : null}
        {dirty ? (
          <div className={styles.draftBar} role="status">
            <span>
              {`有 ${dirtyKeys.length} 项修改还没保存。保存会校验并热重建这个人物当前的插件运行时。`}
            </span>
            <div className={styles.draftActions}>
              <Button
                size="xs"
                variant="default"
                disabled={save.isPending}
                onClick={resetDraft}
              >
                撤销
              </Button>
              <Button
                size="xs"
                loading={save.isPending}
                disabled={invalid}
                onClick={submit}
              >
                保存并应用
              </Button>
            </div>
          </div>
        ) : null}
        {invalid && dirty ? (
          <p className={styles.note}>有设置项填写有误，修正后才能保存。</p>
        ) : null}
        <Section
          title="总开关"
          hint="关闭总开关会彻底停掉后台唤醒，状态、额度和记录都保留。改动保存后立即生效。"
        >
          <div className={styles.fields}>
            <SwitchField
              field={field("enabled")}
              value={values.enabled}
              disabled={disabled}
              onChange={(next) => setValue("enabled", next)}
            />
            <SwitchField
              field={field("allowSelfActions")}
              value={values.allowSelfActions}
              disabled={disabled}
              onChange={(next) => setValue("allowSelfActions", next)}
            />
          </div>
          <p className={styles.note}>
            关闭「允许私人行动」后她只能选择开口或沉默，不能再写日记和便条；已经写下的内容会继续保留。
          </p>
        </Section>
        <Section
          title="此刻的劲儿"
          hint="劲儿随时间与真实对话累积，攒到阈值才会被考虑唤醒；真的开口或写了私人记录后扣掉基础阈值。"
        >
          {diagnostics ? (
            <DriveMeter
              drive={diagnostics.drivePercent ?? 0}
              threshold={diagnostics.thresholdPercent ?? 0}
            />
          ) : (
            <p className={styles.empty}>
              插件当前没有运行诊断数据，读不到劲儿和阈值。
            </p>
          )}
          <div className={`${styles.fields} ${styles.fieldsInline}`}>
            <NumberField
              field={field("drivePerHourPercent")}
              value={values.drivePerHourPercent}
              error={errors.drivePerHourPercent}
              disabled={disabled}
              onChange={(next) => setValue("drivePerHourPercent", next)}
            />
            <NumberField
              field={field("driveThresholdPercent")}
              value={values.driveThresholdPercent}
              error={errors.driveThresholdPercent}
              disabled={disabled}
              onChange={(next) => setValue("driveThresholdPercent", next)}
            />
          </div>
          <p className={styles.note}>
            连续没得到回应时累积速度会打折（1 次 0.70、2 次 0.55、4 次及以上 0.35）；连续空醒还会把醒来阈值临时抬高最多 20 个百分点。折扣与临时抬高由宿主计算，不能在这里设置；上面的阈值是已计入抬高后的实际值。
          </p>
        </Section>
        <Section
          title="开口额度与退避"
          hint="只有真的发出主动消息才占开口额度；沉默、私人记录和失败共用非开口额度。"
        >
          {diagnostics ? (
            <div className={styles.statGrid}>
              <Stat
                label="今日主动开口"
                value={`${diagnostics.spokenToday ?? 0} / ${limitPerDay}`}
                hint={
                  limitPerDay <= 0
                    ? "上限为 0，今天不会主动开口"
                    : `今天还能开口 ${spokenLeft} 次`
                }
              />
              <Stat
                label="今日非开口唤醒"
                value={`${diagnostics.quietToday ?? 0} / ${limitSilent}`}
                hint="沉默、日记/便条与失败共用"
              />
              <Stat
                label="连续未回复"
                value={`${diagnostics.unanswered ?? 0} / ${limitUnanswered}`}
                hint="到上限后停止主动开口，直到主人重新说话"
              />
              <Stat
                label="连续空醒"
                value={`${diagnostics.consecutiveSilent ?? 0} 次`}
                hint="会临时抬高醒来阈值"
              />
              <Stat
                label="连续失败"
                value={`${diagnostics.failureStreak ?? 0} 次`}
                hint="失败后按指数退避"
              />
              <Stat
                label="上次主动开口"
                value={humanGap(diagnostics.lastSpokeAt)}
                hint={formatMoment(diagnostics.lastSpokeAt, timezoneText || undefined)}
              />
            </div>
          ) : null}
          <div className={`${styles.fields} ${styles.fieldsInline}`}>
            <NumberField
              field={field("maxPerDay")}
              value={values.maxPerDay}
              error={errors.maxPerDay}
              disabled={disabled}
              onChange={(next) => setValue("maxPerDay", next)}
            />
            <NumberField
              field={field("maxUnanswered")}
              value={values.maxUnanswered}
              error={errors.maxUnanswered}
              disabled={disabled}
              onChange={(next) => setValue("maxUnanswered", next)}
            />
            <NumberField
              field={field("maxSilentPerDay")}
              value={values.maxSilentPerDay}
              error={errors.maxSilentPerDay}
              disabled={disabled}
              onChange={(next) => setValue("maxSilentPerDay", next)}
            />
          </div>
        </Section>
        <Section
          title="作息与免打扰"
          hint="免打扰时段内不会产生任何自主动作；这两个时间按「高级参数」里的作息时区判断。"
        >
          <div className={styles.statGrid}>
            <Stat
              label="免打扰时段"
              value={
                quietStartText && quietEndText
                  ? `${quietStartText}–${quietEndText}`
                  : "未设置"
              }
              hint={timezoneText ? `按 ${timezoneText} 判断` : "使用服务器本地时区"}
            />
            <Stat
              label="现在"
              value={
                quietNow === null
                  ? "无法判断"
                  : quietNow
                    ? "在免打扰时段"
                    : "不在免打扰时段"
              }
              hint={
                quietNow === null
                  ? "免打扰未设置，或时区/时间格式无效"
                  : `作息时区当前 ${clockText}（估算，最终以后端闸门为准）`
              }
            />
            <Stat
              label="聊后安静"
              value={`${numberFrom(values.quietMinutes, 0)} 分钟`}
              hint="距上次真实对话不足该时长不主动开口"
            />
            <Stat
              label="两次主动最短间隔"
              value={`${numberFrom(values.minGapMinutes, 0)} 分钟`}
              hint="未回复时会按 2 / 4 / 8 倍拉长"
            />
          </div>
          <div className={`${styles.fields} ${styles.fieldsInline}`}>
            <TextField
              field={field("quietStart")}
              value={values.quietStart}
              error={errors.quietStart}
              disabled={disabled}
              onChange={(next) => setValue("quietStart", next)}
            />
            <TextField
              field={field("quietEnd")}
              value={values.quietEnd}
              error={errors.quietEnd}
              disabled={disabled}
              onChange={(next) => setValue("quietEnd", next)}
            />
            <NumberField
              field={field("quietMinutes")}
              value={values.quietMinutes}
              error={errors.quietMinutes}
              disabled={disabled}
              onChange={(next) => setValue("quietMinutes", next)}
            />
            <NumberField
              field={field("minGapMinutes")}
              value={values.minGapMinutes}
              error={errors.minGapMinutes}
              disabled={disabled}
              onChange={(next) => setValue("minGapMinutes", next)}
            />
          </div>
          <p className={styles.note}>
            开始与结束必须同时填写或同时留空；可以跨午夜（例如 23:30–08:00）。「聊后安静」和「最短间隔」只限制主动开口，不阻止她写日记或选择沉默。
          </p>
        </Section>
        <Section
          title="冷却与退避"
          hint="一次沉默或一次私人记录之后，要隔多久才允许她再次醒来。"
        >
          <div className={`${styles.fields} ${styles.fieldsInline}`}>
            <NumberField
              field={field("silentCooldownMinutes")}
              value={values.silentCooldownMinutes}
              error={errors.silentCooldownMinutes}
              disabled={disabled}
              onChange={(next) => setValue("silentCooldownMinutes", next)}
            />
            <NumberField
              field={field("actionCooldownMinutes")}
              value={values.actionCooldownMinutes}
              error={errors.actionCooldownMinutes}
              disabled={disabled}
              onChange={(next) => setValue("actionCooldownMinutes", next)}
            />
          </div>
          <p className={styles.note}>
            {diagnostics
              ? `失败退避由宿主固定计算：从沉默间隔开始逐次翻倍，最长 6 小时；当前连续失败 ${diagnostics.failureStreak ?? 0} 次，这部分不能在这里直接设置。`
              : "失败退避由宿主固定计算：从沉默间隔开始逐次翻倍，最长 6 小时；这部分不能在这里直接设置。"}
          </p>
        </Section>
        <Section
          title="最近决策记录"
          hint="每条都是宿主闸门或模型自主决定的结果；只有标着「已开口」的那条真的变成了你面前的聊天消息。"
        >
          {records.length === 0 ? (
            <p className={styles.empty}>
              还没有自主回合记录。等她攒够劲儿、通过作息与额度闸门后，记录会出现在这里。
            </p>
          ) : (
            <ol className={styles.list}>
              {records.map((record, index) => {
                const spoke = record.outcome === "sent";
                return (
                  <li
                    key={`${record.at}-${record.outcome}-${index}`}
                    className={styles.row}
                  >
                    <div className={styles.rowHead}>
                      <time dateTime={record.at}>
                        {formatMoment(record.at, timezoneText || undefined)}
                      </time>
                      <Badge
                        size="xs"
                        variant="light"
                        color={outcomeColor(record.outcome)}
                      >
                        {outcomeLabel(record.outcome)}
                      </Badge>
                      <Badge
                        size="xs"
                        variant="outline"
                        color={spoke ? "green" : "gray"}
                      >
                        {spoke ? "已开口" : "未开口"}
                      </Badge>
                      {record.chars ? (
                        <span className={styles.rowMeta}>{record.chars} 字</span>
                      ) : null}
                      {record.durationMs ? (
                        <span className={styles.rowMeta}>
                          {record.durationMs} ms
                        </span>
                      ) : null}
                    </div>
                    <p className={styles.rowReason}>
                      {reasonLabel(record.reason)}
                    </p>
                  </li>
                );
              })}
            </ol>
          )}
          {diagnostics ? (
            <p className={styles.note}>
              {`这里显示最近 ${records.length} 条；她的状态文件最多保留 ${diagnostics.recentRecordsLimit ?? 0} 条决策，更早的会被覆盖。`}
            </p>
          ) : null}
        </Section>
        <Section
          title="私密日记与便条"
          hint="这些只写在她自己的插件目录里，不进聊天、不外发，也不调用任何工具。"
        >
          {entries.length === 0 ? (
            <p className={styles.empty}>她还没有写过日记或便条。</p>
          ) : (
            <ol className={styles.list}>
              {entries.map((item, index) => (
                <li
                  key={`${item.at}-${item.kind}-${index}`}
                  className={styles.row}
                >
                  <div className={styles.rowHead}>
                    <time dateTime={item.at}>
                      {formatMoment(item.at, timezoneText || undefined)}
                    </time>
                    <Badge
                      size="xs"
                      variant="light"
                      color={item.kind === "diary" ? "blue" : "teal"}
                    >
                      {item.kind === "diary" ? "日记" : "便条"}
                    </Badge>
                    <span className={styles.rowMeta}>
                      {`${item.text.length} 字`}
                    </span>
                  </div>
                  <pre className={styles.entryText}>{item.text}</pre>
                </li>
              ))}
            </ol>
          )}
          <p className={styles.note}>
            诊断接口只返回最近的私密记录；更早的内容仍保存在她的 state.json 里，不会被这里清掉。
          </p>
        </Section>
        <Section title="累计账本" hint="这些计数只属于当前人物；卸载插件默认保留状态文件。">
          <div className={styles.kv}>
            <div className={styles.kvRow}>
              <span>累计 开口 / 沉默 / 私人行动 / 失败</span>
              <strong>
                {`${diagnostics?.totalSpoken ?? 0} / ${diagnostics?.totalSilent ?? 0} / ${diagnostics?.totalActions ?? 0} / ${diagnostics?.totalFailures ?? 0}`}
              </strong>
            </div>
            <div className={styles.kvRow}>
              <span>上次醒来</span>
              <strong>
                {diagnostics?.lastWakeAt
                  ? `${formatMoment(diagnostics.lastWakeAt, timezoneText || undefined)} · ${
                      diagnostics.lastWakeKind
                        ? (WAKE_KIND_LABELS[diagnostics.lastWakeKind] ?? "未知")
                        : "未知"
                    }`
                  : "还没有醒来过"}
              </strong>
            </div>
            <div className={styles.kvRow}>
              <span>上次主动开口</span>
              <strong>
                {diagnostics?.lastSpokeAt
                  ? `${formatMoment(diagnostics.lastSpokeAt, timezoneText || undefined)} · ${humanGap(diagnostics.lastSpokeAt)}`
                  : "还没有主动开口过"}
              </strong>
            </div>
            <div className={styles.kvRow}>
              <span>当前等待原因</span>
              <strong>{reasonLabel(diagnostics?.lastGateReason)}</strong>
            </div>
            <div className={styles.kvRow}>
              <span>最近一次闸门检查</span>
              <strong>
                {formatMoment(diagnostics?.lastGateAt, timezoneText || undefined)}
              </strong>
            </div>
          </div>
        </Section>
        <Section
          title="高级参数"
          hint="通常不需要改；改完和上面的设置一起保存。留空目标会话表示自动选择她最近更新的非空会话。"
        >
          <details className={styles.advanced}>
            <summary>展开检查间隔、模型超时、时区、目标会话与日志级别</summary>
            <div className={`${styles.fields} ${styles.fieldsInline}`}>
              <TextField
                field={field("timezone")}
                value={values.timezone}
                error={errors.timezone}
                disabled={disabled}
                onChange={(next) => setValue("timezone", next)}
              />
              <NumberField
                field={field("checkIntervalSeconds")}
                value={values.checkIntervalSeconds}
                error={errors.checkIntervalSeconds}
                disabled={disabled}
                onChange={(next) => setValue("checkIntervalSeconds", next)}
              />
              <NumberField
                field={field("modelTimeoutSeconds")}
                value={values.modelTimeoutSeconds}
                error={errors.modelTimeoutSeconds}
                disabled={disabled}
                onChange={(next) => setValue("modelTimeoutSeconds", next)}
              />
              <TextField
                field={field("targetSessionId")}
                value={values.targetSessionId}
                error={errors.targetSessionId}
                disabled={disabled}
                onChange={(next) => setValue("targetSessionId", next)}
              />
              <SelectField
                field={field("logLevel")}
                value={values.logLevel}
                error={errors.logLevel}
                disabled={disabled}
                onChange={(next) => setValue("logLevel", next)}
              />
            </div>
          </details>
        </Section>
        <Alert color="blue" title="她的自主边界">
          <p className={styles.alertText}>
            她只会做三件事：主动说一条话、写私密日记或便条、什么都不做。插件不注册任何工具：不浏览网页、不联系他人、不读写任意文件，也不改聊天记录。
          </p>
          <p className={styles.alertText}>
            额度、作息和冷却都由宿主代码执行，模型只能在这些闸门之间做选择；她判断依据只有你最近的真实对话和她自己写下的私密内容。
          </p>
          <div className={styles.statGrid}>
            <Stat
              label="单条主动消息上限"
              value={diagnostics?.maxSpeechRunes ? `${diagnostics.maxSpeechRunes} 字` : "—"}
            />
            <Stat
              label="日记上限"
              value={diagnostics?.maxDiaryRunes ? `${diagnostics.maxDiaryRunes} 字` : "—"}
            />
            <Stat
              label="便条上限"
              value={diagnostics?.maxNoteRunes ? `${diagnostics.maxNoteRunes} 字` : "—"}
            />
            <Stat
              label="已注册工具"
              value={diagnostics ? `${diagnostics.tools?.length ?? 0} 个` : "—"}
              hint="主动生活不提供任何工具"
            />
          </div>
        </Alert>
      </>
    );
  }
  return (
    <div className={styles.panel}>
      <header className={styles.head}>
        <div className={styles.headTitle}>
          <h2>主动生活</h2>
          <p>
            她会攒劲儿、等一个真实由头，再决定主动说一句、写点自己的东西，或者什么都不做。这里显示她此刻的状态，也让你调整节奏和边界。
          </p>
        </div>
        <div className={styles.headBadges}>
          <Badge variant="light" color={status.color}>
            {status.text}
          </Badge>
          {diagnostics?.mode === "bounded_autonomy" ? (
            <Badge variant="outline" color="gray">
              有界自主
            </Badge>
          ) : null}
          <Button
            size="xs"
            variant="default"
            loading={catalog.isFetching}
            onClick={() => void catalog.refetch()}
          >
            刷新
          </Button>
        </div>
      </header>
      {content}
    </div>
  );
}

/** 面板同时提供默认导出，宿主用命名或默认导入都能接上。 */
export default ProactivePanel;
