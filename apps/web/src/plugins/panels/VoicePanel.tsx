import {
  Alert,
  Button,
  FileButton,
  NumberInput,
  Select,
  Skeleton,
  Switch,
  Textarea,
} from "@mantine/core";
import { useMutation, useQuery, useQueryClient } from "@tanstack/react-query";
import {
  apiPrefix,
  ErrorSchema,
  VoiceStatusSchema,
  type PluginEntry,
  type VoiceStatus,
} from "@xder/contracts";
import { useEffect, useRef, useState } from "react";
import { Check } from "typebox/value";
import type { Static, TSchema } from "typebox";
import { pluginApi, pluginCatalogKey } from "../api";
import { characterHeader } from "../scope";
import { cloneVoice } from "../voice/voiceApi";
import {
  readLastCaptureDiagnostics,
  voiceCaptureDiagnosticsEvent,
  voiceSilenceOptions,
  voiceVadConfig,
  type VoiceCaptureDiagnostics,
} from "../voice/voiceCapture";
import {
  normalizeVoiceInstruction,
  voiceInstructionStorageKey,
} from "../voice/voiceSettings";
import {
  defaultVoiceSpeed,
  isVoiceSpeed,
  voiceSpeedOptions,
  type VoiceSpeed,
} from "../voice/voiceTempo";
import styles from "./VoicePanel.module.css";
import ui from "./Panel.module.css";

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

