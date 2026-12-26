import { Alert, Badge, Button } from "@mantine/core";
import { useQuery } from "@tanstack/react-query";
import { useEffect, useMemo, useState } from "react";
import { chatApi } from "../../chatApi";
import { pluginApi } from "../api";
import styles from "./HostPanel.module.css";

/**
 * The catalog fields this panel reads. Declared structurally instead of
 * importing the shell's PluginEntry, so the panel keeps type-checking
 * whether the registry passes the shared contract type or a local extension
 * of it. Every field below exists on the catalog row the backend returns.
 */
export type HostPanelEntry = {
  id: string;
  name: string;
  version: string;
  kind?: string;
  official?: boolean;
  installed: boolean;
  enabled: boolean;
  state: "available" | "disabled" | "active" | "error";
  error?: string;
  diagnostics?: unknown;
};

/** Props handed down by the plugin settings shell (panels/registry.ts). */
export interface HostPanelProps {
  characterId: string;
  entry: HostPanelEntry;
}

/** The read-only snapshot the host plugin reports as its diagnostics. */
type HostDiagnostics = {
  active?: boolean;
  uptimeMs?: number;
  mode?: string;
  tools?: string[];
  toolCount?: number;
  totalCalls?: number;
  failedCalls?: number;
  lastDurationMs?: number;
};

type BackendProbe = { mode: "mock" | "openai"; latencyMs: number };

/** Fixed behaviour of the plugin, copied from hostplugin/tools.go. */
const HOST_TOOLS: readonly {
  name: string;
  title: string;
  args: string;
  summary: string;
  fields: readonly string[];
}[] = [
  {
    name: "host_get_time",
    title: "当前时间",
    args: "无参数",
    summary:
      "角色被问到几点、日期、星期或时区时调用。返回运行 XDerChatBot 的后端电脑此刻的本地时间、UTC、日期、星期、时区名称与偏移、Unix 毫秒时间戳。",
    fields: [
      "localTime",
      "utcTime",
      "localDate",
      "weekday",
      "zoneName",
      "utcOffset",
      "utcOffsetSeconds",
      "unixMilliseconds",
    ],
  },
  {
    name: "host_get_status",
    title: "宿主机状态",
    args: "无参数",
    summary:
      "角色被问到电脑负载、内存、系统版本、开机多久或服务运行状态时调用。每次调用都现场采样一次，不返回缓存的历史值。",
    fields: [
      "observedAt",
      "hostname",
      "os",
      "architecture",
      "logicalCpuCount",
      "cpuUsagePercent",
      "cpuSampleWindowMs",
      "loadAverage1Min / 5Min / 15Min（仅 Linux）",
      "memory.totalBytes / availableBytes / usedBytes / usedPercent",
      "hostUptimeSeconds",
      "goVersion",
      "serverPid",
      "serverUptimeSeconds",
    ],
  },
];

/** Which host readings exist, and which of them this panel can actually read. */
const METRIC_MATRIX: readonly {
  metric: string;
  model: string;
  panel: "live" | "none";
}[] = [
  {
    metric: "主机名",
    model: "host_get_status",
    panel: "none",
  },
  {
    metric: "操作系统与 CPU 架构",
    model: "host_get_status",
    panel: "none",
  },
  {
    metric: "逻辑 CPU 核数",
    model: "host_get_status",
    panel: "none",
  },
  {
    metric: "整机 CPU 使用率（约 200 ms 采样）",
    model: "host_get_status",
    panel: "none",
  },
  {
    metric: "物理内存总量 / 可用 / 已用 / 百分比",
    model: "host_get_status",
    panel: "none",
  },
  {
    metric: "系统开机时长",
    model: "host_get_status（Windows / Linux）",
    panel: "none",
  },
  {
    metric: "1 / 5 / 15 分钟平均负载",
    model: "host_get_status（仅 Linux）",
    panel: "none",
  },
  {
    metric: "服务 PID、Go 运行时版本",
    model: "host_get_status",
    panel: "none",
  },
  {
    metric: "插件运行状态与运行时长",
    model: "不提供，只进插件诊断字段",
    panel: "live",
  },
  {
    metric: "累计查询、失败次数、最近一次耗时",
    model: "不提供，只进插件诊断字段",
    panel: "live",
  },
];

