import {
  Alert,
  Badge,
  Button,
  Modal,
  NumberInput,
  Select,
  Skeleton,
  Switch,
  Tabs,
  Text,
  TextInput,
  useComputedColorScheme,
} from "@mantine/core";
import { useReducedMotion } from "@mantine/hooks";
import { useMutation, useQuery, useQueryClient } from "@tanstack/react-query";
import type { PluginConfigField, PluginEntry } from "@xder/contracts";
import { Suspense, useEffect, useState } from "react";
import { pluginApi, pluginCatalogKey } from "./api";
import { PLUGIN_PANELS, PluginPanelBoundary } from "./panels/registry";
import { PluginUiFrame } from "./PluginUiFrame";
import { DEFAULT_CHARACTER_ID } from "./scope";
import styles from "./PluginSettings.module.css";
import type { PluginDetailEntry, PluginPackageUi } from "./types";

type TabName = "panel" | "ui" | "overview" | "config" | "logs" | "data";
const TAB_LABELS: Record<TabName, string> = {
  panel: "设置",
  ui: "界面",
  overview: "概览",
  config: "配置",
  logs: "日志",
  data: "数据",
};
/**
 * The tabs one plugin shows on its detail page, and which one opens first.
 *
 * A plugin that ships its own panel leads with 设置 and keeps 数据 as a last,
 * secondary stop; that panel replaces the shared 概览 template. Every other
 * plugin keeps the shared template: a package `ui` wins the first tab and a
 * plain package starts on 概览.
 */
function planTabs({
  hasPanel,
  hasUi,
  hasConfig,
}: {
  hasPanel: boolean;
  hasUi: boolean;
  hasConfig: boolean;
}): { tabs: TabName[]; defaultTab: TabName } {
  if (hasPanel) {
    const tabs: TabName[] = ["panel"];
    if (hasUi) tabs.push("ui");
    if (hasConfig) tabs.push("config");
    tabs.push("logs", "data");
    return { tabs, defaultTab: "panel" };
  }
  const tabs: TabName[] = hasUi ? ["ui"] : [];
  tabs.push("overview", "config", "logs", "data");
  return { tabs, defaultTab: hasUi ? "ui" : "overview" };
}
/**
 * 清单 `ui` 块里宿主敢当真用的两项：`entry` 与 `title`，且只收字符串。
 *
 * `entry` 才是「有没有一个可嵌的 iframe 界面」的判据：官方原生插件（live2d）会声明
 * `ui.slots` 把界面交给命名槽位，却没有 `ui.entry`；只判 `ui` 块存在就会给这种插件
 * 去拉一个不存在的页面。`title` 只用来给 iframe 起可访问名。
 */
function readPluginUi(plugin: PluginDetailEntry): PluginPackageUi | null {
  const raw: unknown = plugin.ui;
  if (typeof raw !== "object" || raw === null || Array.isArray(raw))
    return null;
  const record = raw as Record<string, unknown>;
  const entry = typeof record.entry === "string" ? record.entry.trim() : "";
  return {
    // 空串等于没写：后端对没有入口的包输出 `"entry": ""`，空格同样不算。
    entry: entry === "" ? undefined : entry,
    title: typeof record.title === "string" ? record.title : undefined,
  };
}
type VoiceDiagnostics = {
  active?: boolean;
  uptimeMs?: number;
  poolRefs?: number;
  speakerProfiles?: number;
  audioFiles?: number;
  audioBytes?: number;
  voice?: {
    breeze?: { state?: string; message?: string };
    asr?: { state?: string; message?: string };
  };
};
type DeclarativeDiagnostics = {
  skills?: number;
  mcpServers?: number;
  tools?: number;
  skillHashes?: Record<string, string>;
};
type HostToolsDiagnostics = {
  active?: boolean;
  uptimeMs?: number;
  mode?: string;
  tools?: string[];
  toolCount?: number;
  totalCalls?: number;
  failedCalls?: number;
  lastDurationMs?: number;
};
type ProactiveRecord = {
  at: string;
  outcome: string;
  reason?: string;
  messageId?: string;
  chars?: number;
  durationMs?: number;
};
type ProactiveEntry = { at: string; kind: string; text: string };
type ProactiveDiagnostics = {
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
  timezone?: string;
  quietStart?: string;
  quietEnd?: string;
};

type IterativePersonaEditRecord = {
  at: string;
  action: string;
  chars: number;
  version: number;
};
type IterativePersonaDiagnostics = {
  active?: boolean;
  enabled?: boolean;
  allowSelfEdit?: boolean;
  persona?: {
    content?: string;
    chars?: number;
    version?: number;
    updatedAt?: string;
  };
  totalEdits?: number;
  maxChars?: number;
  recent?: IterativePersonaEditRecord[];
  tools?: string[];
};

type PluginDiagnostics = VoiceDiagnostics &
  DeclarativeDiagnostics &
  HostToolsDiagnostics &
  ProactiveDiagnostics &
  IterativePersonaDiagnostics;

function iterativePersonaActionLabel(action?: string) {
  if (action === "replace") return "整段改写";
  if (action === "append") return "追加新认识";
  if (action === "clear") return "清空重写";
  return action || "修改";
}

