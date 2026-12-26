import {
  Alert,
  Button,
  NumberInput,
  Progress,
  Select,
  Switch,
  TextInput,
} from "@mantine/core";
import { useMutation, useQueryClient } from "@tanstack/react-query";
import type { PluginConfigField } from "@xder/contracts";
import { useRef } from "react";
import { pluginApi, pluginCatalogKey } from "../api";
import { QPanelFormActions, usePanelConfigDraft } from "../../ui/PanelPrimitives";
import { PROACTIVE_LABELS as LABELS } from "./panelFields";
import ui from "./Panel.module.css";
import styles from "./ProactivePanel.module.css";
import type { PluginPanelProps } from "./registry";

export type ProactivePanelProps = PluginPanelProps;

const CLOCK_PATTERN = /^([01]\d|2[0-3]):[0-5]\d$/;

const EXTRA_GROUPS = [
  {
    title: "次数限制与等待时间",
    keys: [
      "maxPerDay",
      "maxUnanswered",
      "maxSilentPerDay",
      "silentCooldownMinutes",
      "actionCooldownMinutes",
    ],
    note: "连续未回复达到上限后，她会等你先说话。沉默、写日记或便条、调用失败都算未发消息，用完额度后当天不再活动。",
  },
  {
    title: "主动意愿",
    keys: ["drivePerHourPercent", "driveThresholdPercent"],
    note: "意愿达到门槛后，她才会考虑主动联系。未收到回复时增长会放慢，连续沉默会暂时提高门槛。",
  },
  {
    title: "时区、会话和高级设置",
    keys: [
      "timezone",
      "targetSessionId",
      "checkIntervalSeconds",
      "modelTimeoutSeconds",
      "logLevel",
    ],
    note: "时区可填 Asia/Shanghai，留空按服务器当地时间。会话 ID 留空时，自动选择最近更新的会话。",
  },
];

/** diagnostics 里的单条自主回合记录（RunRecord）。 */
interface ProactiveRecord {
  at: string;
  outcome: string;
  reason?: string;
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
  tools?: string[];
  maxSpeechRunes?: number;
  maxDiaryRunes?: number;
  maxNoteRunes?: number;
}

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
  if (!record || Object.keys(record).length === 0) return null;
  const limits = asRecord(record.limits);
  return {
    active: asBool(record.active),
    enabled: asBool(record.enabled),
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
    tools: Array.isArray(record.tools)
      ? record.tools.filter((item): item is string => typeof item === "string")
      : undefined,
    maxSpeechRunes: asNumber(limits?.maxSpeechRunes),
    maxDiaryRunes: asNumber(limits?.maxDiaryRunes),
    maxNoteRunes: asNumber(limits?.maxNoteRunes),
  };
}

const REASON_LABELS: Record<string, string> = {
  disabled: "总开关已关闭",
  stopped: "插件未运行",
  cancelled: "本轮已取消",
  quiet_hours: "处于免打扰时段",
  no_conversation: "还没有真实对话",
  history_unavailable: "读不到历史会话",
  talked_recently: "刚聊过，先安静一会儿",
  daily_limit: "当天主动联系次数已用完",
  non_speech_limit: "当天未发消息的活动次数已用完",
  unanswered_backoff: "连续未收到回复，暂停联系",
  spoke_gap: "距上次主动联系太近",
  silent_cooldown: "保持沉默后的等待时间未到",
  action_cooldown: "写完日记或便条后还需等一会儿",
  failure_backoff: "上次失败后还需等待",
  drive_not_ready: "主动意愿还没达到门槛",
  mock_model: "演示模型不会产生真实主动消息",
  session_busy: "当前会话正在回复，不插话",
  model_error: "模型调用失败，稍后再试",
  model_unavailable: "模型当前不可用",
  invalid_decision: "模型返回的自主决定无效",
  invalid_speech: "主动消息为空或过长",
  invalid_private_action: "私人记录为空或过长",
  self_action_disabled: "未允许写日记或便条",
  user_replied_during_generation: "你刚回了消息，本次主动消息作废",
  message_store_error: "主动消息写入失败",
  state_unavailable: "状态保存失败",
  duplicate_or_skip: "没有新的话要说",
  chosen_silence: "自己选择暂时不说",
  model_skip: "模型跳过了这次活动",
};

const OUTCOME_LABELS: Record<string, string> = {
  sent: "已发送消息",
  silent: "保持沉默",
  diary: "写了日记",
  note: "记了便条",
  failed: "本轮失败",
};

