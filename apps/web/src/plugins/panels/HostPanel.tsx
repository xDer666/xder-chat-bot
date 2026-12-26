import { Alert, Badge, Button } from "@mantine/core";
import { useQuery } from "@tanstack/react-query";
import { useEffect, useMemo, useState, type ReactNode } from "react";
import { chatApi } from "../../chatApi";
import { QPanelDetails, QPanelFrame, QPanelSection } from "../../ui/PanelPrimitives";
import { pluginApi, pluginCatalogKey } from "../api";
import styles from "./HostPanel.module.css";
import ui from "./Panel.module.css";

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
      "读取后端电脑的本地时间、UTC、日期、星期、时区与偏移、Unix 毫秒时间戳。",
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
      "读取后端电脑的主机名、系统、CPU、内存、开机时长和服务信息。CPU 约采样 200 ms，平均负载仅 Linux 提供。",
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
    <div className={ui.stat}>
      <span>{label}</span>
      <strong>{value}</strong>
      {detail ? <small>{detail}</small> : null}
    </div>
  );
}

// Mantine tabs can stay mounted while hidden. Only mount live reads while the
// disclosure has a layout box and the browser tab is visible.
function LiveDetails({ summary, children }: { summary: string; children: ReactNode }) {
  const [expanded, setExpanded] = useState<HTMLDetailsElement | null>(null);
  const [visible, setVisible] = useState(false);

  useEffect(() => {
    if (!expanded) return;
    const sync = () => setVisible(!document.hidden && expanded.getClientRects().length > 0);
    const observer = new ResizeObserver(sync);
    observer.observe(expanded);
    document.addEventListener("visibilitychange", sync);
    return () => {
      observer.disconnect();
      document.removeEventListener("visibilitychange", sync);
    };
  }, [expanded]);

  return (
    <QPanelDetails
      summary={summary}
      onToggle={({ currentTarget }) => {
        setExpanded(currentTarget.open ? currentTarget : null);
        if (!currentTarget.open) setVisible(false);
      }}
    >
      {expanded && visible && children}
    </QPanelDetails>
  );
}

function RuntimeDiagnostics({ characterId, entry }: HostPanelProps) {
  const catalog = useQuery({
    queryKey: pluginCatalogKey(characterId),
    queryFn: ({ signal }) => pluginApi.catalog(characterId, signal),
    staleTime: 5_000,
    refetchOnWindowFocus: false,
    retry: false,
  });
  const live = catalog.data?.plugins.find((plugin) => plugin.id === entry.id);
  const plugin = live ?? entry;
  const diagnostics = readDiagnostics(plugin);
  // diagnostics.active is the plugin's own truth; the catalog state is the
  // fallback while the runtime has not reported anything yet.
  const active = diagnostics?.active ?? plugin.state === "active";
  const tools = diagnostics?.tools ?? [];
  const toolCount = diagnostics?.toolCount ?? (tools.length || undefined);

  return (
    <>
      <div className={`${ui.inline} ${ui.note}`}>
        <Button
          size="sm"
          variant="default"
          loading={catalog.isFetching}
          onClick={() => void catalog.refetch({ cancelRefetch: false })}
        >
          立即刷新
        </Button>
        <span>
          最近读取 {catalog.dataUpdatedAt ? formatStamp(catalog.dataUpdatedAt) : "—"}
        </span>
      </div>
      {catalog.isError && (
        <Alert color="red" title="诊断数据刷新失败">
          {catalog.error.message} 当前显示的是上次读取的快照，可能已经过期。
        </Alert>
      )}
      {plugin.installed ? (
        <div className={ui.stats}>
          <Stat label="已运行" value={formatDuration(diagnostics?.uptimeMs)} />
          <Stat
            label="可用工具"
            value={!active ? "未接入" : toolCount === undefined ? "—" : `${toolCount} 个`}
            detail={tools.join(" / ")}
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
        <Alert color="gray">未安装到当前人物，暂无运行实例和诊断数据。</Alert>
      )}
      <p className={ui.note}>
        数据来源 <code>GET /api/v1/characters/{characterId}/plugins</code> · state / diagnostics
      </p>
    </>
  );
}