function proactiveReasonLabel(reason?: string) {
  const labels: Record<string, string> = {
    disabled: "主动生活已关闭",
    stopped: "插件未运行",
    quiet_hours: "当前在免打扰时段",
    no_conversation: "还没有真实对话",
    talked_recently: "刚聊过，先安静",
    daily_limit: "今日主动开口已达上限",
    non_speech_limit: "今日非开口唤醒已达上限",
    unanswered_backoff: "连续没得到回应，暂停主动开口",
    spoke_gap: "距上次主动开口还太近",
    silent_cooldown: "上次选择沉默后的冷却",
    action_cooldown: "上次写日记/便条后的冷却",
    failure_backoff: "上次失败后的退避",
    drive_not_ready: "心里的劲儿还没攒够",
    mock_model: "演示模型不会触发真实主动消息",
    session_busy: "当前会话正在回复，不插话",
    model_error: "模型调用失败，已退避",
    model_unavailable: "模型当前不可用",
    invalid_decision: "模型返回的自主决定无效",
    invalid_speech: "主动消息为空或过长",
    invalid_private_action: "私人记录为空或过长",
    self_action_disabled: "私人行动未开启",
    speech_daily_limit: "今日主动开口额度已用完",
    user_replied_during_generation: "你刚回了消息，本次主动消息作废",
    message_store_error: "主动消息写入失败",
    state_unavailable: "状态保存失败",
    duplicate_or_skip: "没有新的话要说",
    chosen_silence: "自己选择暂时不说",
  };
  return reason ? (labels[reason] ?? reason) : "等待下一次判断";
}

function proactiveOutcomeLabel(outcome?: string) {
  const labels: Record<string, string> = {
    sent: "主动开口",
    silent: "保持沉默",
    diary: "写了日记",
    note: "记了便条",
    failed: "本轮失败",
  };
  return outcome ? (labels[outcome] ?? outcome) : "尚无记录";
}

function formatClock(value?: string) {
  if (!value) return "—";
  const parsed = new Date(value);
  return Number.isNaN(parsed.getTime()) ? value : parsed.toLocaleString("zh-CN");
}

function stateLabel(plugin: PluginEntry) {
  if (!plugin.installed) return "未安装";
  if (plugin.state === "active") return "运行中";
  if (plugin.state === "error") return "启动失败";
  return plugin.enabled ? "等待启用" : "已停用";
}
function stateColor(plugin: PluginEntry) {
  return plugin.state === "active"
    ? "green"
    : plugin.state === "error"
      ? "red"
      : plugin.installed
        ? "yellow"
        : "gray";
}
function formatBytes(bytes: number) {
  if (!Number.isFinite(bytes) || bytes <= 0) return "0 B";
  if (bytes < 1024) return `${bytes} B`;
  if (bytes < 1024 * 1024) return `${(bytes / 1024).toFixed(1)} KiB`;
  return `${(bytes / 1024 / 1024).toFixed(2)} MiB`;
}
function formatUptime(ms: number) {
  if (!Number.isFinite(ms) || ms <= 0) return "—";
  const s = Math.floor(ms / 1000);
  return s < 60 ? `${s} 秒` : `${Math.floor(s / 60)} 分 ${s % 60} 秒`;
}

// 名字里带 threshold / scale 的 number 字段是比例或强度（声纹阈值、voice 的 cfgScale），
// 其余整数项（seed、条数上限、分钟数）继续用整步长和整数显示。
const FRACTIONAL_KEY = /threshold|scale/i;

function ConfigFieldInput({
  field,
  value,
  onChange,
}: {
  field: PluginConfigField;
  value: unknown;
  onChange: (value: unknown) => void;
}) {
  if (field.type === "boolean")
    return (
      <Switch
        label={field.label}
        description={field.description}
        checked={Boolean(value)}
        onChange={(e) => onChange(e.currentTarget.checked)}
      />
    );
  if (field.type === "number") {
    const fractional = FRACTIONAL_KEY.test(field.key);
    return (
      <NumberInput
        label={field.label}
        description={field.description}
        value={typeof value === "number" ? value : Number(value ?? 0)}
        min={field.min}
        max={field.max}
        step={fractional ? 0.01 : 1}
        decimalScale={fractional ? 2 : 0}
        onChange={(next) =>
          onChange(typeof next === "number" ? next : Number(next) || 0)
        }
      />
    );
  }
  if (field.type === "select")
    return (
      <Select
        label={field.label}
        description={field.description}
        value={String(value ?? field.default ?? "")}
        data={(field.options ?? []).map((o) => ({
          value: o.value,
          label: o.label,
        }))}
        onChange={(next) => onChange(next ?? "")}
        allowDeselect={false}
      />
    );
  return (
    <TextInput
      label={field.label}
      description={field.description}
      value={String(value ?? "")}
      placeholder={field.placeholder}
      type={field.secret ? "password" : "text"}
      onChange={(e) => onChange(e.currentTarget.value)}
    />
  );
}

function ConfigForm({
  plugin,
  saving,
  onSave,
}: {
  plugin: PluginEntry;
  saving: boolean;
  onSave: (config: Record<string, unknown>) => void;
}) {
  const [draft, setDraft] = useState<Record<string, unknown>>(() => ({
    ...Object.fromEntries(
      Object.entries(plugin.config).map(([key, value]) => [
        key,
        plugin.configSchema.find((field) => field.key === key)?.secret
          ? ""
          : value,
      ]),
    ),
  }));
  const groups = new Map<string, PluginConfigField[]>();
  for (const field of plugin.configSchema) {
    const group = field.group ?? "设置";
    const list = groups.get(group) ?? [];
    list.push(field);
    groups.set(group, list);
  }
  const update = (key: string, value: unknown) =>
    setDraft((old) => ({ ...old, [key]: value }));
  return (
    <form
      className={styles.configForm}
      onSubmit={(e) => {
        e.preventDefault();
        onSave(draft);
      }}
    >
      {[...groups.entries()].map(([group, fields]) => (
        <section key={group} className={styles.configGroup}>
          <h4>{group}</h4>
          <div className={styles.fields}>
            {fields
              .filter((f) => !f.advanced)
              .map((field) => (
                <ConfigFieldInput
                  key={field.key}
                  field={field}
                  value={draft[field.key]}
                  onChange={(value) => update(field.key, value)}
                />
              ))}
          </div>
          {fields.some((f) => f.advanced) && (
            <details className={styles.advanced}>
              <summary>高级设置</summary>
              <div className={styles.fields}>
                {fields
                  .filter((f) => f.advanced)
                  .map((field) => (
                    <ConfigFieldInput
                      key={field.key}
                      field={field}
                      value={draft[field.key]}
                      onChange={(value) => update(field.key, value)}
                    />
                  ))}
              </div>
            </details>
          )}
        </section>
      ))}
      <div className={styles.formActions}>
        <Button
          variant="default"
          type="button"
          disabled={saving}
          onClick={() =>
            setDraft(
              Object.fromEntries(
                plugin.configSchema.map((f) => [
                  f.key,
                  f.secret ? "" : f.default,
                ]),
              ),
            )
          }
        >
          恢复默认
        </Button>
        <Button type="submit" loading={saving}>
          保存并应用
        </Button>
      </div>
      <p className={styles.note}>
        配置只作用于当前人物的该插件实例；保存会校验并热重建该人物运行时，通话期间不能修改。
      </p>
    </form>
  );
}

