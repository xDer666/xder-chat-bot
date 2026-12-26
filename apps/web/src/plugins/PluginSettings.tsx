import {
  Alert,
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
import { useMediaQuery, useReducedMotion } from "@mantine/hooks";
import { useMutation, useQuery, useQueryClient } from "@tanstack/react-query";
import type { PluginConfigField, PluginEntry } from "@xder/contracts";
import { m } from "motion/react";
import { Suspense, useLayoutEffect, useRef, useState } from "react";
import { Icon } from "../Icon";
import { QPanelDetails } from "../ui/PanelPrimitives";
import { companionName } from "../WhaleCompanion";
import { pluginApi, pluginCatalogKey } from "./api";
import { sharedConfigFields } from "./panels/panelFields";
import {
  browserPanels,
  PLUGIN_PANELS,
  PluginPanelBoundary,
  type WebPanel,
} from "./panels/registry";
import { PluginSticker } from "./PluginSticker";
import { PluginUiFrame } from "./PluginUiFrame";
import { DEFAULT_CHARACTER_ID } from "./scope";
import styles from "./PluginSettings.module.css";
import type { PluginDetailEntry, PluginPackageUi } from "./types";

const TAB_LABELS = {
  panel: "设置",
  ui: "界面",
  config: "配置",
  more: "更多",
} as const;
type TabName = keyof typeof TAB_LABELS;

type PluginAction =
  | { kind: "install" | "uninstall" }
  | { kind: "enabled"; enabled: boolean }
  | { kind: "config"; config: Record<string, unknown> };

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

function stateLabel(plugin: PluginEntry | WebPanel) {
  if (plugin.state === "local") return "本地";
  if (!plugin.installed) return "未安装";
  if (plugin.state === "active") return "运行中";
  if (plugin.state === "error") return "启动失败";
  return plugin.enabled ? "等待启用" : "已停用";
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
  disabled,
  onChange,
}: {
  field: PluginConfigField;
  value: unknown;
  disabled: boolean;
  onChange: (value: unknown) => void;
}) {
  if (field.type === "boolean")
    return (
      <Switch
        disabled={disabled}
        labelPosition="left"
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
        rightSectionWidth="calc(2 * var(--chat-target-sm))"
        disabled={disabled}
        label={field.label}
        description={field.description}
        value={typeof value === "number" || typeof value === "string" ? value : ""}
        min={field.min}
        max={field.max}
        step={fractional ? 0.01 : 1}
        decimalScale={fractional ? 2 : 0}
        onChange={onChange}
      />
    );
  }
  if (field.type === "select")
    return (
      <Select
        disabled={disabled}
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
      disabled={disabled}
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
  fields,
  saving,
  saved,
  error,
  onEdit,
  onSave,
}: {
  plugin: PluginEntry;
  fields: PluginConfigField[];
  saving: boolean;
  saved: boolean;
  error?: string;
  onEdit: () => void;
  onSave: (patch: Record<string, unknown>, clear: () => void) => void;
}) {
  // 目录会周期刷新。仅覆盖手动修改的值，不把旧快照或其他面板的设置写回去。
  const [draft, setDraft] = useState<Record<string, unknown>>({});
  const stored = (field: PluginConfigField) =>
    field.secret ? "" : (plugin.config[field.key] ?? field.default);
  const changes = Object.fromEntries(
    fields
      .filter((field) => Object.hasOwn(draft, field.key) && draft[field.key] !== stored(field))
      .map(({ key, type }) => [key, type === "number" && draft[key] !== "" ? Number(draft[key]) : draft[key]]),
  );
  const dirty = Object.keys(changes).length > 0;
  const invalid = fields.some(({ key, type }) =>
    type === "number" && Object.hasOwn(changes, key) && !Number.isFinite(changes[key]),
  );
  const resettable = fields.filter((field) => !field.secret && field.default !== undefined);
  const groups = new Map<string, PluginConfigField[]>();
  for (const field of fields) {
    const group = field.group || "设置";
    const items = groups.get(group) ?? [];
    items.push(field);
    groups.set(group, items);
  }

  function renderField(field: PluginConfigField) {
    const { key } = field;
    return (
      <ConfigFieldInput
        key={key}
        field={field}
        disabled={saving}
        value={Object.hasOwn(draft, key) ? draft[key] : stored(field)}
        onChange={(value) => {
          onEdit();
          setDraft((previous) => {
            const next = { ...previous, [key]: value };
            if (value === stored(field)) delete next[key];
            return next;
          });
        }}
      />
    );
  }

  function restoreDefaults() {
    onEdit();
    setDraft((previous) => {
      const next = { ...previous };
      for (const field of resettable) {
        if (field.default === stored(field)) delete next[field.key];
        else next[field.key] = field.default;
      }
      return next;
    });
  }

  return (
    <form
      className={styles.configForm}
      aria-busy={saving}
      autoComplete="off"
      onSubmit={(event) => {
        event.preventDefault();
        if (dirty && !invalid && !saving) onSave(changes, () => setDraft({}));
      }}
    >
      {[...groups].map(([group, items]) => {
        const basic = items.filter((field) => !field.advanced);
        const advanced = items.filter((field) => field.advanced);
        return (
          <section key={group} className={styles.configGroup}>
            <h4>{group}</h4>
            {basic.length > 0 && (
              <div className={styles.fields}>{basic.map(renderField)}</div>
            )}
            {advanced.length > 0 && (
              <details className={styles.advanced}>
                <summary>高级设置 · {group}</summary>
                <div className={styles.fields}>{advanced.map(renderField)}</div>
              </details>
            )}
          </section>
        );
      })}
      <div className={styles.configFooter}>
        <p className={styles.note}>只修改当前人物的配置。保存会重新加载插件，请先结束通话。</p>
        {error && (
          <Alert color="red" title="配置未保存" role="alert">
            {error} 输入已保留，请重试。
          </Alert>
        )}
        <div className={styles.formActions}>
          <span role="status" className={styles.note}>
            {saving ? "正在应用…" : invalid ? "请填写有效数字" : dirty ? "有未保存的修改" : saved && "已保存并应用"}
          </span>
          {resettable.length > 0 && (
            <Button variant="default" type="button" disabled={saving} onClick={restoreDefaults}>
              恢复默认
            </Button>
          )}
          <Button type="submit" disabled={saving || !dirty || invalid} loading={saving}>
            {error ? "重试保存" : "保存并应用"}
          </Button>
        </div>
      </div>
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
      <Alert color="gray" title="官方语音插件">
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
      <Alert color="gray" title="宿主只读工具边界">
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
          <strong>{proactiveReasonLabel(diagnostics.lastGateReason)}</strong>
          <small>{formatClock(diagnostics.lastGateAt)}</small>
        </div>
      </div>
      <Alert color="gray" title="主动生活边界">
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
                <strong>{proactiveOutcomeLabel(record.outcome)}</strong>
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
                <strong>{entry.kind === "diary" ? "日记" : "便条"}</strong>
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
      <Alert color="gray" title="这是她自己写下的人格">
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
                <strong>{iterativePersonaActionLabel(record.action)}</strong>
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
          aria-label="日志级别"
          allowDeselect={false}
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
        <Button
          variant="default"
          disabled={logs.isFetching}
          onClick={() => void logs.refetch()}
        >
          刷新
        </Button>
      </div>
      {logs.isPending ? (
        <Skeleton height={120} />
      ) : logs.isError ? (
        <Alert color="red">{logs.error.message}</Alert>
      ) : items.length === 0 ? (
        <p className={styles.empty}>
          {level === "all"
            ? "暂无日志。插件启动、任务和错误记录会显示在这里。"
            : "没有此级别的日志，试试其他级别。"}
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
                <time dateTime={entry.timestamp}>{formatClock(entry.timestamp)}</time>
                <strong>{entry.level}</strong>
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
  plugin,
  diagnostics,
}: {
  plugin: PluginEntry;
  diagnostics: VoiceDiagnostics & DeclarativeDiagnostics;
}) {
  const hasVoice =
    plugin.id === "voice" ||
    diagnostics.speakerProfiles !== undefined ||
    diagnostics.audioFiles !== undefined;
  const hasTools =
    plugin.kind !== "native" ||
    diagnostics.mcpServers !== undefined ||
    diagnostics.skills !== undefined;
  return (
    <div className={styles.dataPanel}>
      <h4>当前人物的数据</h4>
      <p>配置、日志和数据只属于当前人物。卸载插件默认保留数据。</p>
      {hasVoice && (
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
        </div>
      )}
      {hasTools && (
        <div className={styles.dataRows}>
          <div>
            <span>MCP 子进程</span>
            <strong>{diagnostics.mcpServers ?? 0}</strong>
          </div>
          <div>
            <span>随包技能</span>
            <strong>{diagnostics.skills ?? 0}</strong>
          </div>
        </div>
      )}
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
      {hasVoice && (
        <p className={styles.note}>不会自动删除历史录音或声纹档案。</p>
      )}
      {!hasVoice && !hasTools && (
        <p className={styles.note}>这个插件没有提供额外的数据统计。</p>
      )}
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
  if (plugin.kind === "native")
    return <p className={styles.note}>{plugin.name} · {stateLabel(plugin)}</p>;
  return <DeclarativeOverview diagnostics={diagnostics} />;
}

/** Shown while a plugin's own panel module is still being fetched. */
function PluginPanelLoading({ name }: { name: string }) {
  return (
    <div className={styles.panelStage} role="status" aria-live="polite">
      <Text size="sm" c="dimmed">
        正在加载{name}的设置…
      </Text>
      <Skeleton height={16} radius="sm" />
      <Skeleton height={88} radius="md" />
    </div>
  );
}

function PluginPanelFallback({
  plugin,
  diagnostics,
}: {
  plugin: PluginEntry;
  diagnostics: PluginDiagnostics;
}) {
  return (
    <div className={styles.panelStage}>
      <Alert color="yellow" title="暂时无法打开设置">
        先显示插件概览。其他标签仍可使用，刷新页面后可重试加载设置。
      </Alert>
      <SharedOverview plugin={plugin} diagnostics={diagnostics} />
    </div>
  );
}

function PluginInfo({ plugin }: { plugin: PluginEntry }) {
  return (
    <div className={styles.info}>
      <strong>{plugin.official ? "官方" : "第三方"}{plugin.core && " · 核心"} · v{plugin.version}</strong>
      <p className={styles.description}>{plugin.description}</p>
    </div>
  );
}

function PluginMore({
  plugin,
  characterId,
}: {
  plugin: PluginEntry;
  characterId: string;
}) {
  const [logsOpen, setLogsOpen] = useState(false);
  const diagnostics = (plugin.diagnostics ?? {}) as PluginDiagnostics;
  return (
    <div className={styles.more}>
      <PluginInfo plugin={plugin} />
      <QPanelDetails summary="概览">
        <SharedOverview plugin={plugin} diagnostics={diagnostics} />
      </QPanelDetails>
      <QPanelDetails summary="日志" onToggle={(event) => setLogsOpen(event.currentTarget.open)}>
        {logsOpen && <LogsPanel characterId={characterId} pluginId={plugin.id} />}
      </QPanelDetails>
      <QPanelDetails summary="数据">
        {plugin.id === "terminal" ? (
          <HostToolsData diagnostics={diagnostics} />
        ) : plugin.id === "proactive" ? (
          <ProactiveData diagnostics={diagnostics} />
        ) : plugin.id === "iterative-persona" ? (
          <IterativePersonaData diagnostics={diagnostics} />
        ) : (
          <DataPanel plugin={plugin} diagnostics={diagnostics} />
        )}
      </QPanelDetails>
    </div>
  );
}

function PluginDetail({
  plugin,
  characterId,
  compact,
}: {
  plugin: PluginEntry;
  characterId: string;
  compact: boolean;
}) {
  const queryClient = useQueryClient();
  const theme = useComputedColorScheme("light");
  const reduceMotion = useReducedMotion();
  const viewport = useRef<HTMLDivElement>(null);
  const submitting = useRef(false);
  const [confirmUninstall, setConfirmUninstall] = useState(false);
  const [choice, setChoice] = useState<TabName | null>(null);
  const Panel = plugin.official && Object.hasOwn(PLUGIN_PANELS, plugin.id)
    ? PLUGIN_PANELS[plugin.id]
    : null;
  const ui = readPluginUi(plugin);
  const fields = sharedConfigFields(plugin);
  const tabs: TabName[] = [];
  if (Panel) tabs.push("panel");
  if (ui?.entry) tabs.push("ui");
  if (fields.length) tabs.push("config");
  tabs.push("more");
  const tab = choice && tabs.includes(choice) ? choice : (tabs[0] ?? "more");
  const managed = plugin.official || plugin.core;
  const mutation = useMutation({
    mutationFn: (action: PluginAction) => {
      switch (action.kind) {
        case "install":
          return pluginApi.install(plugin.id, characterId);
        case "uninstall":
          return pluginApi.uninstall(plugin.id, characterId);
        case "enabled":
          return pluginApi.setEnabled(plugin.id, action.enabled, characterId);
        case "config":
          return pluginApi.updateConfig(plugin.id, action.config, characterId);
      }
    },
    onSuccess: async (data, action) => {
      const queryKey = pluginCatalogKey(data.characterId);
      await queryClient.cancelQueries({ queryKey, exact: true });
      queryClient.setQueryData(queryKey, data);
      setConfirmUninstall(false);
      if (action.kind === "uninstall") setChoice(null);
    },
    onSettled: () => {
      submitting.current = false;
    },
  });
  const pending = mutation.isPending;
  const configAction = mutation.variables?.kind === "config";
  function run(action: PluginAction, onSuccess?: () => void) {
    if (pending || submitting.current) return;
    submitting.current = true;
    mutation.mutate(action, { onSuccess });
  }

  useLayoutEffect(() => {
    if (viewport.current) viewport.current.scrollTop = 0;
  }, [tab, plugin.installed]);

  return (
    <m.section
      className={styles.detail}
      aria-label={`${plugin.name}插件详情`}
      initial={reduceMotion ? false : { x: compact ? 20 : 0, y: compact ? 0 : 5, opacity: 0.8 }}
      animate={{ x: 0, y: 0, opacity: 1 }}
      transition={{ duration: reduceMotion ? 0 : 0.18, ease: "easeOut" }}
    >
      <Tabs
        className={styles.tabs}
        value={tab}
        variant="pills"
        onChange={(next) => {
          if (next) setChoice(next as TabName);
          setConfirmUninstall(false);
        }}
      >
        {(!compact || (plugin.installed && tabs.length > 1)) && (
          <div className={styles.detailHead}>
            {!compact && <PluginHeading plugin={plugin} />}
            {plugin.installed && tabs.length > 1 && (
              <Tabs.List className={styles.tabList} aria-label={`${plugin.name}插件页面`}>
                {tabs.map((name) => (
                  <Tabs.Tab key={name} className={styles.tab} value={name}>
                    {TAB_LABELS[name]}
                  </Tabs.Tab>
                ))}
              </Tabs.List>
            )}
          </div>
        )}
        <div className={styles.viewport} ref={viewport}>
          {plugin.error && (
            <Alert color="red" title="插件启动失败">{plugin.error}</Alert>
          )}
          {mutation.isError && !configAction && (
            <Alert color="red" title="插件操作失败">{mutation.error.message}</Alert>
          )}
          {!plugin.installed ? (
            <div className={styles.panelStage}>
              <PluginInfo plugin={plugin} />
              <p className={styles.note}>安装后才能使用此插件，配置和数据只属于当前人物。</p>
              <Button disabled={pending} onClick={() => run({ kind: "install" })}>
                安装到当前人物
              </Button>
            </div>
          ) : (
            <>
              {!managed && (
                <div className={styles.headActions} aria-busy={pending}>
                  {confirmUninstall ? (
                    <>
                      <span role="status">卸载后停止运行，已保存的数据会保留。</span>
                      <Button variant="default" disabled={pending} onClick={() => setConfirmUninstall(false)}>
                        取消卸载
                      </Button>
                      <Button color="red" disabled={pending} onClick={() => run({ kind: "uninstall" })}>
                        确认卸载
                      </Button>
                    </>
                  ) : (
                    <>
                      <Button
                        variant={plugin.enabled ? "default" : "filled"}
                        disabled={pending}
                        onClick={() => run({ kind: "enabled", enabled: !plugin.enabled })}
                      >
                        {plugin.enabled ? "停用" : "启用"}
                      </Button>
                      <Button color="red" variant="subtle" disabled={pending} onClick={() => setConfirmUninstall(true)}>
                        卸载
                      </Button>
                    </>
                  )}
                </div>
              )}
              {Panel && (
                <Tabs.Panel value="panel">
                  <PluginPanelBoundary
                    fallback={
                      <PluginPanelFallback
                        plugin={plugin}
                        diagnostics={(plugin.diagnostics ?? {}) as PluginDiagnostics}
                      />
                    }
                  >
                    <Suspense fallback={<PluginPanelLoading name={plugin.name} />}>
                      <Panel characterId={characterId} entry={plugin} />
                    </Suspense>
                  </PluginPanelBoundary>
                </Tabs.Panel>
              )}
              {ui?.entry && (
                <Tabs.Panel value="ui">
                  <PluginUiFrame
                    characterId={characterId}
                    pluginId={plugin.id}
                    pluginName={plugin.name}
                    uiTitle={ui.title}
                    theme={theme}
                  />
                </Tabs.Panel>
              )}
              {fields.length > 0 && (
                <Tabs.Panel value="config">
                  {plugin.enabled ? (
                    <ConfigForm
                      plugin={plugin}
                      fields={fields}
                      saving={pending}
                      saved={configAction && mutation.isSuccess}
                      error={configAction ? mutation.error?.message : undefined}
                      onEdit={() => { if (configAction) mutation.reset(); }}
                      onSave={(config, clear) => run({ kind: "config", config }, clear)}
                    />
                  ) : (
                    <Alert color="yellow">先启用插件再修改配置。</Alert>
                  )}
                </Tabs.Panel>
              )}
              {tab === "more" && (
                <Tabs.Panel value="more">
                  <PluginMore plugin={plugin} characterId={characterId} />
                </Tabs.Panel>
              )}
            </>
          )}
        </div>
      </Tabs>
    </m.section>
  );
}

function WebPanelDetail({
  plugin,
  characterId,
  compact,
}: {
  plugin: WebPanel;
  characterId: string;
  compact: boolean;
}) {
  const { Panel, name } = plugin;
  return (
    <section className={styles.detail} aria-label={`${name}插件详情`}>
      {!compact && (
        <div className={styles.detailHead}>
          <PluginHeading plugin={plugin} />
        </div>
      )}
      <div className={styles.viewport}>
        <PluginPanelBoundary fallback={<Alert color="red">{name}加载失败，请刷新页面重试。</Alert>}>
          <Suspense fallback={<PluginPanelLoading name={name} />}>
            <Panel characterId={characterId} />
          </Suspense>
        </PluginPanelBoundary>
      </div>
    </section>
  );
}

function PluginHeading({ plugin }: { plugin: PluginEntry | WebPanel }) {
  return (
    <div className={styles.heading} data-state={plugin.state}>
      <PluginSticker id={plugin.id} size={32} />
      <h2 title={plugin.name}>{plugin.name}</h2>
      <span className={styles.state}>{stateLabel(plugin)}</span>
    </div>
  );
}

function PluginBrowser({
  characterId,
  initialPluginId,
  previousId,
  remember,
}: {
  characterId: string;
  initialPluginId?: string;
  previousId: string;
  remember: (id: string) => void;
}) {
  const reduceMotion = useReducedMotion();
  const compact = useMediaQuery(
    "(max-width: 47rem), (max-height: 32rem) and (pointer: coarse)",
    undefined,
    { getInitialValueInEffect: false },
  );
  const list = useRef<HTMLElement>(null);
  const back = useRef<HTMLButtonElement>(null);
  const listPosition = useRef(0);
  const [selectedId, setSelectedId] = useState(initialPluginId ?? previousId);
  const [detailOpen, setDetailOpen] = useState(Boolean(initialPluginId));
  const showDetail = !compact || detailOpen;
  const catalog = useQuery({
    queryKey: pluginCatalogKey(characterId),
    queryFn: ({ signal }) => pluginApi.catalog(characterId, signal),
    // 只在主动生活详情真正打开时刷新运行快照；插件列表和其他面板不需要轮询。
    refetchInterval: (query) => {
      if (!showDetail || selectedId !== "proactive") return false;
      const current = query.state.data?.plugins.find((item) => item.id === "proactive");
      return current?.state === "active" ? 3_000 : false;
    },
  });
  const plugins = browserPanels(catalog.data?.plugins ?? []);
  const selected = plugins.find((plugin) => plugin.id === selectedId) ?? plugins[0];
  const mobileDetail = compact && detailOpen && Boolean(selected);

  // 手机列表和详情不共享滚动容器。返回时先还原位置，再把焦点交回原按钮。
  useLayoutEffect(() => {
    if (mobileDetail) {
      back.current?.focus({ preventScroll: true });
      return;
    }
    const menu = list.current;
    const item = menu?.querySelector<HTMLButtonElement>("[aria-current=true]");
    if (!menu || !item) return;
    if (compact) {
      menu.scrollTop = listPosition.current;
      item.focus({ preventScroll: true });
    }
    item.scrollIntoView({ block: "nearest" });
  }, [compact, mobileDetail, selected?.id]);

  return (
    <>
      <Modal.Header className={styles.modalHeader}>
        <Modal.Title className={mobileDetail ? styles.hiddenTitle : styles.title}>
          人物插件中心
        </Modal.Title>
        {mobileDetail && selected ? (
          <>
            <button
              type="button"
              ref={back}
              className={styles.back}
              aria-label="返回插件列表"
              onClick={() => setDetailOpen(false)}
            >
              <Icon name="back" width="24" height="24" />
            </button>
            <PluginHeading plugin={selected} />
          </>
        ) : (
          <span className={styles.character}>
            {characterId === DEFAULT_CHARACTER_ID ? companionName : "当前人物"}
          </span>
        )}
        <Modal.CloseButton aria-label="关闭人物插件中心" className={styles.close} />
      </Modal.Header>
      <Modal.Body className={styles.modalBody}>
        {catalog.isPending ? (
          <div className={styles.panelStage} role="status" aria-label="正在加载插件">
            <Skeleton height={56} />
            <Skeleton height={56} />
          </div>
        ) : !catalog.data ? (
          <div className={styles.panelStage}>
            <Alert color="red" title="插件清单读取失败">{catalog.error?.message}</Alert>
            <Button variant="default" loading={catalog.isFetching} onClick={() => void catalog.refetch()}>
              重新加载
            </Button>
          </div>
        ) : !selected ? (
          <p className={styles.empty}>当前人物暂无可用插件。</p>
        ) : (
          <div className={styles.center}>
            <m.aside
              ref={list}
              hidden={mobileDetail}
              className={styles.list}
              aria-label="插件列表"
              initial={false}
              animate={{ x: mobileDetail && !reduceMotion ? -16 : 0 }}
              transition={{ duration: mobileDetail || reduceMotion ? 0 : 0.18, ease: "easeOut" }}
            >
              {plugins.map((plugin) => (
                <button
                  key={plugin.id}
                  type="button"
                  className={styles.card}
                  aria-current={selected.id === plugin.id ? "true" : undefined}
                  data-state={plugin.state}
                  onClick={() => {
                    listPosition.current = list.current?.scrollTop ?? 0;
                    remember(plugin.id);
                    setSelectedId(plugin.id);
                    setDetailOpen(true);
                  }}
                >
                  <PluginSticker id={plugin.id} />
                  <span className={styles.pluginName}>{plugin.name}</span>
                  <span className={styles.state}>{stateLabel(plugin)}</span>
                  <Icon name="back" className={styles.chevron} width="18" height="18" />
                </button>
              ))}
            </m.aside>
            {showDetail && (
              selected.state === "local" ? (
                <WebPanelDetail
                  key={selected.id}
                  plugin={selected}
                  characterId={characterId}
                  compact={compact}
                />
              ) : (
                <PluginDetail
                  key={selected.id}
                  plugin={selected}
                  characterId={characterId}
                  compact={compact}
                />
              )
            )}
          </div>
        )}
      </Modal.Body>
    </>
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
  initialPluginId?: string;
}) {
  const reduceMotion = useReducedMotion();
  const [previousId, setPreviousId] = useState("voice");
  return (
    <Modal.Root
      opened={opened}
      onClose={onClose}
      centered
      size="74rem"
      radius="var(--hub-round)"
      xOffset={0}
      yOffset={0}
      transitionProps={{ transition: "fade", duration: reduceMotion ? 0 : 180 }}
    >
      <Modal.Overlay />
      <Modal.Content data-companion-ui className={styles.modalContent}>
        <PluginBrowser
          key={`${characterId}:${initialPluginId ?? ""}`}
          characterId={characterId}
          initialPluginId={initialPluginId}
          previousId={previousId}
          remember={setPreviousId}
        />
      </Modal.Content>
    </Modal.Root>
  );
}
