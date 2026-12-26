import { Alert, Badge, Button, Skeleton, Switch } from "@mantine/core";
import { useMutation, useQuery, useQueryClient } from "@tanstack/react-query";
import {
  apiPrefix,
  ErrorSchema,
  VoiceStatusSchema,
  type PluginEntry,
  type VoiceStatus,
} from "@xder/contracts";
import { useEffect, useState } from "react";
import { Check } from "typebox/value";
import type { Static, TSchema } from "typebox";
import { pluginApi, pluginCatalogKey } from "../api";
import { characterHeader } from "../scope";
import styles from "./VoicePanel.module.css";

const PLUGIN_ID = "voice";
/** /voice/prepare keeps preparing in the background; poll briefly after it returns. */
const WARM_POLL_MS = 2_000;
const WARM_WINDOW_MS = 45_000;

export type VoicePanelProps = { characterId: string; entry: PluginEntry };

const voiceStatusKey = (characterId: string) =>
  ["voice-status", characterId] as const;

/**
 * One `state` plus an optional Chinese `message` per engine, exactly as the Go
 * services report them: starting, loading, ready, missing and error already
 * arrive localised, and only `stopped` has no message of its own.
 */
type EngineSnapshot = { state?: string; message?: string };

/** The voice plugin health snapshot; the host types `diagnostics` as unknown. */
type VoiceDiagnostics = {
  active?: boolean;
  uptimeMs?: number;
  poolRefs?: number;
  speakerProfiles?: number;
  audioFiles?: number;
  audioBytes?: number;
  voice?: {
    breeze?: EngineSnapshot;
    asr?: EngineSnapshot;
    defaults?: { instruction?: string; seed?: number; voiceId?: string };
  };
};

const ENGINE_STATE_TEXT: Record<string, string> = {
  ready: "就绪",
  starting: "启动中",
  loading: "加载中",
  stopped: "未启动",
  missing: "缺少文件",
  error: "异常",
};

const ENGINE_STATE_HINT: Record<string, string> = {
  ready: "已加载，可以直接使用。",
  starting: "正在启动本地进程，请稍候。",
  loading: "正在加载模型权重，请稍候。",
  stopped: "尚未启动。点「一键预热」，或在聊天里发第一条语音时自动启动。",
  missing: "缺少模型或可执行文件，请按提示安装。",
  error: "启动失败，请查看插件日志了解原因。",
};

/**
 * Only terminal states end the warm-up polling. A started prepare leaves the
 * engines at `stopped` for a moment before `starting`, so treating `stopped`
 * as settled would stop watching right when the work begins.
 */
const ENGINE_SETTLED = ["ready", "error", "missing"];

type BadgeTone = "green" | "blue" | "yellow" | "red" | "gray";

function engineText(state?: string) {
  if (!state) return "未知";
  return ENGINE_STATE_TEXT[state] ?? state;
}

function engineTone(state?: string): BadgeTone {
  switch (state) {
    case "ready":
      return "green";
    case "starting":
      return "yellow";
    case "loading":
      return "blue";
    case "error":
    case "missing":
      return "red";
    default:
      return "gray";
  }
}

function pluginStateText(plugin: PluginEntry) {
  if (!plugin.installed) return "未安装";
  if (plugin.state === "active") return "运行中";
  if (plugin.state === "error") return "启动失败";
  return plugin.enabled ? "等待启用" : "已停用";
}

function pluginStateTone(plugin: PluginEntry): BadgeTone {
  if (plugin.state === "active") return "green";
  if (plugin.state === "error") return "red";
  return plugin.installed ? "yellow" : "gray";
}

function formatBytes(bytes: number) {
  if (!Number.isFinite(bytes) || bytes <= 0) return "0 B";
  if (bytes < 1024) return `${bytes} B`;
  if (bytes < 1024 * 1024) return `${(bytes / 1024).toFixed(1)} KiB`;
  return `${(bytes / 1024 / 1024).toFixed(2)} MiB`;
}

function formatUptime(ms: number) {
  if (!Number.isFinite(ms) || ms <= 0) return "—";
  const seconds = Math.floor(ms / 1000);
  if (seconds < 60) return `${seconds} 秒`;
  const minutes = Math.floor(seconds / 60);
  if (minutes < 60) return `${minutes} 分 ${seconds % 60} 秒`;
  return `${Math.floor(minutes / 60)} 小时 ${minutes % 60} 分`;
}

/**
 * The catalog names the character in its path, while the voice routes read the
 * `X-Xder-Character-Id` header, so this panel sends the character it was handed
 * instead of relying on the module-wide active one.
 */