function VoiceOverview({
  plugin,
  diagnostics,
}: {
  plugin: PluginEntry;
  diagnostics: VoiceDiagnostics;
}) {
  const breeze = diagnostics.voice?.breeze?.state ?? "stopped";
  const asr = diagnostics.voice?.asr?.state ?? "stopped";
  return (
    <div className={styles.overview}>
      <div className={styles.statGrid}>
        <div className={styles.stat}>
          <span>运行状态</span>
          <strong>{stateLabel(plugin)}</strong>
          <small>运行 {formatUptime(diagnostics.uptimeMs ?? 0)}</small>
        </div>
        <div className={styles.stat}>
          <span>Breeze TTS</span>
          <strong data-state={breeze}>{breeze}</strong>
          <small>
            {diagnostics.voice?.breeze?.message ?? "点击语音功能时按需启动"}
          </small>
        </div>
        <div className={styles.stat}>
          <span>SenseVoice ASR</span>
          <strong data-state={asr}>{asr}</strong>
          <small>{diagnostics.voice?.asr?.message ?? "等待加载"}</small>
        </div>
        <div className={styles.stat}>
          <span>声纹档案</span>
          <strong>{diagnostics.speakerProfiles ?? 0}</strong>
          <small>只属于当前人物</small>
        </div>
        <div className={styles.stat}>
          <span>语音附件</span>
          <strong>{diagnostics.audioFiles ?? 0} 个</strong>
          <small>{formatBytes(diagnostics.audioBytes ?? 0)}</small>
        </div>
        <div className={styles.stat}>
          <span>共享引擎租约</span>
          <strong>{diagnostics.poolRefs ?? 0}</strong>
          <small>权重池化，状态按人物隔离</small>
        </div>
      </div>
      <Alert color="blue" title="官方语音插件">
        语音条、实时通话、声纹与本地 TTS/ASR
        都由该插件独立管理。停用或卸载不会删除已有语音数据。
      </Alert>
    </div>
  );
}
function DeclarativeOverview({
  diagnostics,
}: {
  diagnostics: DeclarativeDiagnostics;
}) {
  return (
    <div className={styles.statGrid}>
      <div className={styles.stat}>
        <span>MCP 子进程</span>
        <strong>{diagnostics.mcpServers ?? 0}</strong>
        <small>仅当前人物实例</small>
      </div>
      <div className={styles.stat}>
        <span>工具</span>
        <strong>{diagnostics.tools ?? 0}</strong>
        <small>经统一工具循环调用</small>
      </div>
      <div className={styles.stat}>
        <span>技能</span>
        <strong>{diagnostics.skills ?? 0}</strong>
        <small>随插件包只读加载</small>
      </div>
    </div>
  );
}

function HostToolsOverview({
  diagnostics,
}: {
  diagnostics: HostToolsDiagnostics;
}) {
  const tools = diagnostics.tools ?? [];
  return (
    <div className={styles.overview}>
      <div className={styles.statGrid}>
        <div className={styles.stat}>
          <span>提供工具</span>
          <strong>{diagnostics.toolCount ?? tools.length} 个</strong>
          <small>{tools.length > 0 ? tools.join(" / ") : "无"}</small>
        </div>
        <div className={styles.stat}>
          <span>权限模式</span>
          <strong>只读自动</strong>
          <small>无需审批，不执行 shell</small>
        </div>
        <div className={styles.stat}>
          <span>运行状态</span>
          <strong>{diagnostics.active ? "运行中" : "未运行"}</strong>
          <small>运行 {formatUptime(diagnostics.uptimeMs ?? 0)}</small>
        </div>
        <div className={styles.stat}>
          <span>累计查询</span>
          <strong>{diagnostics.totalCalls ?? 0}</strong>
          <small>失败 {diagnostics.failedCalls ?? 0}</small>
        </div>
        <div className={styles.stat}>
          <span>最近耗时</span>
          <strong>
            {diagnostics.lastDurationMs !== undefined
              ? `${diagnostics.lastDurationMs} ms`
              : "—"}
          </strong>
          <small>含 CPU 采样等待时间</small>
        </div>
        <div className={styles.stat}>
          <span>数据来源</span>
          <strong>宿主机</strong>
          <small>不是浏览器或手机设备</small>
        </div>
      </div>
      <Alert color="blue" title="宿主只读工具边界">
        只返回时间与宿主机状态摘要：主机名、系统与架构、逻辑核数、CPU
        使用率、内存、运行时长和服务进程信息。不执行命令行、不读写文件、不读取环境变量或凭据；查询自动放行，不再逐条审批。
      </Alert>
    </div>
  );
}

function HostToolsData({ diagnostics }: { diagnostics: HostToolsDiagnostics }) {
  const tools = diagnostics.tools ?? [];
  return (
    <div className={styles.dataPanel}>
      <h4>当前人物的只读宿主查询</h4>
      <div className={styles.dataRows}>
        <div>
          <span>工具</span>
          <strong>{tools.length > 0 ? tools.join("、") : "—"}</strong>
        </div>
        <div>
          <span>权限模式</span>
          <strong>只读自动，无审批队列</strong>
        </div>
        <div>
          <span>累计 / 失败</span>
          <strong>
            {diagnostics.totalCalls ?? 0} / {diagnostics.failedCalls ?? 0}
          </strong>
        </div>
      </div>
      <p className={styles.note}>
        这里仅保存按人物隔离的调用次数与耗时，不保存查询结果到数据库。CPU
        使用率与内存来自宿主机实时采样；平台无法可靠提供的指标会省略，不伪造数值。
      </p>
    </div>
  );
}