function pad2(value: number) {
  return String(value).padStart(2, "0");
}

function formatClock(date: Date) {
  return [
    pad2(date.getHours()),
    pad2(date.getMinutes()),
    pad2(date.getSeconds()),
  ].join(":");
}

function formatUtcClock(date: Date) {
  return [
    pad2(date.getUTCHours()),
    pad2(date.getUTCMinutes()),
    pad2(date.getUTCSeconds()),
  ].join(":");
}

/** getTimezoneOffset() counts minutes behind UTC, so the sign is flipped. */
function formatOffset(date: Date) {
  const minutes = -date.getTimezoneOffset();
  const sign = minutes >= 0 ? "+" : "-";
  const absolute = Math.abs(minutes);
  return `UTC${sign}${pad2(Math.floor(absolute / 60))}:${pad2(absolute % 60)}`;
}

function formatDuration(milliseconds?: number) {
  if (
    milliseconds === undefined ||
    !Number.isFinite(milliseconds) ||
    milliseconds < 0
  ) {
    return "—";
  }
  const seconds = Math.floor(milliseconds / 1000);
  if (seconds < 60) return `${seconds} 秒`;
  const minutes = Math.floor(seconds / 60);
  if (minutes < 60) return `${minutes} 分 ${seconds % 60} 秒`;
  const hours = Math.floor(minutes / 60);
  if (hours < 24) return `${hours} 小时 ${minutes % 60} 分`;
  return `${Math.floor(hours / 24)} 天 ${hours % 24} 小时`;
}

function formatStamp(value: string | number) {
  const date = new Date(value);
  if (Number.isNaN(date.getTime())) {
    return typeof value === "string" ? value : "—";
  }
  return date.toLocaleString("zh-CN", { hour12: false });
}

function formatCount(value?: number) {
  return value === undefined ? "—" : String(value);
}

function stateLabel(entry: HostPanelEntry) {
  if (!entry.installed) return "未安装";
  if (entry.state === "active") return "运行中";
  if (entry.state === "error") return "启动失败";
  return entry.enabled ? "等待启用" : "已停用";
}

function stateColor(entry: HostPanelEntry): "green" | "red" | "yellow" | "gray" {
  if (!entry.installed) return "gray";
  if (entry.state === "active") return "green";
  if (entry.state === "error") return "red";
  return "yellow";
}

/** diagnostics is typed `unknown` on the catalog, so parse it defensively. */
function readDiagnostics(entry: HostPanelEntry): HostDiagnostics | null {
  const raw = entry.diagnostics;
  if (typeof raw !== "object" || raw === null || Array.isArray(raw)) {
    return null;
  }
  const record = raw as Record<string, unknown>;
  const number = (value: unknown) =>
    typeof value === "number" && Number.isFinite(value) ? value : undefined;
  return {
    active: typeof record.active === "boolean" ? record.active : undefined,
    uptimeMs: number(record.uptimeMs),
    mode: typeof record.mode === "string" ? record.mode : undefined,
    tools: Array.isArray(record.tools)
      ? record.tools.filter((tool): tool is string => typeof tool === "string")
      : undefined,
    toolCount: number(record.toolCount),
    totalCalls: number(record.totalCalls),
    failedCalls: number(record.failedCalls),
    lastDurationMs: number(record.lastDurationMs),
  };
}

/** Re-renders once per interval; the value is read at fire time, so a
 * throttled background tab corrects itself as soon as it fires again. */
function useTicker(intervalMs: number) {
  const [now, setNow] = useState(() => Date.now());
  useEffect(() => {
    const timer = window.setInterval(() => setNow(Date.now()), intervalMs);
    return () => window.clearInterval(timer);
  }, [intervalMs]);
  return now;
}