async function voiceRequest<Schema extends TSchema>(
  path: string,
  schema: Schema,
  characterId: string,
  init?: RequestInit,
): Promise<Static<Schema>> {
  const headers = new Headers(init?.headers);
  headers.set(characterHeader, characterId);
  let response: Response;
  try {
    response = await fetch(`${apiPrefix}${path}`, {
      cache: "no-store",
      ...init,
      headers,
    });
  } catch (error) {
    if (init?.signal?.aborted) throw error;
    throw new Error("无法连接本地服务，请检查服务是否已启动。");
  }
  const value: unknown = await response.json().catch(() => undefined);
  if (!response.ok) {
    if (Check(ErrorSchema, value)) throw new Error(value.error);
    if (response.status === 404)
      throw new Error("语音接口当前不可用：请确认 voice 插件已启用。");
    throw new Error(`请求失败（${response.status}）。`);
  }
  if (!Check(schema, value)) throw new Error("服务返回了无法识别的语音状态。");
  return value as Static<Schema>;
}

/** Toggles owned by the voice plugin config; the plugin center edits the rest. */
const VOICE_SWITCHES = [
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

export function VoicePanel({ characterId, entry }: VoicePanelProps) {
  const queryClient = useQueryClient();
  const [warmUntil, setWarmUntil] = useState(0);
  const warming = warmUntil > Date.now();

  // The catalog is the only source of the voice diagnostics snapshot: engine
  // states, voiceprint count, audio store size and the saved config.
  const catalog = useQuery({
    queryKey: pluginCatalogKey(characterId),
    queryFn: ({ signal }) => pluginApi.catalog(characterId, signal),
  });
  const plugin =
    catalog.data?.plugins.find((item) => item.id === PLUGIN_ID) ?? entry;
  const active = plugin.state === "active";
  const diagnostics = plugin.diagnostics as VoiceDiagnostics | undefined;
  const config = plugin.config;
  const messagesEnabled = Boolean(config["messagesEnabled"]);
  const callsEnabled = Boolean(config["callsEnabled"]);
  // registerRoutes skips every route but /voice/status when both modes are off.
  const engineRouteMounted = active && (messagesEnabled || callsEnabled);

  const status = useQuery({
    queryKey: voiceStatusKey(characterId),
    queryFn: ({ signal }) =>
      voiceRequest("/voice/status", VoiceStatusSchema, characterId, { signal }),
    enabled: active,
    retry: false,
    refetchInterval: (query) => {
      if (!warming) return false;
      const snapshot: VoiceStatus | undefined = query.state.data;
      if (!snapshot) return WARM_POLL_MS;
      const settled = [snapshot.breeze.state, snapshot.asr.state].every(
        (state) => ENGINE_SETTLED.includes(state),
      );
      return settled ? false : WARM_POLL_MS;
    },
  });

  // Stop polling once the warm window closes, even if an engine never settles.
  useEffect(() => {
    if (!warmUntil) return;
    const remaining = warmUntil - Date.now();
    if (remaining <= 0) {
      setWarmUntil(0);
      return;
    }
    const timer = window.setTimeout(() => setWarmUntil(0), remaining);
    return () => window.clearTimeout(timer);
  }, [warmUntil]);

  const warm = useMutation({
    mutationFn: () =>
      voiceRequest("/voice/prepare", VoiceStatusSchema, characterId, {
        method: "POST",
      }),
    onSuccess: (data) => {
      // prepare answers with the pre-warm snapshot and keeps working internally.
      queryClient.setQueryData(voiceStatusKey(characterId), data);
      setWarmUntil(Date.now() + WARM_WINDOW_MS);
      void queryClient.invalidateQueries({
        queryKey: pluginCatalogKey(characterId),
      });
    },
  });

  // Installing happens in the detail header, which is the only place the host
  // offers it; enabling is the recovery path for a stopped or failed runtime.
  // The manager rebuilds on every SetEnabled, even when the value is unchanged,
  // so writing true again really does restart a failed voice plugin.
  const restart = useMutation({
    mutationFn: () => pluginApi.setEnabled(PLUGIN_ID, true, characterId),
    onSuccess: (data) => {
      queryClient.setQueryData(pluginCatalogKey(characterId), data);
    },
  });

  const saveConfig = useMutation({
    mutationFn: (patch: Record<string, unknown>) =>
      pluginApi.updateConfig(PLUGIN_ID, patch, characterId),
    onSuccess: (data) => {
      queryClient.setQueryData(pluginCatalogKey(characterId), data);
      // Saving rebuilds the runtime, so the engines report their new states.
      void queryClient.invalidateQueries({
        queryKey: voiceStatusKey(characterId),
      });
    },
  });

  const breeze = status.data?.breeze ?? diagnostics?.voice?.breeze;
  const asr = status.data?.asr ?? diagnostics?.voice?.asr;
  const defaults = status.data?.defaults ?? diagnostics?.voice?.defaults;
  const profileCount = diagnostics?.speakerProfiles ?? 0;
  const audioFiles = diagnostics?.audioFiles ?? 0;
  const audioBytes = diagnostics?.audioBytes ?? 0;
  // Background warm polling must not spin the manual refresh button.
  const refreshing = catalog.isFetching || (status.isFetching && !warming);
  // The single config key currently being saved, so only that switch shows 保存中…
  const savingKey =
    saveConfig.isPending && saveConfig.variables
      ? Object.keys(saveConfig.variables)[0]
      : undefined;

  const refresh = () => {
    void catalog.refetch();
    if (active) void status.refetch();
  };

  const engineNote = (snapshot: EngineSnapshot | undefined) => {
    if (snapshot?.message) return snapshot.message;
    const state = snapshot?.state;
    if (state) return ENGINE_STATE_HINT[state] ?? "状态未知";
    return "还没有读到引擎状态。";
  };

  return (
    <div className={styles.panel}>
      <header className={styles.head}>
        <div className={styles.headMain}>
          <h2 className={styles.title}>语音</h2>
          <p className={styles.lead}>
            语音条、实时通话与声纹都由 voice 插件独立管理。这里读取它在当前人物下的
            真实引擎状态、声纹与附件占用，并修改语音开关。
          </p>
        </div>
        <div className={styles.headActions}>
          <Badge size="sm" variant="light" color={pluginStateTone(plugin)}>
            {pluginStateText(plugin)}
          </Badge>
          <Button
            size="xs"
            variant="default"
            onClick={refresh}
            loading={refreshing}
          >
            刷新
          </Button>
          <Button
            size="xs"
            onClick={() => warm.mutate()}
            loading={warm.isPending}
            disabled={!engineRouteMounted}
          >
            一键预热
          </Button>
        </div>
      </header>

      {catalog.isError && (
        <Alert
          color={diagnostics ? "yellow" : "red"}
          title={diagnostics ? "插件清单刷新失败" : "插件清单读取失败"}
        >
          {catalog.error.message}
          {diagnostics
            ? "下面显示的是上一次成功读取的状态，可能已经过期。"
            : "没有可用的语音状态，请确认本地服务正常后重试。"}
        </Alert>
      )}
      {status.isError && active && (
        <Alert color="yellow" title="实时语音状态读取失败">
          {status.error.message}
        </Alert>
      )}
      {warm.isError && (
        <Alert color="red" title="预热没有启动">
          {warm.error.message}
        </Alert>
      )}
      {restart.isError && (
        <Alert color="red" title="启用没有成功">
          {restart.error.message}
        </Alert>
      )}
      {saveConfig.isError && (
        <Alert color="red" title="开关没有保存">
          {saveConfig.error.message}
        </Alert>
      )}

      {catalog.isPending ? (
        <div className={styles.skeletons}>
          <Skeleton height={58} radius="md" />
          <Skeleton height={104} radius="md" />
          <Skeleton height={168} radius="md" />
          <p className={styles.loadingText}>正在读取语音插件状态…</p>
        </div>
      ) : !plugin.installed ? (
        // The host only renders this panel for an installed plugin, so this is a
        // defensive branch: it explains the state instead of offering a second
        // install button next to the detail header's own.
        <div className={styles.empty}>
          <h3>voice 插件还没有安装到当前人物</h3>
          <p>
            请在详情页头部点「安装到当前人物」；装好之后这里才会显示语音引擎状态、
            声纹档案与开关。
          </p>
        </div>
      ) : !plugin.enabled ? (
        <div className={styles.empty}>
          <h3>voice 插件已安装但未启用</h3>
          <p>启用后引擎状态与语音入口会立即恢复，已有语音和声纹数据保持不变。</p>
          <Button
            size="sm"
            onClick={() => restart.mutate()}
            loading={restart.isPending}
          >
            启用 voice 插件
          </Button>
        </div>
      ) : plugin.state === "error" ? (
        <div className={styles.empty}>
          <h3>voice 插件启动失败</h3>
          <p>
            具体报错已经显示在详情页头部。下面这个按钮会重新启用插件：后端每次都会重建
            当前人物的 voice 运行时，所以即使插件本来就是启用状态，也能真正重启一次并
            重新预热引擎。
          </p>
          <Button
            size="sm"
            variant="default"
            onClick={() => restart.mutate()}
            loading={restart.isPending}
          >
            重新启动插件
          </Button>
        </div>
      ) : (
        <>
          <section className={styles.section} aria-label="语音引擎状态">
            <h3 className={styles.sectionTitle}>
              引擎状态
              <small>来自 /voice/status</small>
            </h3>
            <div className={styles.engines}>
              <article className={styles.engine}>
                <div className={styles.engineHead}>
                  <span className={styles.engineName}>
                    Breeze TTS
                    <span className={styles.engineRole}>语音合成</span>
                  </span>
                  <Badge
                    size="sm"
                    variant="light"
                    color={engineTone(breeze?.state)}
                  >
                    {engineText(breeze?.state)}
                  </Badge>
                </div>
                <p className={styles.engineNote} data-state={breeze?.state}>
                  {engineNote(breeze)}
                </p>
              </article>
              <article className={styles.engine}>
                <div className={styles.engineHead}>
                  <span className={styles.engineName}>
                    SenseVoice ASR
                    <span className={styles.engineRole}>语音识别</span>
                  </span>
                  <Badge
                    size="sm"
                    variant="light"
                    color={engineTone(asr?.state)}
                  >
                    {engineText(asr?.state)}
                  </Badge>
                </div>
                <p className={styles.engineNote} data-state={asr?.state}>
                  {engineNote(asr)}
                </p>
              </article>
            </div>
            {warming && (
              <p className={styles.note}>
                预热请求已提交，引擎在后台启动；状态每 2 秒自动刷新，最多观察 45 秒。
              </p>
            )}
            {!engineRouteMounted && (
              <p className={styles.note}>
                语音条和实时语音通话都关闭时，voice 插件不挂载预热接口，因此这里无法
                预热引擎。
              </p>
            )}
          </section>

          <section className={styles.section} aria-label="语音数据占用">
            <h3 className={styles.sectionTitle}>数据占用</h3>
            <div className={styles.statGrid}>
              <div className={styles.stat}>
                <span>声纹档案</span>
                <strong>{profileCount} 份</strong>
                <small>
                  {profileCount === 0
                    ? "还没有学到任何声音"
                    : "只属于当前人物，换人物不共享"}
                </small>
              </div>
              <div className={styles.stat}>
                <span>语音附件</span>
                <strong>{audioFiles === 0 ? "暂无" : audioFiles + " 个"}</strong>
                <small>
                  {audioFiles === 0
                    ? "聊天里还没有保存过语音条"
                    : "共占用 " + formatBytes(audioBytes)}
                </small>
              </div>
              <div className={styles.stat}>
                <span>共享引擎租约</span>
                <strong>{diagnostics?.poolRefs ?? 0}</strong>
                <small>多人启用时复用同一份本地权重</small>
              </div>
              <div className={styles.stat}>
                <span>插件运行时长</span>
                <strong>{formatUptime(diagnostics?.uptimeMs ?? 0)}</strong>
                <small>
                  {diagnostics?.active === false ? "运行时没有启动" : "当前人物实例"}
                </small>
              </div>
            </div>
          </section>

          <section className={styles.section} aria-label="当前人物语音开关">
            <h3 className={styles.sectionTitle}>
              语音开关
              <small>保存会热重建当前人物的 voice 运行时</small>
            </h3>
            <div className={styles.switches}>
              {VOICE_SWITCHES.map((item) => {
                const field = plugin.configSchema.find(
                  (candidate) => candidate.key === item.key,
                );
                const saving = savingKey === item.key;
                return (
                  <div key={item.key} className={styles.switchRow}>
                    <Switch
                      checked={Boolean(config[item.key])}
                      label={field?.label ?? item.label}
                      description={field?.description ?? item.description}
                      disabled={saveConfig.isPending}
                      onChange={(event) =>
                        saveConfig.mutate({
                          [item.key]: event.currentTarget.checked,
                        })
                      }
                    />
                    {saving && <span className={styles.savingHint}>保存中…</span>}
                  </div>
                );
              })}
            </div>
            <p className={styles.note}>
              通话进行中不能修改，接口会拒绝并提示。音色 ID、语气指令、合成 Seed 与
              声纹阈值请在插件中心的「配置」里调整。
            </p>
          </section>

          <section className={styles.section} aria-label="当前生效的声音">
            <h3 className={styles.sectionTitle}>
              当前生效的声音
              <small>只读</small>
            </h3>
            <div className={styles.rows}>
              <div className={styles.row}>
                <span>默认音色</span>
                <strong>{defaults?.voiceId || "dafeiyu（本机默认）"}</strong>
              </div>
              <div className={styles.row}>
                <span>默认语气指令</span>
                <strong>
                  {defaults?.instruction || "Speak clearly and naturally."}
                </strong>
              </div>
              <div className={styles.row}>
                <span>合成 Seed</span>
                <strong>
                  {typeof defaults?.seed === "number" ? defaults.seed : "—"}
                </strong>
              </div>
            </div>
            <p className={styles.note}>
              这三项是 voice 插件配置的当前生效值，这里只读展示；改动请在插件中心完成。
            </p>
          </section>
        </>
      )}
    </div>
  );
}

export default VoicePanel;