function ProactiveOverview({
  diagnostics,
}: {
  diagnostics: ProactiveDiagnostics;
}) {
  const drive = diagnostics.drivePercent ?? 0;
  const threshold = diagnostics.thresholdPercent ?? 80;
  const lastWake = diagnostics.lastOutcome ?? diagnostics.lastWakeKind;
  return (
    <div className={styles.overview}>
      <div className={styles.statGrid}>
        <div className={styles.stat}>
          <span>自主状态</span>
          <strong>{diagnostics.enabled ? "主动生活中" : "已关闭"}</strong>
          <small>{diagnostics.enabled ? "攒够劲儿才会醒来" : "打开总开关后才会运行自主回合"}</small>
        </div>
        <div className={styles.stat}>
          <span>此刻的劲儿</span>
          <strong>{drive.toFixed(1)}%</strong>
          <small>醒来阈值 {threshold.toFixed(1)}%</small>
        </div>
        <div className={styles.stat}>
          <span>今日主动开口</span>
          <strong>
            {diagnostics.spokenToday ?? 0} / {diagnostics.maxPerDay ?? 0}
          </strong>
          <small>连续未回复 {diagnostics.unanswered ?? 0} 次</small>
        </div>
        <div className={styles.stat}>
          <span>今日非开口唤醒</span>
          <strong>
            {diagnostics.quietToday ?? 0} / {diagnostics.maxSilentPerDay ?? 0}
          </strong>
          <small>沉默、私人行动和失败共用</small>
        </div>
        <div className={styles.stat}>
          <span>最近一次决定</span>
          <strong>{proactiveOutcomeLabel(lastWake)}</strong>
          <small>{formatClock(diagnostics.lastWakeAt)}</small>
        </div>
        <div className={styles.stat}>
          <span>当前等待原因</span>
          <strong style={{ fontSize: "1rem" }}>
            {proactiveReasonLabel(diagnostics.lastGateReason)}
          </strong>
          <small>{formatClock(diagnostics.lastGateAt)}</small>
        </div>
      </div>
      <Alert
        color={diagnostics.enabled ? "blue" : "gray"}
        title="主动生活边界"
      >
        她会根据自己的劲儿、最近的真正对话、作息和额度，选择主动对你说一条话、在自己的私密目录写日记或便条，或什么都不做。目标会话未指定时使用当前人物最近更新的对话；生成期间不插话、未回复会退避、免打扰时段不运行。这里不开放网页浏览、对外发帖、联系他人或任意电脑工具。
      </Alert>
    </div>
  );
}

function ProactiveData({ diagnostics }: { diagnostics: ProactiveDiagnostics }) {
  const recent = [...(diagnostics.recent ?? [])].reverse().slice(0, 12);
  const entries = [...(diagnostics.entries ?? [])].reverse().slice(0, 12);
  return (
    <div className={styles.dataPanel}>
      <h4>自主生活账本</h4>
      <div className={styles.dataRows}>
        <div>
          <span>累计 主动开口 / 沉默 / 私人行动 / 失败</span>
          <strong>
            {diagnostics.totalSpoken ?? 0} / {diagnostics.totalSilent ?? 0} /{" "}
            {diagnostics.totalActions ?? 0} / {diagnostics.totalFailures ?? 0}
          </strong>
        </div>
        <div>
          <span>连续空醒 / 连续失败</span>
          <strong>
            {diagnostics.consecutiveSilent ?? 0} / {diagnostics.failureStreak ?? 0}
          </strong>
        </div>
        <div>
          <span>上次主动开口</span>
          <strong>{formatClock(diagnostics.lastSpokeAt)}</strong>
        </div>
        <div>
          <span>免打扰时段 / 时区</span>
          <strong>
            {diagnostics.quietStart && diagnostics.quietEnd
              ? `${diagnostics.quietStart}–${diagnostics.quietEnd}`
              : "未设置"}{" "}
            · {diagnostics.timezone || "local"}
          </strong>
        </div>
      </div>
      <p className={styles.note}>
        状态、额度与记录只属于当前人物，保存在她的插件目录；这里的内容不会自动注入每轮聊天，也不会替她说做过没做成的事。卸载插件默认保留这些数据。
      </p>
      <h4>最近自主记录</h4>
      {recent.length === 0 ? (
        <p className={styles.note}>尚无自主回合记录。</p>
      ) : (
        <div className={styles.logList} aria-label="最近自主记录">
          {recent.map((record, index) => (
            <div key={`${record.at}-${index}`} className={styles.logRow}>
              <div>
                <time>{formatClock(record.at)}</time>{" "}
                <Badge size="xs" variant="light">
                  {proactiveOutcomeLabel(record.outcome)}
                </Badge>
                {record.reason && <span> {proactiveReasonLabel(record.reason)}</span>}
                {record.chars ? <span> · {record.chars} 字</span> : null}
                {record.durationMs ? <span> · {record.durationMs} ms</span> : null}
              </div>
            </div>
          ))}
        </div>
      )}
      <h4>最近的私密日记与便条</h4>
      {entries.length === 0 ? (
        <p className={styles.note}>她还没写过自己的日记或便条。</p>
      ) : (
        <div className={styles.logList} aria-label="私密日记与便条">
          {entries.map((entry, index) => (
            <div key={`${entry.at}-${index}`} className={styles.logRow}>
              <div>
                <time>{formatClock(entry.at)}</time>{" "}
                <Badge size="xs" variant="light">
                  {entry.kind === "diary" ? "日记" : "便条"}
                </Badge>
              </div>
              <pre>{entry.text}</pre>
            </div>
          ))}
        </div>
      )}
    </div>
  );
}