const WAKE_KIND_LABELS: Record<string, string> = {
  speak: "主动联系",
  silent: "沉默",
  action: "写私密记录",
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

function numericValue(value: unknown) {
  if (typeof value === "string" && value.trim() !== "") return Number(value);
  return value;
}

/** 与后端 ParseConfig 一致的关键校验，先在本地拦一遍。 */
function validateConfig(
  values: Record<string, unknown>,
  schema: PluginConfigField[],
): Record<string, string> {
  const errors: Record<string, string> = {};
  for (const field of schema) {
    if (field.type !== "number") continue;
    const value = numericValue(values[field.key]);
    if (typeof value !== "number" || !Number.isFinite(value)) {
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

function DriveMeter({ drive, threshold }: { drive: number; threshold: number }) {
  const value = Math.max(0, Math.min(100, drive));
  const mark = Math.max(0, Math.min(100, threshold));
  return (
    <div className={styles.meter}>
      <div className={ui.head}>
        <strong className={styles.meterValue}>主动意愿 {drive.toFixed(1)}%</strong>
        <span className={ui.note}>当前门槛 {threshold.toFixed(1)}%</span>
      </div>
      <div className={styles.meterTrack}>
        <Progress
          value={value}
          size={8}
          color="var(--hub-accent)"
          radius="xl"
          aria-label="当前主动意愿"
          className={styles.meterBar}
        />
        <span
          className={styles.meterMark}
          style={{ left: `${mark}%` }}
          aria-hidden="true"
        />
      </div>
    </div>
  );
}

function quietPeriod(config: Record<string, unknown>, timezone: string) {
  const start = asText(config.quietStart)?.trim();
  const end = asText(config.quietEnd)?.trim();
  if (!start || !end || start === end) return "未设置";
  const from = clockMinutes(start);
  const to = clockMinutes(end);
  // 留空时服务器使用自己的本地时区，不能拿浏览器时间代替。
  const now = timezone ? zoneMinuteNow(timezone) : null;
  const range = `${start}–${end}`;
  if (from === null || to === null || now === null) return range;
  const time = `${String(Math.floor(now / 60)).padStart(2, "0")}:${String(now % 60).padStart(2, "0")}`;
  return `${range} · ${time} ${inQuietHours(now, from, to) ? "时段内" : "时段外"}`;
}

function usage(count?: number, limit?: number) {
  return `${count ?? "—"} / ${limit ?? "—"}`;
}

// 只用已生效的配置解释运行数据，草稿不能改变今日额度和历史记录的时间。
function Activity({ entry }: Pick<PluginPanelProps, "entry">) {
  const data = readDiagnostics(entry.diagnostics);
  if (!data) {
    return (
      <p className={ui.note}>
        {entry.enabled && entry.state !== "error"
          ? "暂时读不到运行记录，请刷新后重试。"
          : "插件未运行，设置会在启动后生效。"}
      </p>
    );
  }
  const { config } = entry;
  const timezone = (data.timezone ?? asText(config.timezone) ?? "").trim();
  const moment = (value?: string) => formatMoment(value, timezone || undefined);
  const records = [...(data.recent ?? [])].reverse();
  const entries = [...(data.entries ?? [])].reverse();
  const running = entry.enabled && entry.state === "active" && data.active !== false;
  const enabled = data.enabled ?? asBool(config.enabled);
  const lastWake = data.lastOutcome
    ? outcomeLabel(data.lastOutcome)
    : data.lastWakeKind && (WAKE_KIND_LABELS[data.lastWakeKind] ?? data.lastWakeKind);
  return (
    <section className={ui.section} aria-label="主动生活记录">
      <div>
        <details className={ui.details}>
          <summary>
            运行情况
            {!running ? " · 未运行" : enabled === false ? " · 主动生活已关闭" : null}
          </summary>
          <div className={ui.stack}>
            {data.drivePercent !== undefined && data.thresholdPercent !== undefined && (
              <DriveMeter drive={data.drivePercent} threshold={data.thresholdPercent} />
            )}
            <div className={ui.rows}>
              <div>
                <span>今日主动联系</span>
                <strong>{usage(data.spokenToday, data.maxPerDay ?? asNumber(config.maxPerDay))}</strong>
              </div>
              <div>
                <span>今日未发消息的活动</span>
                <strong>{usage(data.quietToday, data.maxSilentPerDay ?? asNumber(config.maxSilentPerDay))}</strong>
              </div>
              <div>
                <span>连续未回复</span>
                <strong>{usage(data.unanswered, asNumber(config.maxUnanswered))}</strong>
              </div>
              <div>
                <span>连续沉默 / 连续失败</span>
                <strong>{data.consecutiveSilent ?? "—"} / {data.failureStreak ?? "—"}</strong>
              </div>
              <div>
                <span>上次检查</span>
                <strong>
                  {moment(data.lastGateAt)}
                  {data.lastGateReason && ` · ${reasonLabel(data.lastGateReason)}`}
                </strong>
              </div>
              <div>
                <span>上次活动</span>
                <strong>{moment(data.lastWakeAt)}{lastWake && ` · ${lastWake}`}</strong>
              </div>
              <div>
                <span>上次主动联系</span>
                <strong>{moment(data.lastSpokeAt)}</strong>
              </div>
              <div>
                <span>免打扰</span>
                <strong>{quietPeriod(config, timezone)}</strong>
              </div>
              <div>
                <span>作息时区</span>
                <strong>{timezone || "服务器当地时间"}</strong>
              </div>
              <div>
                <span>累计联系 / 沉默 / 私密记录 / 失败</span>
                <strong>
                  {[data.totalSpoken, data.totalSilent, data.totalActions, data.totalFailures]
                    .map((value) => value ?? "—").join(" / ")}
                </strong>
              </div>
              <div>
                <span>消息 / 日记 / 便条字数上限</span>
                <strong>
                  {[data.maxSpeechRunes, data.maxDiaryRunes, data.maxNoteRunes]
                    .map((value) => value ?? "—").join(" / ")}
                </strong>
              </div>
              <div>
                <span>可用工具</span>
                <strong>{data.tools?.length ?? "—"}</strong>
              </div>
            </div>
          </div>
        </details>
        <details className={ui.details}>
          <summary>最近决定 · {records.length} 条</summary>
          {records.length === 0 ? (
            <p className={ui.note}>还没有活动记录。</p>
          ) : (
            <ol className={ui.records} aria-label="最近自主记录">
              {records.map((record, index) => (
                <li key={`${record.at}-${record.outcome}-${index}`} className={ui.field}>
                  <div className={ui.inline}>
                    <strong>{outcomeLabel(record.outcome)}</strong>
                    <time dateTime={record.at}>{moment(record.at)}</time>
                    {record.chars !== undefined && <span className={ui.note}>{record.chars} 字</span>}
                    {record.durationMs !== undefined && (
                      <span className={ui.note}>{record.durationMs} 毫秒</span>
                    )}
                  </div>
                  {record.reason && <p className={ui.note}>{reasonLabel(record.reason)}</p>}
                </li>
              ))}
            </ol>
          )}
          {data.recentRecordsLimit !== undefined && (
            <p className={ui.note}>最多保留 {data.recentRecordsLimit} 条记录。</p>
          )}
        </details>
        <details className={ui.details}>
          <summary>私密日记与便条 · 最近 {entries.length} 条</summary>
          {entries.length === 0 ? (
            <p className={ui.note}>她还没有写过日记或便条。</p>
          ) : (
            <ol className={ui.records} aria-label="私密日记与便条">
              {entries.map((item, index) => (
                <li key={`${item.at}-${item.kind}-${index}`} className={ui.field}>
                  <div className={ui.inline}>
                    <strong>{item.kind === "diary" ? "日记" : "便条"}</strong>
                    <time dateTime={item.at}>{moment(item.at)}</time>
                    <span className={ui.note}>{Array.from(item.text).length} 字</span>
                  </div>
                  <pre>{item.text}</pre>
                </li>
              ))}
            </ol>
          )}
        </details>
      </div>
    </section>
  );
}

export function ProactivePanel({ characterId, entry }: ProactivePanelProps) {
  const queryClient = useQueryClient();
  const submitting = useRef(false);
  const schema = entry.configSchema.filter((field) => Object.hasOwn(LABELS, field.key));
  const defaults = Object.fromEntries(
    schema.filter((field) => field.default !== undefined).map((field) => [field.key, field.default]),
  );
  const saved = { ...defaults, ...entry.config };
  const form = usePanelConfigDraft(saved, schema.map(({ key }) => key));
  const values = form.current;
  const errors = validateConfig(values, schema);
  const invalid = Object.keys(errors).length > 0;
  const changes: Record<string, unknown> = {};
  for (const [key, value] of Object.entries(form.changes)) {
    const spec = schema.find((field) => field.key === key);
    changes[key] = spec?.type === "number" ? numericValue(value) : value;
  }
  const dirty = form.dirty;
  const save = useMutation({
    mutationFn: (patch: Record<string, unknown>) =>
      pluginApi.updateConfig(entry.id, patch, characterId),
    onSuccess: async (catalog) => {
      const queryKey = pluginCatalogKey(catalog.characterId);
      await queryClient.cancelQueries({ queryKey, exact: true });
      queryClient.setQueryData(queryKey, catalog);
      form.undo();
    },
    onSettled: () => {
      submitting.current = false;
    },
  });

  function update(key: string, value: unknown) {
    save.reset();
    form.update({ [key]: value });
  }

  function reset(values: Record<string, unknown>) {
    save.reset();
    if (Object.keys(values).length === 0) {
      form.undo();
    } else {
      form.restoreDefaults(values);
    }
  }

  function submit() {
    if (!dirty || invalid || submitting.current || save.isPending) return;
    submitting.current = true;
    save.mutate(changes);
  }

  function field(key: string) {
    const spec = schema.find((item) => item.key === key);
    if (!spec) return null;
    const value = values[key];
    const props = {
      label: LABELS[key] ?? spec.label,
      error: errors[key],
      disabled: save.isPending,
    };
    switch (spec.type) {
      case "boolean":
        return (
          <Switch
            key={key}
            {...props}
            labelPosition="left"
            description={key === "enabled"
              ? "她可以主动发消息，也可以选择保持安静。"
              : "只保存在当前人物下，不会发到聊天中。"}
            checked={value === true}
            onChange={(event) => update(key, event.currentTarget.checked)}
          />
        );
      case "number": {
        const decimal = key.endsWith("Percent");
        return (
          <NumberInput
            key={key}
            {...props}
            rightSectionWidth="calc(2 * var(--chat-target-sm))"
            value={typeof value === "number" || typeof value === "string" ? value : ""}
            min={spec.min}
            max={spec.max}
            step={decimal ? 0.5 : 1}
            allowDecimal={decimal}
            clampBehavior="none"
            onChange={(next) => update(key, next)}
          />
        );
      }
      case "select":
        return (
          <Select
            key={key}
            {...props}
            data={spec.options}
            value={asText(value) ?? null}
            allowDeselect={false}
            onChange={(next) => {
              if (next) update(key, next);
            }}
          />
        );
      case "string":
        return (
          <TextInput
            key={key}
            {...props}
            placeholder={spec.placeholder}
            value={asText(value) ?? ""}
            onChange={(event) => update(key, event.currentTarget.value)}
          />
        );
    }
  }

  return (
    <div className={ui.panel}>
      <section className={ui.section} aria-label="主动生活设置" aria-busy={save.isPending}>
        <div className={ui.switches}>
          {field("enabled")}
          {field("allowSelfActions")}
        </div>
        <div className={ui.field}>
          <div className={styles.hours}>
            {field("quietStart")}
            {field("quietEnd")}
          </div>
          <p className={ui.note}>用 24 小时制，可跨午夜。两项都留空或时间相同则不设免打扰。</p>
        </div>
        <div className={ui.fields}>
          {field("quietMinutes")}
          {field("minGapMinutes")}
        </div>
        <div>
          {EXTRA_GROUPS.map(({ title, keys, note }) => {
            if (!keys.some((key) => schema.some((spec) => spec.key === key))) return null;
            const hasErrors = keys.some((key) => errors[key]);
            return (
              <details className={ui.details} key={title}>
                <summary>
                  {title}
                  {hasErrors && <span className={ui.note} data-tone="error"> · 请检查输入</span>}
                </summary>
                <div className={ui.stack}>
                  <div className={ui.fields}>{keys.map(field)}</div>
                  <p className={ui.note}>{note}</p>
                </div>
              </details>
            );
          })}
        </div>
        {save.isError && (
          <Alert color="red" title="保存失败" role="alert">
            {explainSaveError(save.error.message)}
          </Alert>
        )}
        <div className={ui.head}>
          <span className={ui.note} role="status" data-tone={invalid ? "error" : undefined}>
            {invalid
              ? "请修正标出的设置"
              : save.isPending
                ? "正在保存…"
                : dirty
                  ? "有未保存的修改"
                  : save.isSuccess && "已保存"}
          </span>
          <div className={ui.actions}>
            <Button size="sm" variant="subtle" disabled={save.isPending} onClick={() => reset(defaults)}>
              恢复默认
            </Button>
            {dirty && (
              <Button size="sm" variant="default" disabled={save.isPending} onClick={() => reset({})}>
                撤销
              </Button>
            )}
            <Button size="sm" loading={save.isPending} disabled={!dirty || invalid} onClick={submit}>
              保存并应用
            </Button>
          </div>
        </div>
      </section>
      <Activity entry={entry} />
    </div>
  );
}

export default ProactivePanel;