function SectionHeading({
  title,
  kind,
  hint,
}: {
  title: string;
  kind: "live" | "doc";
  hint?: string;
}) {
  return (
    <div className={styles.sectionHead}>
      <h3 className={styles.sectionTitle}>{title}</h3>
      <Badge
        size="xs"
        variant="light"
        color={kind === "live" ? "green" : "gray"}
      >
        {kind === "live" ? "实时数据" : "说明文字"}
      </Badge>
      {hint ? <span className={styles.sectionHint}>{hint}</span> : null}
    </div>
  );
}

function Stat({
  label,
  value,
  detail,
}: {
  label: string;
  value: string;
  detail?: string;
}) {
  return (
    <div className={styles.stat}>
      <span className={styles.statLabel}>{label}</span>
      <strong className={styles.statValue}>{value}</strong>
      {detail ? <small className={styles.statDetail}>{detail}</small> : null}
    </div>
  );
}

export function HostPanel({ characterId, entry }: HostPanelProps) {
  const now = useTicker(1000);
  const formats = useMemo(
    () => ({
      zone: Intl.DateTimeFormat().resolvedOptions().timeZone || "本地时区",
      date: new Intl.DateTimeFormat("zh-CN", {
        year: "numeric",
        month: "2-digit",
        day: "2-digit",
      }),
      weekday: new Intl.DateTimeFormat("zh-CN", { weekday: "long" }),
      device: navigator.platform || "未知设备",
    }),
    [],
  );
  // Dedicated query keys: the panel owns its own cadence and never fights the
  // settings shell for a refetchInterval on the shared catalog entry.
  const catalog = useQuery({
    queryKey: ["host-panel", "catalog", characterId],
    queryFn: ({ signal }) => pluginApi.catalog(characterId, signal),
    refetchInterval: 5_000,
    refetchOnWindowFocus: false,
    retry: false,
  });
  // The only backend-wide read endpoint: it proves the service is reachable
  // and reports the active model mode. Everything else is plugin-scoped.
  const backend = useQuery({
    queryKey: ["host-panel", "backend-status", characterId],
    queryFn: async ({ signal }): Promise<BackendProbe> => {
      const startedAt = performance.now();
      const status = await chatApi.status(signal);
      return {
        mode: status.mode,
        latencyMs: Math.round(performance.now() - startedAt),
      };
    },
    refetchInterval: 10_000,
    refetchOnWindowFocus: false,
    retry: false,
  });
  const live = catalog.data?.plugins.find((plugin) => plugin.id === entry.id);
  const plugin = live ?? entry;
  const diagnostics = readDiagnostics(plugin);
  const instant = new Date(now);
  // diagnostics.active is the plugin's own truth; the catalog state is the
  // fallback while the runtime has not reported anything yet.
  const active = diagnostics?.active ?? plugin.state === "active";
  const tools = diagnostics?.tools ?? [];
  const toolCount = diagnostics?.toolCount ?? (tools.length || undefined);
  const backendState = backend.isPending
    ? "pending"
    : backend.isError
      ? "error"
      : "ready";
  return (
    <div className={styles.panel}>
      {/* The detail page already shows the name, description, official badge
          and start error, so the panel repeats none of them. */}
      <div className={styles.head}>
        <p className={styles.headMeta}>
          插件 id {plugin.id} · v{plugin.version}
          {plugin.kind ? ` · ${plugin.kind}` : ""}
          {plugin.official ? " · 官方" : ""}
          {plugin.installed ? "" : " · 未安装到当前人物"}
        </p>
        <Badge size="sm" variant="light" color={stateColor(plugin)}>
          {stateLabel(plugin)}
        </Badge>
      </div>

      <p className={styles.legend}>
        <Badge size="xs" variant="light" color="green">
          实时数据
        </Badge>
        是后端接口此刻返回的真实值；
        <Badge size="xs" variant="light" color="gray">
          说明文字
        </Badge>
        是这个插件的固定行为介绍，不随运行变化。
      </p>

      <section className={styles.hero} aria-label="浏览器设备的当前时间">
        <div className={styles.clockBlock}>
          <span className={styles.clockLabel}>
            浏览器设备本地时间 · 每秒跳动
          </span>
          <time className={styles.clock} dateTime={instant.toISOString()}>
            {formatClock(instant)}
          </time>
          <div className={styles.clockDate}>
            {formats.date.format(instant)} · {formats.weekday.format(instant)}
          </div>
        </div>
        <dl className={styles.clockMeta}>
          <div>
            <dt>时区</dt>
            <dd>{formats.zone}</dd>
          </div>
          <div>
            <dt>时区偏移</dt>
            <dd>{formatOffset(instant)}</dd>
          </div>
          <div>
            <dt>UTC</dt>
            <dd>{formatUtcClock(instant)}</dd>
          </div>
          <div>
            <dt>时钟来源</dt>
            <dd>浏览器 · {formats.device}</dd>
          </div>
        </dl>
      </section>

      <Alert color="blue" title="这是浏览器设备的时钟，不是后端电脑的时钟">
        角色调用 host_get_time 时读到的是运行 XDerChatBot 的后端电脑时间；这个面板读的是你当前浏览器的设备时间。手机远程访问时两者可能相差几分钟甚至跨时区。面板不会拿浏览器时间冒充后端时间。
      </Alert>

      <section className={styles.section}>
        <SectionHeading title="插件实时指标" kind="live" />
        {plugin.installed ? (
          <div className={styles.statGrid}>
            <Stat
              label="运行状态"
              value={active ? "运行中" : "未运行"}
              detail={
                active
                  ? "两个只读工具已交给模型"
                  : plugin.enabled
                    ? "已启用，但运行时还没起来"
                    : "已停用，模型拿不到这两个工具"
              }
            />
            <Stat
              label="已运行"
              value={formatDuration(diagnostics?.uptimeMs)}
              detail="插件实例启动至今"
            />
            <Stat
              label="提供工具"
              value={toolCount === undefined ? "—" : `${toolCount} 个`}
              detail={tools.length > 0 ? tools.join(" / ") : "—"}
            />
            <Stat
              label="累计查询"
              value={formatCount(diagnostics?.totalCalls)}
              detail={`失败 ${formatCount(diagnostics?.failedCalls)} 次`}
            />
            <Stat
              label="最近一次查询耗时"
              value={
                diagnostics?.lastDurationMs === undefined
                  ? "—"
                  : `${diagnostics.lastDurationMs} ms`
              }
              detail="含约 200 ms 的 CPU 采样等待"
            />
            <Stat
              label="权限模式"
              value={
                diagnostics?.mode === "read_only"
                  ? "只读自动"
                  : (diagnostics?.mode ?? "—")
              }
              detail="不排队审批，不执行 shell"
            />
          </div>
        ) : (
          <Alert color="gray">
            这个插件还没有安装到当前人物，因此没有运行实例和诊断数据。下面两块是插件本身的能力说明。
          </Alert>
        )}
        <div className={styles.sectionFoot}>
          <Button
            size="xs"
            variant="default"
            disabled={catalog.isPending}
            onClick={() => void catalog.refetch()}
          >
            立即刷新
          </Button>
          <span>
            每 5 秒自动刷新 · 最近读取
            {catalog.dataUpdatedAt
              ? ` ${formatStamp(catalog.dataUpdatedAt)}`
              : " —"}
          </span>
        </div>
        <p className={styles.source}>
          来源{" "}
          <code>GET /api/v1/characters/{characterId}/plugins</code>
          {" "}里 id 为 {plugin.id} 的那条：state 与 diagnostics 都是后端实时值。
        </p>
        {catalog.isError ? (
          <Alert color="red" title="诊断数据刷新失败">
            {catalog.error.message}
            上面显示的是最近一次成功读取的数据，可能已经过期。
          </Alert>
        ) : null}
      </section>

      <section className={styles.section}>
        <SectionHeading
          title="后端连通性"
          kind="live"
          hint="每 10 秒探测一次"
        />
        <div className={styles.rows}>
          <div>
            <span>探测接口</span>
            <strong>
              <code>GET /api/v1/status</code>
            </strong>
          </div>
          <div>
            <span>探测结果</span>
            <strong data-state={backendState}>
              {backend.isPending
                ? "探测中…"
                : backend.isError
                  ? "不可达"
                  : "可用"}
            </strong>
          </div>
          <div>
            <span>后端模型模式</span>
            <strong>
              {backend.data === undefined
                ? "—"
                : backend.data.mode === "openai"
                  ? "真实模型（openai）"
                  : "演示模型（mock）"}
            </strong>
          </div>
          <div>
            <span>往返耗时</span>
            <strong>
              {backend.data === undefined
                ? "—"
                : `${backend.data.latencyMs} ms`}
            </strong>
          </div>
          <div>
            <span>最近探测</span>
            <strong>
              {backend.dataUpdatedAt
                ? formatStamp(backend.dataUpdatedAt)
                : "—"}
            </strong>
          </div>
        </div>
        {backend.isError ? (
          <Alert color="red" title="后端状态接口请求失败">
            {backend.error.message}
            这是真实的探测结果：本地服务没有响应。
          </Alert>
        ) : null}
        <p className={styles.source}>
          这个接口只返回后端当前的模型模式（{"{ mode }"}），是宿主层面唯一的通用读接口；后端程序版本、后端进程运行时长和宿主机平台都需要新的接口，目前没有。
        </p>
      </section>

      <section className={styles.section}>
        <SectionHeading title="这个插件向模型提供了什么" kind="doc" />
        <p className={styles.source}>
          两个工具由插件在后端注册，只在角色的回合里按需调用；这个面板不能替角色触发工具，也不会把调用结果写进聊天。
        </p>
        {HOST_TOOLS.map((tool) => (
          <article key={tool.name} className={styles.tool}>
            <header className={styles.toolHead}>
              <code className={styles.toolName}>{tool.name}</code>
              <strong>{tool.title}</strong>
              <Badge size="xs" variant="light" color="gray">
                {tool.args}
              </Badge>
            </header>
            <p className={styles.toolSummary}>{tool.summary}</p>
            <div className={styles.fieldList}>
              <span>返回字段</span>
              <div>
                {tool.fields.map((field) => (
                  <code key={field}>{field}</code>
                ))}
              </div>
            </div>
          </article>
        ))}
      </section>

      <section className={styles.section}>
        <SectionHeading title="哪些指标能看到、从哪来" kind="doc" />
        <div className={styles.tableWrap}>
          <table className={styles.table}>
            <thead>
              <tr>
                <th scope="col">指标</th>
                <th scope="col">角色调用工具时</th>
                <th scope="col">这个面板</th>
              </tr>
            </thead>
            <tbody>
              {METRIC_MATRIX.map((row) => (
                <tr key={row.metric}>
                  <th scope="row">{row.metric}</th>
                  <td>{row.model}</td>
                  <td>
                    {row.panel === "live" ? (
                      <span className={styles.available}>可见（实时）</span>
                    ) : (
                      <span className={styles.unavailable}>
                        该指标当前无接口
                      </span>
                    )}
                  </td>
                </tr>
              ))}
            </tbody>
          </table>
        </div>
        <p className={styles.source}>
          宿主 CPU、内存、平台这些读数只在 host_get_status 被调用时现场采样，采样完直接回给模型；插件不落库，也没有对应的 HTTP 接口，所以面板留空而不是编造数字。想看某台机器的实时负载，让角色在对话里查一次即可。
        </p>
      </section>

      <p className={styles.footNote}>
        边界：只读，不执行 shell，不读写文件，不读取环境变量、密钥、用户名或进程列表；只描述运行后端的这台电脑，不会访问浏览器或手机所在的设备。平台拿不到的字段插件会省略，面板同样显示「—」。
      </p>
    </div>
  );
}

export default HostPanel;