function IterativePersonaOverview({
  diagnostics,
}: {
  diagnostics: IterativePersonaDiagnostics;
}) {
  const persona = diagnostics.persona;
  const content = persona?.content ?? "";
  const chars = persona?.chars ?? content.length;
  const maxChars = diagnostics.maxChars ?? 6000;
  const enabled = diagnostics.active && diagnostics.enabled === true;
  const editable = enabled && diagnostics.allowSelfEdit === true;
  return (
    <div className={styles.overview}>
      <div className={styles.statGrid}>
        <div className={styles.stat}>
          <span>自迭代状态</span>
          <strong>{enabled ? "迭代中" : "已关闭"}</strong>
          <small>
            {enabled
              ? "这份文档会在每次对话作为系统提示携带"
              : "打开插件总开关后才会携带和迭代"}
          </small>
        </div>
        <div className={styles.stat}>
          <span>当前版本</span>
          <strong>v{persona?.version ?? 0}</strong>
          <small>{formatClock(persona?.updatedAt)}</small>
        </div>
        <div className={styles.stat}>
          <span>迭代人格字数</span>
          <strong>
            {chars} / {maxChars}
          </strong>
          <small>由她自己决定写多少，不是固定问卷</small>
        </div>
        <div className={styles.stat}>
          <span>模型自我编辑</span>
          <strong>{editable ? "可以修改" : "只读"}</strong>
          <small>
            {editable
              ? "可调用 iterative_persona_edit 替换或追加"
              : diagnostics.allowSelfEdit
                ? "插件当前未运行"
                : "配置已关闭模型编辑工具"} 
          </small>
        </div>
      </div>
      <Alert
        color={enabled ? "blue" : "gray"}
        title="这是她自己写下的人格"
      >
        性格、情绪反应、习惯、底线与原则、偏好和厌恶、相处方式、目标或想成为的样子，都由她自己决定记什么、改什么。每次对话会把她当前写下的内容作为系统提示带给模型；这里不记录她的思考过程，也不会赋予新工具、权限或覆盖核心安全边界。
      </Alert>
      <div className={styles.selfDocs}>
        <article className={styles.selfDoc} data-empty={content ? undefined : true}>
          <header>
            <strong>迭代人格</strong>
            <span>
              v{persona?.version ?? 0} · {chars} 字
              {persona?.updatedAt ? ` · ${formatClock(persona.updatedAt)}` : ""}
            </span>
          </header>
          <pre>
            {content || "她还没有写下自己的迭代人格。等她第一次调用编辑工具后，内容会出现在这里。"}
          </pre>
        </article>
      </div>
    </div>
  );
}

function IterativePersonaData({
  diagnostics,
}: {
  diagnostics: IterativePersonaDiagnostics;
}) {
  const recent = [...(diagnostics.recent ?? [])].reverse();
  const persona = diagnostics.persona;
  const last = recent[0];
  return (
    <div className={styles.dataPanel}>
      <h4>迭代人格账本</h4>
      <div className={styles.dataRows}>
        <div>
          <span>累计自我修改</span>
          <strong>{diagnostics.totalEdits ?? 0} 次</strong>
        </div>
        <div>
          <span>当前版本 / 字数</span>
          <strong>
            v{persona?.version ?? 0} · {persona?.chars ?? 0} / {diagnostics.maxChars ?? 6000}
          </strong>
        </div>
        <div>
          <span>最近一次修改</span>
          <strong>{formatClock(last?.at ?? persona?.updatedAt)}</strong>
        </div>
      </div>
      <p className={styles.note}>
        账本只记录修改方式、字数、版本和时间，不记录她的思考过程或正文。迭代人格属于当前人物，保存在她的插件目录；停用或卸载插件默认保留文档，重新启用后继续使用。
      </p>
      <h4>最近修改记录</h4>
      {recent.length === 0 ? (
        <p className={styles.note}>她还没有修改过自己的迭代人格。</p>
      ) : (
        <div className={styles.logList} aria-label="迭代人格修改记录">
          {recent.map((record, index) => (
            <div key={`${record.at}-${record.version}-${index}`} className={styles.logRow}>
              <div>
                <time>{formatClock(record.at)}</time>{" "}
                <Badge size="xs" variant="light">
                  {iterativePersonaActionLabel(record.action)}
                </Badge>
                <span>
                  {" "}· v{record.version} · {record.chars} 字
                </span>
              </div>
            </div>
          ))}
        </div>
      )}
    </div>
  );
}

function LogsPanel({
  characterId,
  pluginId,
}: {
  characterId: string;
  pluginId: string;
}) {
  const [level, setLevel] = useState("all");
  const logs = useQuery({
    queryKey: ["character-plugin-logs", characterId, pluginId],
    queryFn: () => pluginApi.logs(pluginId, 100, characterId),
    refetchInterval: 3000,
  });
  const items = (logs.data?.logs ?? []).filter(
    (entry) => level === "all" || entry.level === level,
  );
  return (
    <div className={styles.logs}>
      <div className={styles.logToolbar}>
        <Select
          size="xs"
          aria-label="日志级别"
          value={level}
          onChange={(v) => setLevel(v ?? "all")}
          data={[
            { value: "all", label: "全部级别" },
            { value: "debug", label: "调试" },
            { value: "info", label: "信息" },
            { value: "warn", label: "警告" },
            { value: "error", label: "错误" },
          ]}
        />
        <Button size="xs" variant="default" onClick={() => void logs.refetch()}>
          刷新
        </Button>
      </div>
      {logs.isPending ? (
        <Skeleton height={120} />
      ) : logs.isError ? (
        <Alert color="red">{logs.error.message}</Alert>
      ) : items.length === 0 ? (
        <p className={styles.empty}>
          当前没有日志。插件启动、任务和错误会记录在这里；不会记录原始音频、转写全文、声纹向量、密钥或自动生成的正文。
        </p>
      ) : (
        <div className={styles.logList} aria-label="插件日志">
          {items.map((entry, index) => (
            <div
              key={`${entry.timestamp}-${index}`}
              className={styles.logRow}
              data-level={entry.level}
            >
              <div>
                <time>{entry.timestamp}</time>
                <Badge
                  size="xs"
                  color={
                    entry.level === "error"
                      ? "red"
                      : entry.level === "warn"
                        ? "yellow"
                        : "gray"
                  }
                  variant="light"
                >
                  {entry.level}
                </Badge>
                <code>{entry.event}</code>
              </div>
              {entry.fields && Object.keys(entry.fields).length > 0 && (
                <pre>{JSON.stringify(entry.fields)}</pre>
              )}
            </div>
          ))}
        </div>
      )}
    </div>
  );
}