function BackendStatus({ characterId }: { characterId: string }) {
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
  const backendState = backend.isPending
    ? "pending"
    : backend.isError
      ? "error"
      : "ready";

  return (
    <>
      <div className={`${ui.inline} ${ui.note}`}>
        <Button
          size="sm"
          variant="default"
          loading={backend.isFetching}
          onClick={() => void backend.refetch({ cancelRefetch: false })}
        >
          重新探测
        </Button>
        <span>每 10 秒探测一次</span>
      </div>
      <div className={ui.rows}>
        <div>
          <span>探测接口</span>
          <strong><code>GET /api/v1/status</code></strong>
        </div>
        <div>
          <span>探测结果</span>
          <strong data-state={backendState}>
            {backend.isPending ? "探测中…" : backend.isError ? "不可达" : "可用"}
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
          <strong>{backend.data === undefined ? "—" : `${backend.data.latencyMs} ms`}</strong>
        </div>
        <div>
          <span>上次成功探测</span>
          <strong>{backend.dataUpdatedAt ? formatStamp(backend.dataUpdatedAt) : "—"}</strong>
        </div>
      </div>
      {backend.isError ? (
        <Alert color="red" title="后端状态接口请求失败">
          {backend.error.message} {backend.data && "模型模式与耗时为上次成功探测的结果。"}
        </Alert>
      ) : null}
      <p className={ui.note}>接口只返回模型模式，不包含后端版本、运行时长或宿主平台。</p>
    </>
  );
}

function BrowserClock() {
  const [now, setNow] = useState(() => Date.now());
  useEffect(() => {
    const timer = window.setInterval(() => setNow(Date.now()), 1_000);
    return () => window.clearInterval(timer);
  }, []);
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
  const instant = new Date(now);

  return (
    <section className={styles.hero} aria-label="浏览器设备的当前时间">
      <div className={styles.clockBlock}>
        <span className={styles.clockLabel}>浏览器设备本地时间</span>
        <time className={styles.clock} dateTime={instant.toISOString()}>
          {formatClock(instant)}
        </time>
        <div className={styles.clockDate}>
          {formats.date.format(instant)} · {formats.weekday.format(instant)}
        </div>
      </div>
      <dl className={styles.clockMeta}>
        <div><dt>时区</dt><dd>{formats.zone}</dd></div>
        <div><dt>时区偏移</dt><dd>{formatOffset(instant)}</dd></div>
        <div><dt>UTC</dt><dd>{formatUtcClock(instant)}</dd></div>
        <div><dt>时钟来源</dt><dd>浏览器 · {formats.device}</dd></div>
      </dl>
      <p className={ui.note}>
        这里显示浏览器所在设备的时间。角色调用 host_get_time 时读取后端电脑的时钟，两者可能有时差。
      </p>
    </section>
  );
}

export function HostPanel({ characterId, entry }: HostPanelProps) {
  return (
    <QPanelFrame className={ui.panel}>
      <QPanelSection
        title="角色能查询什么？"
        description="角色可按需查询后端电脑的时间和系统状态，只读、无需审批，不执行命令或写入数据。"
      >
        <p className={ui.note}>
          想看 CPU、内存或系统负载，请在对话里询问角色。这里仅展示插件诊断，不会触发工具调用。
        </p>
      </QPanelSection>
      <LiveDetails summary="运行诊断">
        <RuntimeDiagnostics characterId={characterId} entry={entry} />
      </LiveDetails>
      <LiveDetails summary="后端连通性">
        <BackendStatus characterId={characterId} />
      </LiveDetails>
      <LiveDetails summary="浏览器时钟对照">
        <BrowserClock />
      </LiveDetails>
      <QPanelDetails summary="工具说明与返回字段">
        <p className={ui.note}>
          仅查询后端电脑，不读取环境变量、密钥、用户名或进程列表。工具返回值不通过面板接口提供。
        </p>
        {HOST_TOOLS.map((tool) => (
          <article key={tool.name} className={styles.tool}>
            <header className={ui.inline}>
              <code className={styles.toolName}>{tool.name}</code>
              <strong>{tool.title}</strong>
              <Badge size="sm" variant="light" color="gray">{tool.args}</Badge>
            </header>
            <p className={ui.note}>{tool.summary}</p>
            <QPanelDetails summary={`返回字段 · ${tool.fields.length} 组`}>
              <div className={styles.fieldList}>
                {tool.fields.map((field) => <code key={field}>{field}</code>)}
              </div>
            </QPanelDetails>
          </article>
        ))}
      </QPanelDetails>
    </QPanelFrame>
  );
}

export default HostPanel;