function engineText(state?: string) {
  if (!state) return "未知";
  return ENGINE_STATE_TEXT[state] ?? state;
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

/**
 * 浏览器采集开关。两项默认关闭：WebRTC APM 的降噪会把判定为噪声的 10 ms 帧
 * 整帧置成数字零，录音里留下 9~29 ms 的空洞（一卡一卡），识别也被切碎。
 */
const MIC_SWITCHES = [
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

/**
 * 五项「本机语音偏好」原先只存在于聊天里那个「语音设置」浮层（VoiceCall.tsx
 * 的 settingsOnly 模式），搬到本面板之后浮层才能撤掉。
 *
 * 下面三个键名在 voice/ 里没有导出：VoiceCall.tsx、useVoiceChat.ts、voiceReply.ts
 * 各自写了一份同样的字符串，所以这里只能照抄同名键；键名要是改了，三处和这里必须一起改。
 * 取值范围、默认值与归一化都不在这里重复实现，一律从 voice/ 的模块 import。
 */
const silenceStorageKey = "xder-voice-dispatch-silence-ms";
const speedStorageKey = "xder-voice-speed";
const seedStorageKey = "xder-voice-seed";
/** seed 上限：与 voice/ 三处读法、contracts 里 VoiceSpeechRequest.seed 的上限一致。 */
const seedMax = 2147483647;
/** seed 的默认值；VoiceCall.tsx 里叫 fallbackSeed。 */
const fallbackSeed = 42;

function readStoredPreference(key: string) {
  try {
    return window.localStorage.getItem(key);
  } catch {
    // 隐私模式或存储被禁用时读不到，按默认值处理。
    return null;
  }
}

function storePreference(key: string, value: string) {
  try {
    window.localStorage.setItem(key, value);
  } catch {
    // 写不进去时界面仍按新值显示；下次打开会回到上一次成功写入的值。
  }
}

function isValidSeed(value: number) {
  return Number.isFinite(value) && value >= 0 && value <= seedMax;
}

/** 读法与 VoiceCall.tsx 的 readInitialSilence 完全一致：非法值回落到 VAD 默认。 */
function readInitialSilenceMs() {
  const parsed = Number.parseInt(
    readStoredPreference(silenceStorageKey) ?? "",
    10,
  );
  return voiceSilenceOptions.some((option) => option === parsed)
    ? parsed
    : voiceVadConfig.dispatchSilenceMs;
}

/** 读法与 VoiceCall.tsx 的 readInitialSpeed 完全一致。 */
function readInitialSpeed(): VoiceSpeed {
  const parsed = Number.parseFloat(readStoredPreference(speedStorageKey) ?? "");
  return isVoiceSpeed(parsed) ? parsed : defaultVoiceSpeed;
}

/** 读法与 VoiceCall.tsx 的 readInitialInstruction 完全一致：存原文，读的时候才归一化。 */
function readInitialInstruction() {
  return normalizeVoiceInstruction(
    readStoredPreference(voiceInstructionStorageKey),
  );
}

/** 读法与 VoiceCall.tsx 的 readInitialSeed 完全一致。 */
function readInitialSeed() {
  const parsed = Number.parseInt(readStoredPreference(seedStorageKey) ?? "", 10);
  return isValidSeed(parsed) ? parsed : fallbackSeed;
}

/** 选项文案沿用「语音设置」浮层，免得同一个设置在两个地方有两种叫法。 */
const SILENCE_OPTIONS = voiceSilenceOptions.map((option) => ({
  value: String(option),
  label: `${(option / 1000).toFixed(1)} 秒`,
}));

const SPEED_OPTIONS = voiceSpeedOptions.map((option) => ({
  value: String(option),
  label:
    option === 1
      ? "1.0×（正常）"
      : `${option.toFixed(1)}×（${option < 1 ? "更慢" : "更快"}）`,
}));

/** 毫秒的短格式；超过 1 秒改用秒，便于一眼看出录音有多长。 */
function formatMs(value: number | undefined) {
  if (typeof value !== "number" || !Number.isFinite(value)) return "—";
  if (value >= 1000) return `${(value / 1000).toFixed(2)} 秒`;
  return `${value.toFixed(1)} ms`;
}

/**
 * 最近一次录音的采集健康度。录音结束时由 useVoiceChat / VoiceCall 写进本地
 * 存储并广播事件，所以面板开着也能立刻刷新。
 */
function useLatestCaptureDiagnostics() {
  const [diagnostics, setDiagnostics] =
    useState<VoiceCaptureDiagnostics | null>(readLastCaptureDiagnostics);
  useEffect(() => {
    const refresh = () => setDiagnostics(readLastCaptureDiagnostics());
    window.addEventListener(voiceCaptureDiagnosticsEvent, refresh);
    window.addEventListener("storage", refresh);
    return () => {
      window.removeEventListener(voiceCaptureDiagnosticsEvent, refresh);
      window.removeEventListener("storage", refresh);
    };
  }, []);
  return diagnostics;
}

export function VoicePanel({ characterId, entry }: VoicePanelProps) {
  const queryClient = useQueryClient();
  const [warmUntil, setWarmUntil] = useState(0);
  const warming = warmUntil > Date.now();

  // 本机语音偏好：和 VoiceCall 一样在挂载时读一次 localStorage，改动即时写回，
  // 所以这几项没有「保存」按钮，也没有未保存状态。
  const [silenceMs, setSilenceMs] = useState(readInitialSilenceMs);
  const [speed, setSpeed] = useState<VoiceSpeed>(readInitialSpeed);
  const [instruction, setInstruction] = useState(readInitialInstruction);
  // seed 存输入框里的原始值（用户清空时是空字符串），只有合法整数才写回本地。
  const [seedValue, setSeedValue] = useState<number | string>(readInitialSeed);
  const [cloneAudio, setCloneAudio] = useState<{
    fileName: string;
    base64: string;
  } | null>(null);
  const [cloneText, setCloneText] = useState("");
  const [cloneBusy, setCloneBusy] = useState(false);
  const [cloneNotice, setCloneNotice] = useState<{
    tone: "success" | "error";
    text: string;
  } | null>(null);
  // FileButton 不会自己清空原生 input：校验失败后不清空，用户再选同一个文件就不触发 change。
  const cloneResetRef = useRef<(() => void) | null>(null);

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
  // 最近一次录音的采集健康度：录音在聊天页发生，这里只读它留下的数字。
  const captureDiagnostics = useLatestCaptureDiagnostics();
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

  /** 停顿：只接受 voiceSilenceOptions 里的值，和浮层一样即时写回本地。 */
  function changeSilence(value: string | null) {
    const parsed = Number.parseInt(value ?? "", 10);
    if (!voiceSilenceOptions.some((option) => option === parsed)) return;
    setSilenceMs(parsed);
    storePreference(silenceStorageKey, String(parsed));
  }

  /** 语速：范围来自 voiceTempo.ts，取值必须过 isVoiceSpeed。 */
  function changeSpeed(value: string | null) {
    const parsed = Number.parseFloat(value ?? "");
    if (!isVoiceSpeed(parsed)) return;
    setSpeed(parsed);
    storePreference(speedStorageKey, String(parsed));
  }

  /** 语气：和浮层一样存原文，读取时再交给 normalizeVoiceInstruction。 */
  function changeInstruction(value: string) {
    setInstruction(value);
    storePreference(voiceInstructionStorageKey, value);
  }

  /** seed：只有 0..2147483647 的整数才写入，输入途中的空值不动已经存下的值。 */
  function changeSeed(value: number | string) {
    setSeedValue(value);
    const parsed =
      typeof value === "number" ? value : Number.parseInt(value, 10);
    if (isValidSeed(parsed)) storePreference(seedStorageKey, String(parsed));
  }

  /** 参考音频：校验项与提示文案都照搬 VoiceCall.tsx 的 handleCloneFile。 */
  async function pickCloneFile(file: File | null) {
    if (!file) return;
    if (file.size > 8 * 1024 * 1024) {
      setCloneNotice({
        tone: "error",
        text: "参考音频太大了，请控制在 8MB 以内（建议 5–20 秒清晰人声 WAV）。",
      });
      cloneResetRef.current?.();
      return;
    }
    const bytes = new Uint8Array(await file.arrayBuffer());
    if (
      bytes.length < 12 ||
      String.fromCharCode(...bytes.slice(0, 4)) !== "RIFF" ||
      String.fromCharCode(...bytes.slice(8, 12)) !== "WAVE"
    ) {
      setCloneNotice({
        tone: "error",
        text: "请选择 WAV 格式的参考音频（任意采样率；5–20 秒清晰人声，原话要和音频完全一致）。",
      });
      cloneResetRef.current?.();
      return;
    }
    // 分块转 base64：一次 spread 整个文件会撑爆函数参数栈。
    let binary = "";
    const chunk = 0x8000;
    for (let offset = 0; offset < bytes.length; offset += chunk) {
      binary += String.fromCharCode(...bytes.subarray(offset, offset + chunk));
    }
    setCloneAudio({ fileName: file.name, base64: btoa(binary) });
    setCloneNotice(null);
  }

  /** 保存克隆音色：调用顺序与提示文案都照搬 VoiceCall.tsx 的 saveClone。 */
  async function saveClone() {
    if (!cloneAudio || cloneText.trim().length === 0 || cloneBusy) return;
    setCloneBusy(true);
    setCloneNotice(null);
    try {
      const result = await cloneVoice({
        audioBase64: cloneAudio.base64,
        refText: cloneText.trim(),
      });
      setCloneAudio(null);
      setCloneText("");
      cloneResetRef.current?.();
      setCloneNotice({
        tone: "success",
        text: `已保存并固定音色 ${result.voiceId}，下一句开始生效。`,
      });
      // 浮层里对应的是 setEngineRefresh：克隆只往引擎目录写一份音色文件，
      // 插件配置的 voiceId 并不改动，所以这里也只重读一次引擎状态，
      // 让下面「当前生效的声音」显示这个新音色。
      if (active) void status.refetch();
    } catch (error) {
      setCloneNotice({
        tone: "error",
        text:
          error instanceof Error ? error.message : "克隆音色失败，请再试一次。",
      });
    } finally {
      setCloneBusy(false);
    }
  }

  const breeze = status.data?.breeze ?? diagnostics?.voice?.breeze;
  const asr = status.data?.asr ?? diagnostics?.voice?.asr;
  const defaults = status.data?.defaults ?? diagnostics?.voice?.defaults;
  // 固定音色：语气描述的叫法跟着它变（见下面的语音偏好区块）。
  const fixedVoiceId = defaults?.voiceId ?? null;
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

  const showSettings =
    !catalog.isPending && plugin.installed && plugin.enabled && plugin.state !== "error";
  const toolbar = (
    <div className={ui.inline}>
      <Button size="xs" variant="default" onClick={refresh} loading={refreshing}>
        刷新
      </Button>
    </div>
  );

  return (
    <div className={ui.panel}>
      {!showSettings && toolbar}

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
        <div className={ui.stack}>
          <Skeleton height={58} radius="md" />
          <Skeleton height={104} radius="md" />
          <Skeleton height={168} radius="md" />
          <p className={ui.note}>正在读取语音插件状态…</p>
        </div>
      ) : !plugin.installed ? (
        // The host only renders this panel for an installed plugin, so this is a
        // defensive branch: it explains the state instead of offering a second
        // install button next to the detail header's own.
        <div className={styles.empty}>
          <h3>voice 插件还没有安装到当前人物</h3>
          <p>请在详情页头部点「安装到当前人物」。</p>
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
            请查看详情页头部的报错。重新启动会重建当前人物的语音服务并预热引擎。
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
          <section className={ui.section} aria-label="当前人物语音开关">
            <header className={ui.head}>
              <h3>语音开关</h3>
              {toolbar}
            </header>
            <div className={ui.switches}>
              {VOICE_SWITCHES.map((item) => {
                const field = plugin.configSchema.find(
                  (candidate) => candidate.key === item.key,
                );
                const saving = savingKey === item.key;
                return (
                  <div key={item.key}>
                    <Switch
                      labelPosition="left"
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
                    {saving && <span className={ui.note}>保存中…</span>}
                  </div>
                );
              })}
            </div>
            <p className={ui.note}>
              仅对当前人物生效。更改后自动保存并重启语音服务，通话中不能修改。
              音色 ID、语气、Seed 和声纹阈值可在「配置」调整。
            </p>
          </section>

          <section className={ui.section} aria-label="语音偏好（本机）">
            <h3 className={ui.head}>
              语音偏好
              <small>本机偏好 · 自动保存</small>
            </h3>
            <p className={ui.note}>
              仅保存在当前浏览器，下次录音或合成时生效。清除站点数据会移除这些偏好，不会改动人物配置。
            </p>
            <div className={ui.fields}>
              <Select
                label="停顿多久算说完"
                description="默认 1.0 秒，想多留一点时间就调长。"
                data={SILENCE_OPTIONS}
                value={String(silenceMs)}
                allowDeselect={false}
                onChange={changeSilence}
              />
              <Select
                label="语速"
                description="0.8×–1.3×，不改变音色和音高。"
                data={SPEED_OPTIONS}
                value={String(speed)}
                allowDeselect={false}
                onChange={changeSpeed}
              />
              <NumberInput
                label="固定 seed"
                rightSectionWidth="calc(2 * var(--chat-target-sm))"
                description="0–2147483647，默认 42。固定合成细节。"
                value={seedValue}
                min={0}
                max={seedMax}
                step={1}
                allowDecimal={false}
                clampBehavior="strict"
                onChange={changeSeed}
              />
              <Textarea
                className={styles.prefWide}
                label={
                  fixedVoiceId
                    ? `语气描述（音色已固定为 ${fixedVoiceId}）`
                    : "语气 / 音色描述（未固定音色）"
                }
                description="优先使用角色本轮的语气。留空或填写 Speak clearly and naturally. 时回退到服务端默认语气。"
                value={instruction}
                onChange={(event) =>
                  changeInstruction(event.currentTarget.value)
                }
                autosize
                minRows={2}
                maxLength={1000}
              />
            </div>
          </section>

          <section className={ui.section} aria-label="麦克风采集">
            <h3 className={ui.head}>
              麦克风采集
              <small>更改后对下一次录音生效</small>
            </h3>
            <div className={ui.switches}>
              {MIC_SWITCHES.map((item) => {
                const field = plugin.configSchema.find(
                  (candidate) => candidate.key === item.key,
                );
                const saving = savingKey === item.key;
                return (
                  <div key={item.key}>
                    <Switch
                      labelPosition="left"
                      checked={config[item.key] === true}
                      label={field?.label ?? item.label}
                      description={item.description}
                      disabled={saveConfig.isPending}
                      onChange={(event) =>
                        saveConfig.mutate({
                          [item.key]: event.currentTarget.checked,
                        })
                      }
                    />
                    {saving && <span className={ui.note}>保存中…</span>}
                  </div>
                );
              })}
            </div>
            <details className={ui.details}>
              <summary>降噪与回声消除说明</summary>
              <div className={ui.stack}>
                {MIC_SWITCHES.map((item) => (
                  <p key={item.key} className={ui.note}>
                    {plugin.configSchema.find((field) => field.key === item.key)?.description ?? item.description}
                  </p>
                ))}
              </div>
            </details>
          </section>

          <section className={ui.section} aria-label="克隆音色">
            <h3 className={ui.head}>
              克隆音色
              <small>保存到本地语音引擎</small>
            </h3>
            <p className={ui.note}>
              选择 5–20 秒清晰人声 WAV（不超过 8 MB）。保存会覆盖当前固定音色（{fixedVoiceId ?? "dafeiyu"}），下一句生效，换浏览器也保留。
            </p>
            <div className={ui.inline}>
              <FileButton
                accept=".wav,audio/wav,audio/x-wav"
                resetRef={cloneResetRef}
                disabled={cloneBusy}
                onChange={(file) => {
                  void pickCloneFile(file);
                }}
              >
                {(props) => (
                  <Button
                    {...props}
                    size="sm"
                    variant="default"
                    aria-label="选择参考音频（WAV，不超过 8MB）"
                  >
                    选择参考音频
                  </Button>
                )}
              </FileButton>
              <span className={ui.note}>
                {cloneAudio
                  ? `已选择：${cloneAudio.fileName}`
                  : "还没有选择参考音频"}
              </span>
            </div>
            <Textarea
              label="参考音频里的原话"
              description="必须和音频里说的一字不差，否则克隆出来的音色会走样。"
              value={cloneText}
              onChange={(event) => setCloneText(event.currentTarget.value)}
              autosize
              minRows={2}
              maxLength={2000}
              disabled={cloneBusy}
            />
            {cloneNotice && (
              <p
                className={ui.note}
                data-tone={cloneNotice.tone}
                role={cloneNotice.tone === "error" ? "alert" : "status"}
              >
                {cloneNotice.text}
              </p>
            )}
            <div className={ui.actions}>
              <Button
                size="sm"
                loading={cloneBusy}
                disabled={
                  cloneBusy || !cloneAudio || cloneText.trim().length === 0
                }
                onClick={() => {
                  void saveClone();
                }}
              >
                {cloneBusy ? "正在保存音色…" : "保存克隆音色"}
              </Button>
            </div>
          </section>

          <section className={ui.section} aria-label="语音引擎状态">
            <header className={ui.head}>
              <h3>引擎状态</h3>
              <Button
                size="sm"
                variant="default"
                onClick={() => warm.mutate()}
                loading={warm.isPending}
                disabled={!engineRouteMounted}
              >
                一键预热
              </Button>
            </header>
            {warm.isError && (
              <Alert color="red" title="预热没有启动">
                {warm.error.message}
              </Alert>
            )}
            <div className={styles.engines}>
              {([
                ["Breeze TTS", "语音合成", breeze],
                ["SenseVoice ASR", "语音识别", asr],
              ] as const).map(([name, role, snapshot]) => (
                <article key={name} className={ui.field} data-state={snapshot?.state}>
                  <div className={ui.head}>
                    <strong>{name} <small>{role}</small></strong>
                    <span>{engineText(snapshot?.state)}</span>
                  </div>
                  <p className={ui.note}>{engineNote(snapshot)}</p>
                </article>
              ))}
            </div>
            <p className={ui.note}>来自 /voice/status</p>
            {warming && (
              <p className={ui.note}>
                已请求预热，每 2 秒刷新一次状态，最多持续 45 秒。
              </p>
            )}
            {!engineRouteMounted && (
              <p className={ui.note}>
                请先开启语音条或实时语音通话，再预热引擎。
              </p>
            )}
          </section>

          <section className={ui.section} aria-label="当前生效的声音">
            <h3 className={ui.head}>
              当前生效的声音
              <small>只读</small>
            </h3>
            <div className={ui.rows}>
              <div>
                <span>默认音色</span>
                <strong>{defaults?.voiceId || "dafeiyu（本机默认）"}</strong>
              </div>
              <div>
                <span>默认语气指令</span>
                <strong>
                  {defaults?.instruction || "Speak clearly and naturally."}
                </strong>
              </div>
              <div>
                <span>合成 Seed</span>
                <strong>
                  {typeof defaults?.seed === "number" ? defaults.seed : "—"}
                </strong>
              </div>
            </div>
            <p className={ui.note}>
              这里显示「配置」中的服务端默认值。本机语气和 seed 只覆盖当次合成请求。
            </p>
          </section>

          <details className={ui.details}>
            <summary>录音诊断与数据占用</summary>
            <div className={ui.stack}>
              <section className={ui.section} aria-label="最近一次录音">
                <h3 className={ui.head}>
                  最近一次录音
                  <small>采集健康度，来自浏览器本地存储</small>
                </h3>
                {captureDiagnostics ? (
                  <>
                    <div className={ui.stats}>
                      <div className={ui.stat}>
                        <span>录音时长</span>
                        <strong>{formatMs(captureDiagnostics.durationMs)}</strong>
                        <small>
                          {(captureDiagnostics.sampleRate ?? 0) / 1000} kHz 单声道
                        </small>
                      </div>
                      <div className={ui.stat}>
                        <span>精确零值段</span>
                        <strong>{captureDiagnostics.zeroRuns} 段</strong>
                        <small>
                          合计 {formatMs(captureDiagnostics.zeroTotalMs)}，最长{" "}
                          {formatMs(captureDiagnostics.longestZeroMs)}
                        </small>
                      </div>
                      <div className={ui.stat}>
                        <span>≥8 ms 空洞</span>
                        <strong>{captureDiagnostics.holeRuns} 段</strong>
                        <small>
                          合计 {formatMs(captureDiagnostics.holeMs)}
                          {captureDiagnostics.holeRuns > 0
                            ? "，被整帧掐掉的可疑位置"
                            : "，没有被整帧掐掉"}
                        </small>
                      </div>
                      <div className={ui.stat}>
                        <span>真实丢帧</span>
                        <strong>{captureDiagnostics.gapCount} 次</strong>
                        <small>
                          缺失 {captureDiagnostics.lostSamples} 样本
                          {captureDiagnostics.timelineOverflow ? "，时间轴溢出过" : ""}
                        </small>
                      </div>
                      <div className={ui.stat}>
                        <span>头尾裁剪</span>
                        <strong>
                          {formatMs(captureDiagnostics.trimmedHeadMs)} /{" "}
                          {formatMs(captureDiagnostics.trimmedTailMs)}
                        </strong>
                        <small>开麦预热与结尾零值只保留 200 ms</small>
                      </div>
                      <div className={ui.stat}>
                        <span>兜底填充</span>
                        <strong>{captureDiagnostics.filledRuns} 段</strong>
                        <small>
                          合计 {formatMs(captureDiagnostics.filledMs)}，填成 -60 dBFS 抖动
                        </small>
                      </div>
                    </div>
                    <p className={ui.note}>
                      采集设置：浏览器降噪
                      {captureDiagnostics.noiseSuppression ? "开" : "关"} · 回声消除
                      {captureDiagnostics.echoCancellation ? "开" : "关"} ·{" "}
                      {new Date(captureDiagnostics.at).toLocaleString()}。≥8 ms 空洞
                      通常与整帧降噪或兜底处理有关；「真实丢帧」才表示采集链路缺失数据。
                    </p>
                  </>
                ) : (
                  <p className={ui.note}>
                    在聊天里发一条语音后，这里会显示时长、零值段、空洞、丢帧、裁剪与填充。
                  </p>
                )}
              </section>

              <section className={ui.section} aria-label="语音数据占用">
                <h3 className={ui.head}>数据占用</h3>
                <div className={ui.stats}>
                  <div className={ui.stat}>
                    <span>声纹档案</span>
                    <strong>{profileCount} 份</strong>
                    <small>
                      {profileCount === 0
                        ? "还没有学到任何声音"
                        : "只属于当前人物，换人物不共享"}
                    </small>
                  </div>
                  <div className={ui.stat}>
                    <span>语音附件</span>
                    <strong>{audioFiles === 0 ? "暂无" : audioFiles + " 个"}</strong>
                    <small>
                      {audioFiles === 0
                        ? "聊天里还没有保存过语音条"
                        : "共占用 " + formatBytes(audioBytes)}
                    </small>
                  </div>
                  <div className={ui.stat}>
                    <span>共享引擎租约</span>
                    <strong>{diagnostics?.poolRefs ?? 0}</strong>
                    <small>多人启用时复用同一份本地权重</small>
                  </div>
                  <div className={ui.stat}>
                    <span>插件运行时长</span>
                    <strong>{formatUptime(diagnostics?.uptimeMs ?? 0)}</strong>
                    <small>
                      {diagnostics?.active === false ? "运行时没有启动" : "当前人物实例"}
                    </small>
                  </div>
                </div>
              </section>
            </div>
          </details>
        </>
      )}
    </div>
  );
}

export default VoicePanel;