function DataPanel({
  diagnostics,
}: {
  diagnostics: VoiceDiagnostics & DeclarativeDiagnostics;
}) {
  return (
    <div className={styles.dataPanel}>
      <h4>当前人物作用域</h4>
      <p>
        插件配置、日志、声纹、音频、技能哈希和外部进程都属于这个人物卡。卸载插件默认保留数据，其他人物无法读取。
      </p>
      <div className={styles.dataRows}>
        <div>
          <span>声纹档案</span>
          <strong>{diagnostics.speakerProfiles ?? 0}</strong>
        </div>
        <div>
          <span>语音附件</span>
          <strong>
            {diagnostics.audioFiles ?? 0} 个 /{" "}
            {formatBytes(diagnostics.audioBytes ?? 0)}
          </strong>
        </div>
        <div>
          <span>MCP 子进程</span>
          <strong>{diagnostics.mcpServers ?? 0}</strong>
        </div>
        <div>
          <span>随包技能</span>
          <strong>{diagnostics.skills ?? 0}</strong>
        </div>
      </div>
      {diagnostics.skillHashes &&
        Object.keys(diagnostics.skillHashes).length > 0 && (
          <div className={styles.hashes}>
            {Object.entries(diagnostics.skillHashes).map(([name, hash]) => (
              <div key={name}>
                <span>{name}</span>
                <code title={hash}>{hash.slice(0, 16)}…</code>
              </div>
            ))}
          </div>
        )}
      <p className={styles.note}>
        数据清理和导出属于后续受保护操作；当前版本不会自动删除历史录音或声纹档案。
      </p>
    </div>
  );
}

/** The shared per-plugin overview; also the safety net under a broken panel. */
function SharedOverview({
  plugin,
  diagnostics,
}: {
  plugin: PluginEntry;
  diagnostics: PluginDiagnostics;
}) {
  if (plugin.id === "voice")
    return <VoiceOverview plugin={plugin} diagnostics={diagnostics} />;
  if (plugin.id === "terminal")
    return <HostToolsOverview diagnostics={diagnostics} />;
  if (plugin.id === "proactive")
    return <ProactiveOverview diagnostics={diagnostics} />;
  if (plugin.id === "iterative-persona")
    return <IterativePersonaOverview diagnostics={diagnostics} />;
  return <DeclarativeOverview diagnostics={diagnostics} />;
}

/** Shown while a plugin's own panel module is still being fetched. */
function PluginPanelLoading({ name }: { name: string }) {
  return (
    <div className={styles.panelStage} role="status" aria-live="polite">
      <Text size="xs" c="dimmed">
        正在加载{name}的专属设置界面…
      </Text>
      <Skeleton height={16} radius="sm" />
      <Skeleton height={88} radius="md" />
    </div>
  );
}

/**
 * Shown when a plugin's own panel cannot be imported or throws while
 * rendering. The plugin itself keeps working: the shared overview, config,
 * logs and data tabs are still there, and a reload retries the import.
 */
function PluginPanelFallback({
  plugin,
  diagnostics,
}: {
  plugin: PluginEntry;
  diagnostics: PluginDiagnostics;
}) {
  return (
    <div className={styles.panelStage}>
      <Alert color="yellow" title="专属设置界面暂时不可用">
        这个插件的自定义面板没有加载成功，先显示通用概览；「配置」「日志」「数据」页签仍然可用。刷新页面后会重新加载面板。
      </Alert>
      <SharedOverview plugin={plugin} diagnostics={diagnostics} />
    </div>
  );
}

export function PluginSettings({
  opened,
  onClose,
  characterId = DEFAULT_CHARACTER_ID,
  initialPluginId,
}: {
  opened: boolean;
  onClose: () => void;
  characterId?: string;
  /**
   * 打开时先选中哪个插件。Home 的「模型配置」用它把用户直接送到 core-chat 的设置页；
   * 不传就沿用上一次的选择（插件中心的默认行为）。
   */
  initialPluginId?: string;
}) {
  const queryClient = useQueryClient();
  const reduceMotion = useReducedMotion();
  // A callback ref in state retries the reveal once Mantine has mounted the
  // portalled dialog body (the aside does not exist on the first effect).
  const [pluginList, setPluginList] = useState<HTMLElement | null>(null);
  const [tabsView, setTabsView] = useState<HTMLDivElement | null>(null);
  const [selectedId, setSelectedId] = useState("voice");
  // Tagged with its plugin: another package starts on its own default tab
  // instead of inheriting the previous choice.
  const [tabChoice, setTabChoice] = useState<{
    pluginId: string;
    tab: TabName;
  } | null>(null);
  const [confirmUninstall, setConfirmUninstall] = useState(false);
  // "auto" is resolved to the scheme the page actually paints with.
  const theme = useComputedColorScheme("light");
  const catalog = useQuery({
    queryKey: pluginCatalogKey(characterId),
    queryFn: ({ signal }) => pluginApi.catalog(characterId, signal),
    refetchInterval: (query) =>
      opened &&
      query.state.data?.plugins.some(
        (plugin) => plugin.id === "proactive" && plugin.state === "active",
      )
        ? 3_000
        : false,
  });
  const mutation = useMutation({
    mutationFn: async (action: {
      kind: "install" | "uninstall" | "enabled" | "config";
      id: string;
      enabled?: boolean;
      config?: Record<string, unknown>;
    }) => {
      if (action.kind === "install")
        return pluginApi.install(action.id, characterId);
      if (action.kind === "uninstall")
        return pluginApi.uninstall(action.id, characterId);
      if (action.kind === "enabled")
        return pluginApi.setEnabled(
          action.id,
          Boolean(action.enabled),
          characterId,
        );
      return pluginApi.updateConfig(
        action.id,
        action.config ?? {},
        characterId,
      );
    },
    onSuccess: (data) => {
      queryClient.setQueryData(pluginCatalogKey(characterId), data);
      setConfirmUninstall(false);
    },
  });
  useEffect(() => {
    if (!opened) {
      setConfirmUninstall(false);
      mutation.reset();
      return;
    }
    // 只有调用方明确指定了插件时才改选中项；否则保持用户上次停留的位置。
    if (initialPluginId) {
      setSelectedId(initialPluginId);
      setTabChoice(null);
      setConfirmUninstall(false);
    }
  }, [opened, initialPluginId]);
  const selected =
    catalog.data?.plugins.find((p) => p.id === selectedId) ??
    catalog.data?.plugins[0];
  const pending = mutation.isPending && mutation.variables?.id === selected?.id;
  const diagnostics = (selected?.diagnostics ?? {}) as PluginDiagnostics;
  const selectedUi = selected ? readPluginUi(selected) : null;
  // 有 ui 块不等于有界面：只有 ui.entry 非空，详情页才真的有一个可嵌的页面。
  const selectedUiEntry = selectedUi?.entry ?? "";
  // A registered panel owns the first tab; every other plugin keeps the
  // shared 概览 / 配置 / 日志 / 数据 template.
  const ActivePanel = selected ? (PLUGIN_PANELS[selected.id] ?? null) : null;
  const { tabs, defaultTab } = planTabs({
    hasPanel: ActivePanel !== null,
    hasUi: selectedUiEntry !== "",
    hasConfig: Boolean(selected?.configSchema.length),
  });
  const chosenTab =
    tabChoice && tabChoice.pluginId === selected?.id
      ? tabChoice.tab
      : defaultTab;
  // A catalog refresh can drop the panel, interface or config schema an open
  // tab pointed at; fall back to the first tab the plugin still offers.
  const tab = tabs.includes(chosenTab) ? chosenTab : defaultTab;
  const setTab = (next: TabName) => {
    if (selected) setTabChoice({ pluginId: selected.id, tab: next });
  };
  // The phone layout turns the plugin picker into a horizontal strip. Keep the
  // current plugin in view when the dialog opens or the selection changes;
  // the desktop sidebar (no horizontal overflow) is left untouched.
  useEffect(() => {
    const list = pluginList;
    if (!opened || !list || list.scrollWidth <= list.clientWidth) return;
    const card = list.querySelector<HTMLElement>("[data-selected]");
    if (!card) return;
    const listRect = list.getBoundingClientRect();
    const cardRect = card.getBoundingClientRect();
    if (cardRect.left >= listRect.left && cardRect.right <= listRect.right)
      return;
    list.scrollTo({
      left:
        list.scrollLeft +
        cardRect.left -
        listRect.left -
        (listRect.width - cardRect.width) / 2,
      behavior: reduceMotion ? "auto" : "smooth",
    });
  }, [
    pluginList,
    opened,
    selected?.id,
    reduceMotion,
    catalog.data?.plugins.length,
  ]);
  return (
    <Modal
      opened={opened}
      onClose={onClose}
      title="人物插件中心"
      centered
      size="74rem"
      radius="lg"
      classNames={{
        content: styles.modalContent,
        body: styles.modalBody,
      }}
    >
      <p className={styles.lead}>
        扩展只从这里进入：原生插件、MCP
        工具与技能都属于当前人物卡，安装、配置、数据和日志彼此隔离。
      </p>
      {catalog.isPending ? (
        <div className={styles.list}>
          <Skeleton height={86} radius="md" />
          <Skeleton height={86} radius="md" />
        </div>
      ) : catalog.isError ? (
        <Alert color="red" title="插件清单读取失败">
          {catalog.error.message}
        </Alert>
      ) : (
        <div className={styles.center}>
          <aside ref={setPluginList} className={styles.list} aria-label="插件列表">
            {catalog.data.plugins.map((plugin) => (
              <button
                key={plugin.id}
                type="button"
                className={styles.card}
                data-selected={plugin.id === selected?.id || undefined}
                data-state={plugin.state}
                onClick={() => {
                  setSelectedId(plugin.id);
                  setTabChoice(null);
                  setConfirmUninstall(false);
                  mutation.reset();
                }}
              >
                <div className={styles.heading}>
                  <div>
                    <h3>{plugin.name}</h3>
                    <span className={styles.version}>
                      {plugin.kind} · v{plugin.version}
                    </span>
                  </div>
                  <div className={styles.badges}>
                    {plugin.core && (
                      <Badge size="sm" color="grape" variant="light">
                        核心
                      </Badge>
                    )}
                    <Badge size="sm" color={stateColor(plugin)} variant="light">
                      {stateLabel(plugin)}
                    </Badge>
                  </div>
                </div>
              </button>
            ))}
          </aside>
          {selected && (
            <section
              className={styles.detail}
              aria-label={`${selected.name}插件详情`}
            >
              <div className={styles.detailHead}>
                <div>
                  <h2>{selected.name}</h2>
                  <p>{selected.description}</p>
                </div>
                <div className={styles.headActions}>
                  {selected.official && (
                    <Badge variant="light" color="blue">
                      官方
                    </Badge>
                  )}
                  {selected.core && (
                    <Badge variant="light" color="grape">
                      核心
                    </Badge>
                  )}
                  {selected.installed ? (
                    <>
                      {/*
                        核心插件是基础能力的提供者（程序本身只提供界面）：停用或卸载都会让
                        界面后面没有实现，所以停用按钮置灰、卸载按钮不出现。已经处于停用状态
                        的核心插件仍然可以点「启用」，那是恢复路径，不是破坏。
                      */}
                      <Button
                        size="xs"
                        variant={selected.enabled ? "default" : "filled"}
                        disabled={pending || (selected.core === true && selected.enabled)}
                        title={
                          selected.core && selected.enabled
                            ? "核心插件不能停用：程序本身只提供界面，关掉它就没有基础能力。"
                            : undefined
                        }
                        onClick={() =>
                          mutation.mutate({
                            kind: "enabled",
                            id: selected.id,
                            enabled: !selected.enabled,
                          })
                        }
                      >
                        {selected.enabled ? "停用" : "启用"}
                      </Button>
                      {selected.core ? null : (
                        <Button
                          size="xs"
                          color="red"
                          variant="subtle"
                          disabled={pending}
                          onClick={() => {
                            if (confirmUninstall) {
                              mutation.mutate({
                                kind: "uninstall",
                                id: selected.id,
                              });
                            } else setConfirmUninstall(true);
                          }}
                        >
                          {confirmUninstall ? "确认卸载" : "卸载"}
                        </Button>
                      )}
                    </>
                  ) : (
                    <Button
                      size="xs"
                      disabled={pending}
                      onClick={() =>
                        mutation.mutate({ kind: "install", id: selected.id })
                      }
                    >
                      安装到当前人物
                    </Button>
                  )}
                </div>
              </div>
              {selected.core && (
                <p className={styles.coreHint}>
                  核心插件：官方基础能力随人物自带，不能卸载也不能停用；要改的是它面板里的设置。
                </p>
              )}
              {mutation.isError && (
                <Alert color="red" mt="sm" title="插件操作失败">
                  {mutation.error.message}
                </Alert>
              )}
              {selected.error && (
                <Alert color="red" mt="sm" title="插件启动失败">
                  {selected.error}
                </Alert>
              )}
              {selected.installed ? (
                <Tabs
                  ref={setTabsView}
                  className={styles.tabs}
                  value={tab}
                  onChange={(value) => {
                    if (value) setTab(value as TabName);
                    if (!tabsView) return;
                    const scroller = tabsView.closest<HTMLElement>(
                      '[class*="modalBody"]',
                    );
                    if (!scroller) return;
                    // Keep the sticky tabs at the top of a deep scroll and show
                    // the newly selected panel from its beginning. Short panels
                    // clamp naturally at the end of the scroll range.
                    const target =
                      scroller.scrollTop +
                      tabsView.getBoundingClientRect().top -
                      scroller.getBoundingClientRect().top;
                    if (scroller.scrollTop > target) {
                      scroller.scrollTo({
                        top: target,
                        behavior: reduceMotion ? "auto" : "smooth",
                      });
                    }
                  }}
                  mt="md"
                >
                  <Tabs.List>
                    {tabs.map((name) => (
                      <Tabs.Tab key={name} value={name}>
                        {TAB_LABELS[name]}
                      </Tabs.Tab>
                    ))}
                  </Tabs.List>
                  {ActivePanel && (
                    <Tabs.Panel value="panel" pt="md">
                      <PluginPanelBoundary
                        key={`${characterId}:${selected.id}`}
                        fallback={
                          <PluginPanelFallback
                            plugin={selected}
                            diagnostics={diagnostics}
                          />
                        }
                      >
                        <Suspense
                          fallback={<PluginPanelLoading name={selected.name} />}
                        >
                          <ActivePanel
                            characterId={characterId}
                            entry={selected}
                          />
                        </Suspense>
                      </PluginPanelBoundary>
                    </Tabs.Panel>
                  )}
                  {selectedUi && selectedUiEntry !== "" && (
                    <Tabs.Panel value="ui" pt="md">
                      <PluginUiFrame
                        key={`${characterId}:${selected.id}`}
                        characterId={characterId}
                        pluginId={selected.id}
                        pluginName={selected.name}
                        uiTitle={selectedUi.title}
                        theme={theme}
                      />
                    </Tabs.Panel>
                  )}
                  {tabs.includes("overview") && (
                    <Tabs.Panel value="overview" pt="md">
                      <SharedOverview
                        plugin={selected}
                        diagnostics={diagnostics}
                      />
                    </Tabs.Panel>
                  )}
                  {tabs.includes("config") && (
                    <Tabs.Panel value="config" pt="md">
                      {selected.enabled ? (
                        <ConfigForm
                          key={`${selected.id}:${selected.updatedAt}:${selected.version}`}
                          plugin={selected}
                          saving={pending}
                          onSave={(config) =>
                            mutation.mutate({
                              kind: "config",
                              id: selected.id,
                              config,
                            })
                          }
                        />
                      ) : (
                        <Alert color="yellow">先启用插件再修改配置。</Alert>
                      )}
                    </Tabs.Panel>
                  )}
                  <Tabs.Panel value="logs" pt="md">
                    {opened && (
                      <LogsPanel
                        characterId={characterId}
                        pluginId={selected.id}
                      />
                    )}
                  </Tabs.Panel>
                  <Tabs.Panel value="data" pt="md">
                    {selected.id === "terminal" ? (
                      <HostToolsData diagnostics={diagnostics} />
                    ) : selected.id === "proactive" ? (
                      <ProactiveData diagnostics={diagnostics} />
                    ) : selected.id === "iterative-persona" ? (
                      <IterativePersonaData diagnostics={diagnostics} />
                    ) : (
                      <DataPanel diagnostics={diagnostics} />
                    )}
                  </Tabs.Panel>
                </Tabs>
              ) : (
                <Alert mt="md" color="gray">
                  这个插件包可从宿主目录加载，但尚未安装到当前人物。安装后才会创建该人物的配置、日志和运行实例。
                </Alert>
              )}
            </section>
          )}
        </div>
      )}
    </Modal>
  );
}
