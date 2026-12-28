import { Button, Modal, Textarea, TextInput } from "@mantine/core";
import { useReducedMotion } from "@mantine/hooks";
import { useQueryClient } from "@tanstack/react-query";
import type {
  SessionDetail,
  VoiceCallRecord,
  VoiceCallStatus,
  VoiceStatus,
} from "@xder/contracts";
import {
  useEffect,
  useImperativeHandle,
  useLayoutEffect,
  useRef,
  useState,
  type ChangeEvent,
  type Ref,
} from "react";
import { useNavigate } from "react-router";
import { chatApi, streamGeneration } from "../../chatApi";
import { sessionHref } from "../../companionRoutes";
import type { DesktopCall, DesktopSpeech } from "../../desktopCompanionChannel";
import { Icon } from "../../Icon";
import { createGenerationId } from "../../useChat";
import {
  cloneVoice,
  createVoiceCall,
  createVoiceCallClip,
  endVoiceCall,
  fetchVoiceStatus,
  openSpeech,
  prepareVoiceEngine,
  requestVoiceCall,
  saveVoiceCallClipAudio,
  transcribeWav,
  updateVoiceCall,
} from "./voiceApi";
import {
  buildCaptureConstraints,
  defaultVoiceMicOptions,
  EnergyVad,
  encodeWavMono,
  ContinuousAudioTimeline,
  prepareCaptureAudio,
  publishCaptureDiagnostics,
  readCaptureMessage,
  voiceSilenceOptions,
  voicePeakDb,
  voiceVadConfig,
  type VoiceMicOptions,
  type VoiceTimelineStats,
} from "./voiceCapture";
import {
  createSpeechChunker,
  toDisplayCaption,
  toSpeakable,
} from "./voiceText";
import {
  normalizeVoiceInstruction,
  voiceInstructionStorageKey,
} from "./voiceSettings";
import {
  defaultVoiceSpeed,
  isVoiceSpeed,
  voiceSpeedOptions,
  WsolaTimeStretcher,
  type VoiceSpeed,
} from "./voiceTempo";
import { companionName, WhaleCompanion } from "../../WhaleCompanion";
import styles from "./VoiceCall.module.css";

type CallPhase =
  | "ringing"
  | "ready"
  | "listening"
  | "transcribing"
  | "thinking"
  | "speaking"
  | "declined"
  | "missed";
type TurnStatus = "streaming" | "complete" | "stopped" | "failed";

interface CallTurn {
  key: string;
  role: "user" | "assistant";
  text: string;
  status: TurnStatus;
  speakerId?: string;
  speakerName?: string;
}

interface ActiveTurn {
  generationId: string;
  sessionId: string;
  controller: AbortController;
  stopRequested: boolean;
  settled: boolean;
  speakerId?: string;
  speakerName?: string;
  done: Promise<void>;
}


interface ReplyState {
  key: string;
  llmDone: boolean;
  finalStatus: TurnStatus | null;
  instruction?: string;
}

interface SpeechItem {
  id: string;
  replyKey: string;
  text: string;
  started: boolean;
  instruction: string;
}

interface CapturedClipAudio {
  chunks: Float32Array[];
  total: number;
  sampleRate: number;
  uploaded: boolean;
}

const seedStorageKey = "xder-voice-seed";
const silenceStorageKey = "xder-voice-dispatch-silence-ms";
const speedStorageKey = "xder-voice-speed";
const fallbackSeed = 42;
const ringIntervalMs = 1400;
const ringDurationMs = 700;
// Three audible ringback beeps before an accepted call connects.
const outgoingRingMs = ringIntervalMs * 2 + ringDurationMs;

function readStored(key: string) {
  try {
    return window.localStorage.getItem(key);
  } catch {
    return null;
  }
}

function storeValue(key: string, value: string) {
  try {
    window.localStorage.setItem(key, value);
  } catch {
    // The setting still applies to this call when storage is unavailable.
  }
}

function readInitialInstruction() {
  return normalizeVoiceInstruction(readStored(voiceInstructionStorageKey));
}

function readInitialSeed() {
  const parsed = Number.parseInt(readStored(seedStorageKey) ?? "", 10);
  return Number.isFinite(parsed) && parsed >= 0 && parsed <= 2147483647
    ? parsed
    : fallbackSeed;
}

function readInitialSilence() {
  const parsed = Number.parseInt(readStored(silenceStorageKey) ?? "", 10);
  return voiceSilenceOptions.some((option) => option === parsed)
    ? parsed
    : voiceVadConfig.dispatchSilenceMs;
}

function readInitialSpeed(): VoiceSpeed {
  const parsed = Number.parseFloat(readStored(speedStorageKey) ?? "");
  return isVoiceSpeed(parsed) ? parsed : defaultVoiceSpeed;
}

function formatElapsed(totalSeconds: number) {
  const safe = Math.max(0, Math.floor(totalSeconds));
  const hours = Math.floor(safe / 3600);
  const minutes = Math.floor((safe % 3600) / 60);
  const seconds = safe % 60;
  const two = (value: number) => String(value).padStart(2, "0");
  return hours > 0
    ? `${hours}:${two(minutes)}:${two(seconds)}`
    : `${two(minutes)}:${two(seconds)}`;
}

function micErrorMessage(error: unknown) {
  if (error instanceof DOMException) {
    if (error.name === "NotAllowedError" || error.name === "SecurityError")
      return "请在浏览器中允许使用麦克风，然后返回聊天重新拨打。";
    if (error.name === "NotFoundError") return "没有找到可用的麦克风。";
    if (error.name === "NotSupportedError")
      return "当前浏览器无法建立 16 kHz 音频上下文，请改用最新版 Edge 或 Chrome。";
  }
  return "无法打开麦克风，请检查浏览器权限与输入设备。";
}

const engineStateText: Record<string, string> = {
  missing: "未安装",
  stopped: "未启动",
  starting: "启动中…",
  loading: "加载中…",
  ready: "已就绪",
  error: "出错",
};

export type VoiceCallControl = (action: "mute" | "interrupt" | "hangUp") => boolean;

export interface VoiceCallSnapshot {
  call: DesktopCall;
  notice: string | null;
  speech: DesktopSpeech | null;
}

interface VoiceCallProps {
  sessionId: string | null;
  onClose: () => void;
  controlRef?: Ref<VoiceCallControl>;
  onCallState?: (snapshot: VoiceCallSnapshot) => void;
  /**
   * 只显示设置、不拨号。**现在没有任何入口再传它**：语音设置已经归「插件管理 →
   * 语音」的面板（本机偏好与克隆音色都在那里），聊天菜单那条注入也撤掉了。
   * 保留这个模式是因为它内部那套本地偏好的读盘逻辑与通话共用；要清理就在
   * 能真机验收通话之后再整块删，别在没有通话验证的情况下动它。
   */
  settingsOnly?: boolean;
  /** 浏览器采集开关：默认两项都关，见 voiceCapture.ts 的 VoiceMicOptions。 */
  micOptions?: VoiceMicOptions;
}

export function VoiceCall({
  sessionId,
  onClose,
  controlRef,
  onCallState,
  settingsOnly = false,
  micOptions = defaultVoiceMicOptions,
}: VoiceCallProps) {
  const queryClient = useQueryClient();
  const navigate = useNavigate();
  const reduceMotion = useReducedMotion();
  // 采集开关跟着插件配置走；用 ref 读，getUserMedia 永远拿到最新的值。
  const micOptionsRef = useRef(micOptions);
  micOptionsRef.current = micOptions;
  const [phase, setPhaseState] = useState<CallPhase>(
    settingsOnly ? "ready" : "ringing",
  );
  const [declineReply, setDeclineReply] = useState("");
  const [turns, setTurns] = useState<CallTurn[]>([]);
  const [notice, setNotice] = useState<string | null>(null);
  const [muted, setMutedState] = useState(false);
  const [elapsed, setElapsed] = useState(0);
  const [startedAt, setStartedAt] = useState<number | null>(null);
  const [engine, setEngine] = useState<VoiceStatus | null>(null);
  const [engineChecking, setEngineChecking] = useState(true);
  const [engineError, setEngineError] = useState<string | null>(null);
  const [engineRefresh, setEngineRefresh] = useState(0);
  const [instruction, setInstructionState] = useState(readInitialInstruction);
  const [seedText, setSeedText] = useState(() => String(readInitialSeed()));
  const [silenceMs, setSilenceMs] = useState(readInitialSilence);
  const [speed, setSpeed] = useState<VoiceSpeed>(readInitialSpeed);
  const [cloneFileName, setCloneFileName] = useState<string | null>(null);
  const [cloneBase64, setCloneBase64] = useState<string | null>(null);
  const [cloneText, setCloneText] = useState("");
  const [cloneBusy, setCloneBusy] = useState(false);

  const phaseRef = useRef<CallPhase>(settingsOnly ? "ready" : "ringing");
  const activeRef = useRef(false);
  const mutedRef = useRef(false);
  const mountedRef = useRef(true);
  const sessionRef = useRef<string | null>(sessionId);
  const instructionRef = useRef(instruction);
  const seedRef = useRef(fallbackSeed);
  const silenceRef = useRef(silenceMs);
  const speedRef = useRef<VoiceSpeed>(speed);
  const transcriptRef = useRef<HTMLDivElement>(null);
  const cloneInputRef = useRef<HTMLInputElement | null>(null);

  const streamRef = useRef<MediaStream | null>(null);
  /** 通话专用 AEC 是否真的被浏览器启用；关闭时不把回采当成用户插话。 */
  const echoCancellationActiveRef = useRef(false);
  const captureContextRef = useRef<AudioContext | null>(null);
  const captureSourceRef = useRef<MediaStreamAudioSourceNode | null>(null);
  const captureNodeRef = useRef<AudioWorkletNode | null>(null);
  const vadRef = useRef<EnergyVad | null>(null);
  /** 整通电话的连续时间轴：每一帧都按顺序保存，每轮提交识别时从里面取。 */
  const timelineRef = useRef<ContinuousAudioTimeline | null>(null);
  /** VAD 报出的当前片段在时间轴上的起点（含 pre-roll）。 */
  const segmentStartRef = useRef(0);
  /** 还没提交识别的区间：多段会合并成一段连续音频，中间不挖空。 */
  const pendingSegmentRef = useRef<{ start: number; end: number } | null>(
    null,
  );
  const transcribeAbortRef = useRef<AbortController | null>(null);
  const callRequestAbortRef = useRef<AbortController | null>(null);
  const ringbackTimerRef = useRef<number | null>(null);
  const ringbackNodesRef = useRef<
    { oscillator: OscillatorNode; gain: GainNode }[]
  >([]);

  const playbackContextRef = useRef<AudioContext | null>(null);
  const playbackSourcesRef = useRef<Set<AudioBufferSourceNode>>(new Set());
  const nextPlayTimeRef = useRef(0);
  const bubbleTimersRef = useRef<Map<string, number>>(new Map());
  const ttsQueueRef = useRef<SpeechItem[]>([]);
  const ttsActiveRef = useRef(false);
  const ttsAbortRef = useRef<AbortController | null>(null);
  const ttsSeqRef = useRef(0);
  const audioEpochRef = useRef(0);
  const replyRef = useRef<ReplyState | null>(null);


  const turnRef = useRef<ActiveTurn | null>(null);

  const callIdRef = useRef<string | null>(null);
  const callRecordRef = useRef<VoiceCallRecord | null>(null);
  const callRecordPromiseRef = useRef<Promise<string | null> | null>(null);
  const callStatusQueueRef = useRef<Promise<void>>(Promise.resolve());
  const callClipQueueRef = useRef<Promise<void>>(Promise.resolve());
  const connectedAtRef = useRef<number | null>(null);
  const replyClipIdsRef = useRef(new Map<string, string>());
  const clipAudioRef = useRef(new Map<string, CapturedClipAudio>());

  instructionRef.current = instruction;
  silenceRef.current = silenceMs;
  speedRef.current = speed;
  const parsedSeed = Number.parseInt(seedText, 10);
  seedRef.current =
    Number.isFinite(parsedSeed) && parsedSeed >= 0 && parsedSeed <= 2147483647
      ? parsedSeed
      : fallbackSeed;

  const startEnabled =
    engine !== null &&
    engine.breeze.state === "ready" &&
    engine.asr.state === "ready" &&
    !engineChecking;

  function setPhase(next: CallPhase) {
    phaseRef.current = next;
    setPhaseState(next);
  }

  useEffect(() => {
    if (sessionId !== null) sessionRef.current = sessionId;
  }, [sessionId]);

  useEffect(() => {
    let cancelled = false;
    let timer: number | undefined;
    const check = async () => {
      try {
        let status = await fetchVoiceStatus();
        if (cancelled) return;
        setEngine(status);
        setEngineError(null);
        if (
          status.breeze.state === "stopped" ||
          status.asr.state === "stopped"
        ) {
          status = await prepareVoiceEngine();
          if (cancelled) return;
          setEngine(status);
        }
        const pending =
          ["stopped", "starting", "loading"].includes(status.breeze.state) ||
          ["stopped", "loading"].includes(status.asr.state);
        if (pending) {
          setEngineChecking(true);
          timer = window.setTimeout(() => {
            void check();
          }, 700);
          return;
        }
        setEngineChecking(false);
      } catch (error) {
        if (cancelled) return;
        setEngineError(
          error instanceof Error ? error.message : "无法读取本地语音状态。",
        );
        setEngineChecking(false);
      }
    };
    void check();
    return () => {
      cancelled = true;
      if (timer !== undefined) window.clearTimeout(timer);
    };
  }, [engineRefresh]);

  useEffect(() => {
    if (startedAt === null || phase === "ready") return;
    const tick = () => setElapsed(Math.floor((Date.now() - startedAt) / 1000));
    tick();
    const timer = window.setInterval(tick, 500);
    return () => window.clearInterval(timer);
  }, [phase, startedAt]);

  useEffect(() => {
    const element = transcriptRef.current;
    if (element) element.scrollTop = element.scrollHeight;
  }, [turns]);

  function upsertCallCache(record: VoiceCallRecord) {
    const targetSession = record.sessionId ?? sessionRef.current;
    if (!targetSession) return;
    queryClient.setQueryData<SessionDetail>(
      ["session", targetSession],
      (saved) => {
        if (!saved) return saved;
        const exists = saved.calls.some((call) => call.id === record.id);
        return {
          ...saved,
          calls: exists
            ? saved.calls.map((call) => (call.id === record.id ? record : call))
            : [...saved.calls, record],
        };
      },
    );
  }

  function optimisticCallStatus(status: Exclude<VoiceCallStatus, "ringing">) {
    const current = callRecordRef.current;
    if (!current) return;
    const now = Date.now();
    const terminal = status !== "active";
    const durationMs =
      terminal && current.status === "active"
        ? Math.max(0, now - (connectedAtRef.current ?? now))
        : status === "active"
          ? 0
          : current.durationMs;
    const next: VoiceCallRecord = {
      ...current,
      status,
      durationMs,
      ...(terminal ? { endedAt: new Date(now).toISOString() } : {}),
    };
    callRecordRef.current = next;
    upsertCallCache(next);
  }

  /** Creates this dial attempt once, even under React StrictMode effect reruns. */
  function ensureCallRecord(): Promise<string | null> {
    if (callIdRef.current) return Promise.resolve(callIdRef.current);
    if (callRecordPromiseRef.current) return callRecordPromiseRef.current;
    const pending = (async () => {
      try {
        let targetSession = sessionRef.current;
        if (!targetSession) {
          const session = await chatApi.createSession(
            new AbortController().signal,
          );
          targetSession = session.id;
          sessionRef.current = targetSession;
          void navigate(sessionHref(targetSession), { replace: true });
          void queryClient.invalidateQueries({ queryKey: ["sessions"] });
        }
        const record = await createVoiceCall(targetSession);
        callIdRef.current = record.id;
        callRecordRef.current = record;
        upsertCallCache(record);
        void queryClient.invalidateQueries({
          queryKey: ["session", targetSession],
        });
        return record.id;
      } catch (error) {
        callRecordPromiseRef.current = null;
        if (mountedRef.current)
          setNotice(
            error instanceof Error
              ? `通话记录没有保存成功：${error.message}`
              : "通话记录没有保存成功。",
          );
        return null;
      }
    })();
    callRecordPromiseRef.current = pending;
    return pending;
  }

  function queueCallUpdate(update: {
    status?: Exclude<VoiceCallStatus, "ringing">;
    sessionId?: string;
  }) {
    if (update.status) optimisticCallStatus(update.status);
    const run = callStatusQueueRef.current.then(async () => {
      const callId = await ensureCallRecord();
      if (!callId) return;
      try {
        const record = await updateVoiceCall(callId, update);
        if (callIdRef.current !== callId) return;
        callRecordRef.current = record;
        upsertCallCache(record);
        void queryClient.invalidateQueries({ queryKey: ["sessions"] });
        if (update.sessionId)
          void queryClient.invalidateQueries({
            queryKey: ["session", record.sessionId ?? update.sessionId],
          });
      } catch (error) {
        if (mountedRef.current)
          setNotice(
            error instanceof Error
              ? `通话记录没有保存成功：${error.message}`
              : "通话记录没有保存成功。",
          );
      }
    });
    callStatusQueueRef.current = run.catch(() => undefined);
    return run;
  }

  function reportCallEnded(
    reason: "hangup" | "declined" | "missed" | "cancelled",
  ) {
    const activeSession = sessionRef.current;
    if (activeSession) {
      void endVoiceCall(activeSession, reason).catch(() => undefined);
    }
    const status: Exclude<VoiceCallStatus, "ringing"> =
      reason === "hangup" ? "completed" : reason;
    void queueCallUpdate({ status });
  }

  /** Serializes clip reservations so the detail list keeps chronological order. */
  function reserveVoiceCallClip(
    role: "user" | "assistant",
    kind: "greeting" | "turn",
    speaker?: { speakerId?: string; speakerName?: string },
  ): Promise<string | null> {
    const run = callClipQueueRef.current.then(async () => {
      const callId = await ensureCallRecord();
      if (!callId) return null;
      try {
        const clip = await createVoiceCallClip(callId, role, kind, speaker);
        return clip.id;
      } catch (error) {
        if (mountedRef.current)
          setNotice(
            error instanceof Error
              ? `通话语音条记录没有创建成功：${error.message}`
              : "通话语音条记录没有创建成功。",
          );
        return null;
      }
    });
    callClipQueueRef.current = run.then(() => undefined).catch(() => undefined);
    return run;
  }

  async function uploadCallClipAudio(clipId: string, audio: Blob) {
    try {
      await saveVoiceCallClipAudio(clipId, audio);
      const targetSession =
        callRecordRef.current?.sessionId ?? sessionRef.current;
      if (targetSession) {
        // The canonical clip list comes from the server; refresh the chat
        // cache that is visible underneath this full-screen call.
        void queryClient.invalidateQueries({
          queryKey: ["session", targetSession],
        });
      }
    } catch (error) {
      if (mountedRef.current)
        setNotice(
          error instanceof Error
            ? `有一段通话语音没有保存成功：${error.message}`
            : "有一段通话语音没有保存成功。",
        );
    }
  }

  function finalizeClipAudio(replyKey: string) {
    const capture = clipAudioRef.current.get(replyKey);
    if (!capture || capture.uploaded || capture.total === 0) return;
    capture.uploaded = true;
    clipAudioRef.current.delete(replyKey);
    const clipId = replyClipIdsRef.current.get(replyKey);
    replyClipIdsRef.current.delete(replyKey);
    if (!clipId) return;
    const merged = new Float32Array(capture.total);
    let offset = 0;
    for (const chunk of capture.chunks) {
      merged.set(chunk, offset);
      offset += chunk.length;
    }
    const wav = encodeWavMono(merged, capture.sampleRate);
    void uploadCallClipAudio(clipId, new Blob([wav], { type: "audio/wav" }));
  }

  function finalizeOutstandingClipAudio() {
    for (const replyKey of [...clipAudioRef.current.keys()])
      finalizeClipAudio(replyKey);
  }

  useEffect(() => {
    mountedRef.current = true;
    return () => {
      mountedRef.current = false;
      if (activeRef.current) reportCallEnded("hangup");
      activeRef.current = false;
      finalizeOutstandingClipAudio();
      callRequestAbortRef.current?.abort();
      callRequestAbortRef.current = null;
      transcribeAbortRef.current?.abort();
      transcribeAbortRef.current = null;
      teardownAudio();
      const turn = turnRef.current;
      if (turn && !turn.settled) {
        turn.stopRequested = true;
        void chatApi
          .stop(turn.sessionId, turn.generationId, new AbortController().signal)
          .catch(() => undefined);
      }
    };
  }, []);

  useEffect(() => {
    if (settingsOnly) return;
    // One record is created for every dial attempt and stays in the main chat
    // timeline even if the call is cancelled, declined or never connects.
    let cancelled = false;
    const controller = new AbortController();
    callRequestAbortRef.current = controller;
    const ringStartedAt = Date.now();
    // 浏览器也可能暴露 Web Audio 接口，但拒绝创建音频上下文。
    try {
      startRingback();
    } catch {
      stopRingback();
    }
    void (async () => {
      try {
        // A brand-new chat acquires its session at dial time so even an
        // unsuccessful attempt has a visible record bubble in its timeline.
        await ensureCallRecord();
        if (cancelled) return;
        const decision = await requestVoiceCall(
          sessionRef.current,
          controller.signal,
        );
        if (cancelled) return;
        if (decision.decision === "reject") {
          stopRingback();
          reportCallEnded("declined");
          if (mountedRef.current) {
            setDeclineReply(
              decision.reply || "我现在不太方便接电话，等会儿再说好不好。",
            );
            setPhase("declined");
          }
          return;
        }
        const remaining = outgoingRingMs - (Date.now() - ringStartedAt);
        if (remaining > 0) {
          await new Promise<void>((resolve) => {
            window.setTimeout(resolve, remaining);
          });
        }
        if (cancelled) return;
        stopRingback();
        if (!mountedRef.current) return;
        await connectCall(decision.reply, decision.tone ?? "");
      } catch (error) {
        if (cancelled || controller.signal.aborted) return;
        stopRingback();
        reportCallEnded("missed");
        if (!mountedRef.current) return;
        setNotice(
          error instanceof Error ? error.message : "没有接通，等会儿再试试吧。",
        );
        setPhase("missed");
      } finally {
        if (callRequestAbortRef.current === controller)
          callRequestAbortRef.current = null;
      }
    })();
    return () => {
      cancelled = true;
      controller.abort();
      stopRingback();
    };
  }, [settingsOnly]);

  function stopCapture() {
    const node = captureNodeRef.current;
    captureNodeRef.current = null;
    if (node) {
      node.port.onmessage = null;
      try {
        node.disconnect();
      } catch {
        // Already disconnected.
      }
    }
    const source = captureSourceRef.current;
    captureSourceRef.current = null;
    if (source) {
      try {
        source.disconnect();
      } catch {
        // Already disconnected.
      }
    }
    const stream = streamRef.current;
    streamRef.current = null;
    if (stream) for (const track of stream.getTracks()) track.stop();
    const context = captureContextRef.current;
    captureContextRef.current = null;
    if (context) void context.close().catch(() => undefined);
    echoCancellationActiveRef.current = false;
    vadRef.current?.reset();
    vadRef.current = null;
    timelineRef.current = null;
    pendingSegmentRef.current = null;
    segmentStartRef.current = 0;
  }

  function ensurePlaybackContext() {
    let context = playbackContextRef.current;
    if (!context || context.state === "closed") {
      context = new AudioContext();
      playbackContextRef.current = context;
    }
    if (context.state === "suspended")
      void context.resume().catch(() => undefined);
    return context;
  }

  function stopRingback() {
    if (ringbackTimerRef.current !== null) {
      window.clearInterval(ringbackTimerRef.current);
      ringbackTimerRef.current = null;
    }
    for (const node of ringbackNodesRef.current) {
      node.oscillator.onended = null;
      try {
        node.oscillator.stop();
      } catch {
        // Already stopped.
      }
      try {
        node.oscillator.disconnect();
      } catch {
        // Already disconnected.
      }
      try {
        node.gain.disconnect();
      } catch {
        // Already disconnected.
      }
    }
    ringbackNodesRef.current = [];
  }

  function startRingback() {
    stopRingback();
    // 回铃只是提示；缺少 Web Audio 时仍要能取消拨号或查看拒接原因。
    if (typeof AudioContext === "undefined") return;
    const context = ensurePlaybackContext();
    void context.resume().catch(() => undefined);
    const beep = () => {
      const current = playbackContextRef.current;
      if (!current || current.state === "closed") return;
      const now = current.currentTime;
      const oscillator = current.createOscillator();
      const gain = current.createGain();
      oscillator.type = "sine";
      oscillator.frequency.setValueAtTime(440, now);
      gain.gain.setValueAtTime(0, now);
      gain.gain.linearRampToValueAtTime(0.12, now + 0.04);
      gain.gain.setValueAtTime(0.12, now + 0.58);
      gain.gain.linearRampToValueAtTime(0, now + 0.7);
      oscillator.connect(gain);
      gain.connect(current.destination);
      oscillator.onended = () => {
        ringbackNodesRef.current = ringbackNodesRef.current.filter(
          (node) => node.oscillator !== oscillator,
        );
        try {
          oscillator.disconnect();
        } catch {
          // Already disconnected.
        }
        try {
          gain.disconnect();
        } catch {
          // Already disconnected.
        }
      };
      oscillator.start(now);
      oscillator.stop(now + 0.72);
      ringbackNodesRef.current.push({ oscillator, gain });
    };
    beep();
    ringbackTimerRef.current = window.setInterval(() => {
      try {
        beep();
      } catch {
        stopRingback();
      }
    }, ringIntervalMs);
  }

  function clearPlayback() {
    audioEpochRef.current += 1;
    const abort = ttsAbortRef.current;
    ttsAbortRef.current = null;
    if (abort) abort.abort();
    ttsActiveRef.current = false;
    ttsQueueRef.current = [];
    for (const timer of bubbleTimersRef.current.values())
      window.clearTimeout(timer);
    bubbleTimersRef.current.clear();
    for (const source of playbackSourcesRef.current) {
      source.onended = null;
      try {
        source.stop();
      } catch {
        // Already stopped.
      }
      try {
        source.disconnect();
      } catch {
        // Already disconnected.
      }
    }
    playbackSourcesRef.current.clear();
    nextPlayTimeRef.current = 0;
  }

  function teardownPlayback() {
    clearPlayback();
    const context = playbackContextRef.current;
    playbackContextRef.current = null;
    if (context) void context.close().catch(() => undefined);
  }

  function teardownAudio() {
    stopRingback();
    stopCapture();
    teardownPlayback();
  }

  function requestStopTurn(turn: ActiveTurn) {
    if (turn.stopRequested || turn.settled) return;
    turn.stopRequested = true;
    void chatApi
      .stop(turn.sessionId, turn.generationId, new AbortController().signal)
      .catch(() => undefined);
  }

  async function waitForTurn(turn: ActiveTurn) {
    if (turn.settled) return;
    let timer: number | undefined;
    await Promise.race([
      turn.done,
      new Promise<void>((resolve) => {
        timer = window.setTimeout(resolve, 2500);
      }),
    ]);
    if (timer !== undefined) window.clearTimeout(timer);
    if (!turn.settled) {
      turn.controller.abort();
      let abortTimer: number | undefined;
      await Promise.race([
        turn.done,
        new Promise<void>((resolve) => {
          abortTimer = window.setTimeout(resolve, 800);
        }),
      ]);
      if (abortTimer !== undefined) window.clearTimeout(abortTimer);
    }
  }

  function updateTurnStatus(key: string, status: TurnStatus) {
    if (!mountedRef.current) return;
    setTurns((existing) =>
      existing.map((item) => (item.key === key ? { ...item, status } : item)),
    );
  }

  function appendSpokenText(replyKey: string, rawText: string) {
    const reply = replyRef.current;
    if (!reply || reply.key !== replyKey) return;
    const text = toDisplayCaption(rawText);
    if (!text) return;
    if (mountedRef.current) {
      setTurns((existing) => {
        const index = existing.findIndex((item) => item.key === replyKey);
        if (index >= 0) {
          const current = existing[index];
          if (!current) return existing;
          const next = [...existing];
          next[index] = {
            ...current,
            text: current.text ? `${current.text} ${text}` : text,
          };
          return next;
        }
        return [
          ...existing,
          {
            key: replyKey,
            role: "assistant",
            text,
            status: reply.finalStatus ?? "streaming",
          },
        ];
      });
    }
    if (phaseRef.current === "thinking" || phaseRef.current === "transcribing")
      setPhase("speaking");
  }

  function maybeSettlePlayback() {
    if (!activeRef.current) return;
    const reply = replyRef.current;
    const busy =
      ttsQueueRef.current.length > 0 ||
      ttsActiveRef.current ||
      playbackSourcesRef.current.size > 0 ||
      bubbleTimersRef.current.size > 0;
    if (busy) return;
    if (!reply) {
      if (phaseRef.current === "speaking" || phaseRef.current === "thinking")
        setPhase("listening");
      return;
    }
    if (!reply.llmDone || reply.finalStatus === null) {
      if (!reply.llmDone && phaseRef.current === "speaking")
        setPhase("thinking");
      return;
    }
    updateTurnStatus(reply.key, reply.finalStatus);
    finalizeClipAudio(reply.key);
    replyRef.current = null;
    if (phaseRef.current === "speaking" || phaseRef.current === "thinking")
      setPhase("listening");
  }

  function scheduleAudio(
    item: SpeechItem,
    samples: Float32Array,
    sampleRate: number,
    epoch: number,
  ) {
    const context = playbackContextRef.current;
    if (!context || context.state === "closed") return;
    if (epoch !== audioEpochRef.current) return;
    let capture = clipAudioRef.current.get(item.replyKey);
    if (!capture) {
      capture = { chunks: [], total: 0, sampleRate, uploaded: false };
      clipAudioRef.current.set(item.replyKey, capture);
    }
    if (capture.sampleRate === 0) capture.sampleRate = sampleRate;
    if (!capture.uploaded && capture.sampleRate === sampleRate) {
      capture.chunks.push(samples.slice());
      capture.total += samples.length;
    }
    const buffer = context.createBuffer(1, samples.length, sampleRate);
    buffer.getChannelData(0).set(samples);
    const source = context.createBufferSource();
    source.buffer = buffer;
    source.connect(context.destination);
    const when = Math.max(nextPlayTimeRef.current, context.currentTime + 0.05);
    nextPlayTimeRef.current = when + buffer.duration;
    playbackSourcesRef.current.add(source);
    source.onended = () => {
      playbackSourcesRef.current.delete(source);
      try {
        source.disconnect();
      } catch {
        // Already disconnected.
      }
      maybeSettlePlayback();
    };
    source.start(when);
    if (!item.started) {
      item.started = true;
      const delay = Math.max(0, (when - context.currentTime) * 1000);
      const timer = window.setTimeout(() => {
        bubbleTimersRef.current.delete(item.id);
        if (epoch !== audioEpochRef.current || !activeRef.current) return;
        appendSpokenText(item.replyKey, item.text);
      }, delay);
      bubbleTimersRef.current.set(item.id, timer);
    }
  }

  async function pumpTts() {
    if (ttsActiveRef.current || !activeRef.current) return;
    const item = ttsQueueRef.current[0];
    if (!item) {
      maybeSettlePlayback();
      return;
    }

    const epoch = audioEpochRef.current;
    ttsActiveRef.current = true;
    const controller = new AbortController();
    ttsAbortRef.current = controller;
    try {
      const response = await openSpeech({
        text: item.text,
        instruction: item.instruction || instructionRef.current,
        seed: seedRef.current,
        signal: controller.signal,
      });
      const reader = response.stream.getReader();
      const speed = speedRef.current;
      const stretcher =
        speed === 1 ? null : new WsolaTimeStretcher(speed, response.sampleRate);
      let leftover: Uint8Array | null = null;
      for (;;) {
        const { done, value } = await reader.read();
        if (done) break;
        if (!value || value.byteLength === 0) continue;
        if (epoch !== audioEpochRef.current || !activeRef.current) {
          await reader.cancel().catch(() => undefined);
          return;
        }
        let bytes: Uint8Array;
        if (leftover && leftover.byteLength > 0) {
          bytes = new Uint8Array(leftover.byteLength + value.byteLength);
          bytes.set(leftover, 0);
          bytes.set(value, leftover.byteLength);
        } else {
          bytes = value;
        }
        const evenLength = bytes.byteLength - (bytes.byteLength % 2);
        leftover =
          evenLength === bytes.byteLength ? null : bytes.slice(evenLength);
        if (evenLength === 0) continue;
        const view = new DataView(bytes.buffer, bytes.byteOffset, evenLength);
        const samples = new Float32Array(evenLength / 2);
        for (let index = 0; index < samples.length; index += 1) {
          samples[index] = view.getInt16(index * 2, true) / 32768;
        }
        const stretched = stretcher ? stretcher.push(samples) : samples;
        if (stretched.length > 0)
          scheduleAudio(item, stretched, response.sampleRate, epoch);
      }
      if (epoch !== audioEpochRef.current) return;
      if (stretcher) {
        const tail = stretcher.flush();
        if (tail.length > 0)
          scheduleAudio(item, tail, response.sampleRate, epoch);
      }
    } catch (error) {
      if (
        controller.signal.aborted ||
        epoch !== audioEpochRef.current ||
        !activeRef.current
      )
        return;
      if (mountedRef.current)
        setNotice(
          error instanceof Error && error.message
            ? error.message
            : "本地语音合成失败，请再试一次。",
        );
      const reply = replyRef.current;
      if (reply) finalizeClipAudio(reply.key);
      clearPlayback();
      replyRef.current = null;
      if (reply) updateTurnStatus(reply.key, "failed");
      const turn = turnRef.current;
      if (turn) requestStopTurn(turn);
      if (activeRef.current) setPhase("listening");
      return;
    } finally {
      if (ttsAbortRef.current === controller) ttsAbortRef.current = null;
      if (epoch === audioEpochRef.current) {
        ttsActiveRef.current = false;
        if (ttsQueueRef.current[0]?.id === item.id) ttsQueueRef.current.shift();
        maybeSettlePlayback();
        if (activeRef.current && ttsQueueRef.current.length > 0) void pumpTts();
      }
    }
  }

  function enqueueSpeech(text: string, replyKey: string) {
    const reply = replyRef.current;
    if (!reply || reply.key !== replyKey || !activeRef.current) return;
    // 她这一轮选择不出声时没有正文，不该往合成队列里塞空条目。
    if (!text.trim()) return;
    ttsSeqRef.current += 1;
    ttsQueueRef.current.push({
      id: `speech-${ttsSeqRef.current}`,
      replyKey,
      text,
      started: false,
      instruction: reply.instruction || instructionRef.current,
    });
    void pumpTts();
  }

  function interruptPlayback() {
    if (!activeRef.current) return;
    const reply = replyRef.current;
    const turn = turnRef.current;
    const busy =
      reply !== null ||
      turn !== null ||
      playbackSourcesRef.current.size > 0 ||
      ttsQueueRef.current.length > 0;
    if (!busy) return;
    if (reply) finalizeClipAudio(reply.key);
    clearPlayback();
    replyRef.current = null;
    if (reply) updateTurnStatus(reply.key, "stopped");
    if (turn) requestStopTurn(turn);
    setPhase("listening");
  }

  async function runTurn(
    turn: ActiveTurn,
    content: string,
    assistantKey: string,
  ) {
    let status: TurnStatus = "complete";
    const chunker = createSpeechChunker();
    try {
      const replies = await streamGeneration({
        sessionId: turn.sessionId,
        generationId: turn.generationId,
        content,
        signal: turn.controller.signal,
        messageType: "voice_call",
        callId: callIdRef.current ?? undefined,
        speakerId: turn.speakerId,
        speakerName: turn.speakerName,
        onEvent(event) {
          if (!mountedRef.current) return;
          if (event.type === "start") {
            if (
              phaseRef.current === "listening" ||
              phaseRef.current === "transcribing"
            )
              setPhase("thinking");
            return;
          }
          if (event.type === "tone") {
            if (replyRef.current?.key === assistantKey)
              replyRef.current.instruction = event.instruction;
            return;
          }
          if (event.type !== "delta") return;
          if (turn.stopRequested || replyRef.current?.key !== assistantKey)
            return;
          for (const chunk of chunker.push(event.text))
            enqueueSpeech(chunk, assistantKey);
        },
      });
      const final = replies.at(-1);
      if (!final) throw new Error("回复流缺少最终状态。");
      if (turn.stopRequested) status = "stopped";
      else if (final.status === "failed") status = "failed";
      else if (final.status === "stopped") status = "stopped";
      else if (replyRef.current?.key === assistantKey) {
        for (const chunk of chunker.flush()) enqueueSpeech(chunk, assistantKey);
      }
    } catch (error) {
      if (turn.stopRequested || turn.controller.signal.aborted)
        status = "stopped";
      else {
        status = "failed";
        if (mountedRef.current)
          setNotice(
            error instanceof Error && error.message
              ? `回复没有说完：${error.message}`
              : "回复没有说完，请再试一次。",
          );
      }
    } finally {
      turn.settled = true;
      if (turnRef.current === turn) turnRef.current = null;
      const reply = replyRef.current;
      if (reply?.key === assistantKey) {
        reply.llmDone = true;
        reply.finalStatus = status;
        if (status === "failed" && mountedRef.current)
          setNotice((previous) => previous ?? "回复没有说完，请再试一次。");
        updateTurnStatus(assistantKey, status);
        maybeSettlePlayback();
      }
      void queryClient.invalidateQueries({
        queryKey: ["session", turn.sessionId],
      });
      void queryClient.invalidateQueries({ queryKey: ["sessions"] });
    }
  }

  async function submitUtterance(
    rawText: string,
    userWav?: Blob,
    speakerId?: string,
    speakerName?: string,
  ) {
    if (!activeRef.current) return;
    const content = rawText.trim();
    if (!content) return;
    setNotice(null);
    const previous = turnRef.current;
    if (previous) {
      requestStopTurn(previous);
      if (replyRef.current) {
        const interruptedKey = replyRef.current.key;
        finalizeClipAudio(interruptedKey);
        replyRef.current = null;
        clearPlayback();
        updateTurnStatus(interruptedKey, "stopped");
      }
    }
    const generationId = createGenerationId();
    if (!generationId) {
      setNotice("当前浏览器无法生成消息标识，请刷新页面后重试。");
      if (activeRef.current) setPhase("listening");
      return;
    }
    const assistantKey = `assistant-${generationId}`;
    const userTurn: CallTurn = {
      key: `user-${generationId}`,
      role: "user",
      text: content,
      status: "complete",
      speakerId,
      speakerName,
    };
    setTurns((existing) => [...existing, userTurn]);
    setPhase("thinking");
    if (previous) await waitForTurn(previous);
    if (!activeRef.current) return;
    try {
      let targetSession = sessionRef.current;
      const controller = new AbortController();
      if (!targetSession) {
        const session = await chatApi.createSession(controller.signal);
        targetSession = session.id;
        sessionRef.current = targetSession;
        void queryClient.invalidateQueries({ queryKey: ["sessions"] });
        void navigate(sessionHref(targetSession), { replace: true });
      }
      await queueCallUpdate({ sessionId: targetSession });
      if (!activeRef.current) return;
      // Reserve user then assistant slots before generation starts so the
      // detail sequence is exactly the spoken order, even on interruptions.
      const userClipId = await reserveVoiceCallClip("user", "turn", {
        speakerId,
        speakerName,
      });
      if (userClipId && userWav) void uploadCallClipAudio(userClipId, userWav);
      const assistantClipId = await reserveVoiceCallClip("assistant", "turn");
      if (!activeRef.current) return;
      if (assistantClipId) {
        replyClipIdsRef.current.set(assistantKey, assistantClipId);
        clipAudioRef.current.set(assistantKey, {
          chunks: [],
          total: 0,
          sampleRate: 0,
          uploaded: false,
        });
      }
      replyRef.current = {
        key: assistantKey,
        llmDone: false,
        finalStatus: null,
      };
      const turn: ActiveTurn = {
        generationId,
        sessionId: targetSession,
        controller,
        stopRequested: false,
        settled: false,
        speakerId,
        speakerName,
        done: Promise.resolve(),
      };
      turnRef.current = turn;
      turn.done = runTurn(turn, content, assistantKey);
      void turn.done;
    } catch (error) {
      if (mountedRef.current) {
        if (replyRef.current?.key === assistantKey) replyRef.current = null;
        setNotice(
          error instanceof Error && error.message
            ? error.message
            : "没能开始这轮对话，请再试一次。",
        );
        if (activeRef.current) setPhase("listening");
      }
    }
  }

  async function transcribeUtterance(
    samples: Float32Array,
    timelineStats: VoiceTimelineStats = {},
  ) {
    if (!activeRef.current) return;
    setPhase("transcribing");
    setNotice(null);
    const controller = new AbortController();
    transcribeAbortRef.current = controller;
    try {
      // 每轮提交前统一处理：裁掉过长的头尾预热零值、把被掐成数字零的帧填回极低
      // 电平抖动，再做峰值归一化（-3 dBFS，最多放大 20 dB）。识别和存下来的用户
      // 语音条用的是同一份音频。
      const prepared = prepareCaptureAudio(samples, {
        mic: micOptionsRef.current,
        timeline: timelineStats,
      });
      publishCaptureDiagnostics(prepared.diagnostics);
      const wav = prepared.wav;
      const recording = new Blob([wav], { type: "audio/wav" });
      // gate 交给服务端判断这句话是不是冲她说的：叫了名字、在问她、
      // 接着她的话头才算；别人聊天、电视里的声音都安静丢掉。
      const result = await transcribeWav(recording, controller.signal, {
        gate: true,
      });
      if (!activeRef.current || controller.signal.aborted) return;
      if (result.addressed === false) {
        // 不是在跟她说话：不提示、不提交，麦克风继续听着。
        // 她可能已经被这一声打断了，那也只能认了——打断的即时性比少断一次更重要。
        setPhase("listening");
        return;
      }
      const text = result.text.trim();
      if (!text) {
        setNotice("没有听清，再说一次吧。");
        setPhase("listening");
        return;
      }
      await submitUtterance(
        text,
        recording,
        result.speakerId,
        result.speakerName,
      );
    } catch (error) {
      if (!activeRef.current || controller.signal.aborted) return;
      setNotice(
        error instanceof Error
          ? error.message
          : "本地语音识别失败，请再试一次。",
      );
      setPhase("listening");
    } finally {
      if (transcribeAbortRef.current === controller)
        transcribeAbortRef.current = null;
    }
  }

  // 她正在说话时，只有明显更近、更响的声音才打断：远处电视和旁人聊天够不着这个门限。
  const interruptGateDbRef = useRef(voiceVadConfig.thresholdDb + 10);
  const hotMsRef = useRef(0);

  function handleCapturedFrame(frame: Float32Array, frameIndex?: number) {
    if (!activeRef.current || mutedRef.current) return;
    judgeInterrupt(frame);
    const vad = vadRef.current;
    const timeline = timelineRef.current;
    if (!vad || !timeline) return;
    // 上一段攒下的音频只要回到「聆听」就尽快提交：识别、思考、说话期间的
    // 语音先留在时间轴里，不会被丢掉。
    flushPendingSegment();
    // 每一帧先进连续时间轴；VAD 只报告片段边界，不再决定哪段音频被保留。
    timeline.push(frame, frameIndex);
    const utterance = vad.push(frame);
    if (utterance) queueSegment();
  }

  // judgeInterrupt 决定这一帧要不要掐掉她正在说的话。
  // 判定用的是「比平时说话更响」，而不是「有没有声音」：环境里的电视、旁人对话
  // 通常比凑近说话低十来个 dB，抬高门限就能挡住它们，同时保留「一开口就停」的即时性——
  // 不用等转写、也不用等上下文判断。
  function judgeInterrupt(frame: Float32Array) {
    const phase = phaseRef.current;
    if (phase !== "thinking" && phase !== "speaking") {
      hotMsRef.current = 0;
      return;
    }
    // 她正在出声时，只有浏览器确认开了回声消除才允许打断，
    // 否则外放的她自己会被当成打断者，变成自己掐自己。
    if (phase === "speaking" && !echoCancellationActiveRef.current) {
      hotMsRef.current = 0;
      return;
    }
    if (voicePeakDb(frame) < interruptGateDbRef.current) {
      hotMsRef.current = 0;
      return;
    }
    hotMsRef.current += (frame.length / 16000) * 1000;
    if (hotMsRef.current < 160) return;
    hotMsRef.current = 0;
    interruptPlayback();
  }

  /** VAD 报出一个片段：记下它在时间轴上的区间，未提交的部分会合并成一段连续音频。 */
  function queueSegment() {
    const timeline = timelineRef.current;
    if (!timeline) return;
    const pending = pendingSegmentRef.current;
    pendingSegmentRef.current = {
      start: pending ? pending.start : segmentStartRef.current,
      end: timeline.length,
    };
    flushPendingSegment();
  }

  /** 回到「聆听」才提交；提交的是一整段连续时间轴，段内静音和停顿都在。 */
  function flushPendingSegment() {
    const pending = pendingSegmentRef.current;
    const timeline = timelineRef.current;
    if (!pending || !timeline) return;
    if (!activeRef.current || phaseRef.current !== "listening") return;
    pendingSegmentRef.current = null;
    const audio = timeline.slice(pending.start, pending.end);
    // 丢帧统计要在时间轴被裁掉这一段之前取出来，随音频一起进诊断日志。
    const timelineStats: VoiceTimelineStats = {
      gapCount: timeline.gapCount,
      lostSamples: timeline.lostSamples,
      overflowed: timeline.overflowed,
    };
    // 已提交的部分从时间轴裁掉，长时间通话不会无限增长。
    timeline.discardBefore(pending.end);
    if (audio.length === 0) return;
    void transcribeUtterance(audio, timelineStats);
  }

  async function connectCall(greeting: string, tone = "") {
    if (settingsOnly || activeRef.current) return;
    setNotice(null);
    setTurns([]);
    mutedRef.current = false;
    setMutedState(false);
    setElapsed(0);
    const connectedAt = Date.now();
    setStartedAt(connectedAt);
    connectedAtRef.current = connectedAt;
    activeRef.current = true;
    void queueCallUpdate({ status: "active" });
    setPhase("listening");
    try {
      const stream = await navigator.mediaDevices.getUserMedia({
        // 通话必须开启浏览器 APM：AI 正在外放时，AEC 负责从麦克风参考信号里
        // 消掉扬声器回采；降噪和 AGC 负责让远端语音不被底噪/电平波动触发 VAD。
        // 普通录音仍沿用插件面板的选项，这里只对全双工通话强制开启。
        audio: {
          ...buildCaptureConstraints(micOptionsRef.current),
          echoCancellation: true,
          noiseSuppression: true,
          autoGainControl: true,
        },
      });
      if (!activeRef.current) {
        for (const track of stream.getTracks()) track.stop();
        return;
      }
      streamRef.current = stream;
      const trackSettings = stream.getAudioTracks()[0]?.getSettings();
      echoCancellationActiveRef.current =
        trackSettings?.echoCancellation === true;
      const context = new AudioContext({ sampleRate: 16000 });
      captureContextRef.current = context;
      await context.audioWorklet.addModule("/voice-capture-worklet.js");
      if (!activeRef.current) return;
      await context.resume().catch(() => undefined);
      const source = context.createMediaStreamSource(stream);
      captureSourceRef.current = source;
      const node = new AudioWorkletNode(context, "xder-voice-capture");
      captureNodeRef.current = node;
      // 通话期间每一帧都进连续时间轴，VAD 只用来判断句子边界。
      timelineRef.current = new ContinuousAudioTimeline();
      segmentStartRef.current = 0;
      pendingSegmentRef.current = null;
      node.port.onmessage = (event: MessageEvent<unknown>) => {
        const message = readCaptureMessage(event.data);
        if (message) handleCapturedFrame(message.samples, message.frame);
      };
      const sink = context.createGain();
      sink.gain.value = 0;
      source.connect(node);
      node.connect(sink);
      sink.connect(context.destination);
      const playback = ensurePlaybackContext();
      await playback.resume().catch(() => undefined);
      if (!activeRef.current) return;
      vadRef.current = new EnergyVad(
        {
          // 片段边界用时间轴上的绝对样本偏移回报，提交识别时直接取这一段连续音频。
          onSegmentStart: (startSample) => {
            segmentStartRef.current = startSample;
          },
          // 打断不走 VAD：VAD 的门限问的是「有没有人在说话」，用它切断播放太敏感，
          // 电视和旁人都能命中。打断改由 judgeInterrupt 用更高的门限单独判断。
          onSpeechConfirmed: () => undefined,
        },
        { dispatchSilenceMs: silenceRef.current },
      );
      const opening = toSpeakable(greeting);
      if (opening) {
        const greetingKey = `assistant-opening-${Date.now()}`;
        // Reserve the opening clip before any user turn can be added, then
        // collect the exact PCM actually synthesized for her greeting.
        const greetingClipId = await reserveVoiceCallClip(
          "assistant",
          "greeting",
        );
        if (!activeRef.current) return;
        if (greetingClipId) {
          replyClipIdsRef.current.set(greetingKey, greetingClipId);
          clipAudioRef.current.set(greetingKey, {
            chunks: [],
            total: 0,
            sampleRate: 0,
            uploaded: false,
          });
        }
        replyRef.current = {
          key: greetingKey,
          llmDone: true,
          finalStatus: "complete",
          instruction: tone.trim() || instructionRef.current,
        };
        setTurns([
          {
            key: greetingKey,
            role: "assistant",
            text: "",
            status: "streaming",
          },
        ]);
        setPhase("speaking");
        enqueueSpeech(opening, greetingKey);
      } else {
        setPhase("listening");
      }
    } catch (error) {
      if (!activeRef.current) return;
      activeRef.current = false;
      teardownAudio();
      setStartedAt(null);
      reportCallEnded("missed");
      setPhase("missed");
      setNotice(micErrorMessage(error));
    }
  }

  function toggleMute() {
    if (!activeRef.current) return;
    const next = !mutedRef.current;
    mutedRef.current = next;
    setMutedState(next);
    vadRef.current?.reset();
    // 静音切换时时间轴与 VAD 一起归零，片段偏移才不会错位。
    timelineRef.current?.reset();
    pendingSegmentRef.current = null;
    segmentStartRef.current = 0;
  }

  function interruptByTap() {
    if (!activeRef.current) return;
    if (phaseRef.current !== "speaking" && phaseRef.current !== "thinking")
      return;
    interruptPlayback();
  }

  function cancelOutgoingCall() {
    callRequestAbortRef.current?.abort();
    callRequestAbortRef.current = null;
    stopRingback();
    reportCallEnded("cancelled");
    onClose();
  }

  function hangUp() {
    if (!activeRef.current) return;
    activeRef.current = false;
    transcribeAbortRef.current?.abort();
    transcribeAbortRef.current = null;
    stopCapture();
    finalizeOutstandingClipAudio();
    teardownPlayback();
    const reply = replyRef.current;
    replyRef.current = null;
    if (reply) updateTurnStatus(reply.key, "stopped");
    const turn = turnRef.current;
    if (turn) requestStopTurn(turn);
    reportCallEnded("hangup");
    // The call is a temporary full-screen layer over the chat, not a chat
    // screen of its own. Once the line is down, dismiss it and reveal exactly
    // the page that was underneath (the open chat, or wherever it was opened).
    onClose();
  }

  function changeInstruction(value: string) {
    setInstructionState(value);
    storeValue(voiceInstructionStorageKey, value);
  }

  function changeSeed(value: string) {
    setSeedText(value);
    const parsed = Number.parseInt(value, 10);
    if (Number.isFinite(parsed) && parsed >= 0 && parsed <= 2147483647)
      storeValue(seedStorageKey, String(parsed));
  }

  function changeSilence(value: number) {
    setSilenceMs(value);
    silenceRef.current = value;
    storeValue(silenceStorageKey, String(value));
  }

  function changeSpeed(value: number) {
    if (!isVoiceSpeed(value)) return;
    setSpeed(value);
    speedRef.current = value;
    storeValue(speedStorageKey, String(value));
  }

  async function handleCloneFile(event: ChangeEvent<HTMLInputElement>) {
    const file = event.currentTarget.files?.[0];
    if (!file) return;
    if (file.size > 8 * 1024 * 1024) {
      setNotice(
        "参考音频太大了，请控制在 8MB 以内（建议 5–20 秒清晰人声 WAV）。",
      );
      event.currentTarget.value = "";
      return;
    }
    const bytes = new Uint8Array(await file.arrayBuffer());
    if (
      bytes.length < 12 ||
      String.fromCharCode(...bytes.slice(0, 4)) !== "RIFF" ||
      String.fromCharCode(...bytes.slice(8, 12)) !== "WAVE"
    ) {
      setNotice(
        "请选择 WAV 格式的参考音频（任意采样率；5–20 秒清晰人声，原话要和音频完全一致）。",
      );
      event.currentTarget.value = "";
      return;
    }
    let binary = "";
    const chunk = 0x8000;
    for (let offset = 0; offset < bytes.length; offset += chunk) {
      binary += String.fromCharCode(...bytes.subarray(offset, offset + chunk));
    }
    setCloneBase64(btoa(binary));
    setCloneFileName(file.name);
    setNotice(null);
  }

  async function saveClone() {
    if (!cloneBase64 || !cloneText.trim() || cloneBusy) return;
    setCloneBusy(true);
    setNotice(null);
    try {
      const result = await cloneVoice({
        audioBase64: cloneBase64,
        refText: cloneText.trim(),
      });
      setCloneBase64(null);
      setCloneFileName(null);
      setCloneText("");
      if (cloneInputRef.current) cloneInputRef.current.value = "";
      setNotice(`已保存并固定音色 ${result.voiceId}，下一句开始生效。`);
      setEngineRefresh((value) => value + 1);
    } catch (error) {
      setNotice(
        error instanceof Error ? error.message : "克隆音色失败，请再试一次。",
      );
    } finally {
      setCloneBusy(false);
    }
  }

  function retryEngine() {
    setEngineError(null);
    setEngineChecking(true);
    setEngineRefresh((value) => value + 1);
  }

  const statusText =
    phase === "ringing"
      ? `正在呼叫${companionName}…`
      : phase === "declined"
        ? "对方已拒绝"
        : phase === "missed"
          ? "暂时无法接通"
          : phase === "speaking"
            ? `${companionName}在说话…`
            : phase === "thinking"
              ? `${companionName}在想…`
              : phase === "transcribing"
                ? "正在识别…"
                : muted
                  ? "已静音"
                  : "在听你说…";
  const canInterrupt = phase === "speaking" || phase === "thinking";

  // 复用本窗的拨号、挂断及录音清理流程，不让桌面窗另开一通电话。
  useImperativeHandle(controlRef, (): VoiceCallControl => (action) => {
    if (action === "hangUp") {
      if (phaseRef.current === "ringing") cancelOutgoingCall();
      else if (activeRef.current) hangUp();
      else onClose();
      return true;
    }
    if (!activeRef.current) return false;
    if (action === "mute") {
      toggleMute();
      return true;
    }
    if (phaseRef.current !== "speaking" && phaseRef.current !== "thinking")
      return false;
    interruptByTap();
    return true;
  });

  // turns 只在对应音频开始播放后追加字幕；不能回查上一轮或把用户转写传出去。
  const latest = turns.at(-1);
  const spoken =
    phase === "speaking" && latest?.role === "assistant" && latest.text
      ? latest
      : null;
  useLayoutEffect(() => {
    onCallState?.({
      call: { status: statusText, muted, canMute: startedAt !== null },
      notice: phase === "declined" ? declineReply : notice,
      speech: spoken ? { id: spoken.key, text: spoken.text } : null,
    });
  }, [onCallState, statusText, muted, startedAt, phase, declineReply, notice, spoken]);

  const fixedVoiceId = engine?.defaults.voiceId ?? null;
  const engineProblem =
    engineError ??
    (engine
      ? ([engine.breeze, engine.asr].find(
          (service) => service.state === "missing" || service.state === "error",
        )?.message ?? null)
      : null);

  const portrait = (
    <div className={styles.avatarStage} data-phase={phase}>
      <span className={styles.ring} />
      <span className={styles.ring} />
      <span className={styles.avatarHalo}>
        <WhaleCompanion className={styles.heroAvatar} />
      </span>
      <svg
        className={styles.seaFriends}
        viewBox="-24 0 168 120"
        aria-hidden="true"
        focusable="false"
      >
        <g fill="var(--hub-paper)" stroke="var(--hub-accent)" strokeWidth="1.6">
          <circle cx="-6" cy="44" r="7" />
          <circle cx="6" cy="24" r="3.5" />
        </g>
        <circle cx="-8" cy="42" r="2" fill="var(--hub-line)" />
        <g transform="translate(121 86) rotate(12)">
          <path
            className={styles.starfish}
            d="M-5 -9 Q0 -26 5 -9 Q6 -6 10 -6 Q26 -6 14 4 Q11 6 12 10
               Q16 24 3 15 Q0 13 -3 15 Q-16 24 -12 10 Q-11 6 -14 4
               Q-26 -6 -10 -6 Q-6 -6 -5 -9Z"
            stroke="var(--chat-warning)"
            strokeWidth="2"
          />
          <circle cx="-5" cy="2" r="1.6" />
          <circle cx="5" cy="2" r="1.6" />
          <path
            d="M-2 5Q0 8 2 5"
            fill="none"
            stroke="currentColor"
            strokeWidth="1.5"
          />
          <path
            d="M-9 5h3m12 0h3"
            stroke="var(--chat-error)"
            strokeLinecap="round"
            strokeWidth="2"
          />
        </g>
      </svg>
    </div>
  );

  const identity = (
    <div className={styles.hero}>
      {portrait}
      <div className={styles.identity}>
        <h2 className={styles.name}>{companionName}</h2>
        <p className={styles.status} role="status">
          {statusText}
        </p>
      </div>
    </div>
  );

  return (
    <Modal
      data-companion-ui=""
      opened
      onClose={phase === "ringing" ? cancelOutgoingCall : onClose}
      fullScreen
      padding={0}
      withCloseButton={false}
      closeOnClickOutside={false}
      closeOnEscape={
        phase === "ready" || phase === "ringing" ||
        phase === "declined" || phase === "missed"
      }
      transitionProps={{ duration: reduceMotion ? 0 : 200 }}
      classNames={{
        content: styles.modal,
        body: styles.modalBody,
        header: styles.modalHeader,
      }}
      title={settingsOnly ? "语音设置" : `和${companionName}语音通话`}
    >
      <div className={styles.call}>
        <svg
          className={styles.tide}
          viewBox="0 0 600 100"
          preserveAspectRatio="none"
          aria-hidden="true"
          focusable="false"
        >
          <path d="M0 18Q120 75 270 36T600 32V100H0Z" />
          <path
            d="M0 56Q100 26 282 62T600 45V100H0Z"
            fill="var(--hub-line)"
            opacity="0.48"
          />
        </svg>
        <div className={styles.frame}>
          <div className={styles.header}>
            <span className={styles.eyebrow}>
              <Icon
                name={settingsOnly ? "settings" : "phone"}
                width="18"
                height="18"
              />
              {settingsOnly ? "语音设置" : "语音通话"}
            </span>
            {settingsOnly ||
            (phase !== "ringing" &&
              phase !== "declined" &&
              phase !== "missed") ? (
              <span
                className={styles.timer}
                aria-label={`通话时长 ${formatElapsed(elapsed)}`}
              >
                {formatElapsed(elapsed)}
              </span>
            ) : null}
          </div>
          {phase === "ready" ? (
            <div className={styles.intro}>
              <div className={styles.introInner}>
                {portrait}
                <h2 className={styles.title}>
                  {settingsOnly ? "语音设置" : `和${companionName}语音通话`}
                </h2>
                <p className={styles.lede}>
                  {settingsOnly
                    ? "聊天框底部左侧麦克风用于语音输入；这里调整停顿、语速、语气和固定音色。语音通话在聊天框右下角加号的抽屉里开启。"
                    : "全程本地：Breeze-TTS 负责说话，SenseVoice 负责听，语音不上云。"}
                </p>
                {notice && (
                  <div role="alert" className={styles.alert}>
                    <Icon name="alert" width="18" height="18" />
                    <span>{notice}</span>
                  </div>
                )}
                <div className={styles.engineStatus}>
                  <div className={styles.engineRow}>
                    <span
                      className={styles.engineDot}
                      data-state={engine?.asr.state ?? "stopped"}
                    />
                    <span className={styles.engineName}>
                      本地识别 · SenseVoice
                    </span>
                    <span className={styles.engineState}>
                      {engineStateText[engine?.asr.state ?? "stopped"] ?? "…"}
                    </span>
                  </div>
                  <div className={styles.engineRow}>
                    <span
                      className={styles.engineDot}
                      data-state={engine?.breeze.state ?? "stopped"}
                    />
                    <span className={styles.engineName}>
                      本地声音 · Breeze-TTS
                    </span>
                    <span className={styles.engineState}>
                      {engineStateText[engine?.breeze.state ?? "stopped"] ??
                        "…"}
                    </span>
                  </div>
                  {engineProblem && (
                    <p className={styles.engineMessage} role="alert">
                      {engineProblem}
                    </p>
                  )}
                  {!engineProblem && engineChecking && (
                    <p className={styles.engineMessage}>
                      正在准备本地语音，首次加载模型需要几秒…
                    </p>
                  )}
                  {!engineChecking && engineProblem && (
                    <button
                      type="button"
                      className={styles.alertAction}
                      onClick={retryEngine}
                    >
                      重新检测
                    </button>
                  )}
                </div>
                {!settingsOnly && (
                  <ul className={styles.tips}>
                    <li>
                      建议戴耳机：外放时大肥鱼的声音可能被麦克风当成你在说话。
                    </li>
                    <li>
                      说完停顿约 {(silenceMs / 1000).toFixed(1)}{" "}
                      秒自动收句（可调；停顿补充信息不会马上变成新消息）。
                    </li>
                    <li>
                      说话/思考时你一开口就会停播并取消当前回复，也可点「打断」。
                    </li>
                    <li>
                      通话内容照常写进聊天记录；本地引擎失败时不会改用云端。
                    </li>
                  </ul>
                )}
                <div className={styles.voiceSettings}>
                  <label className={styles.vadSetting}>
                    <span>停顿多久算说完</span>
                    <select
                      aria-label="停顿多久算说完"
                      value={silenceMs}
                      onChange={(event) =>
                        changeSilence(Number(event.currentTarget.value))
                      }
                    >
                      {voiceSilenceOptions.map((option) => (
                        <option key={option} value={option}>
                          {(option / 1000).toFixed(1)} 秒
                        </option>
                      ))}
                    </select>
                  </label>
                  <p className={styles.fieldHint}>
                    默认 1.0
                    秒；稍微停顿补充信息不会马上变成新消息。觉得太灵敏就调长，想更快回复就调短。
                  </p>
                  <label className={styles.vadSetting}>
                    <span>大肥鱼语速</span>
                    <select
                      aria-label="大肥鱼语速"
                      value={speed}
                      onChange={(event) =>
                        changeSpeed(Number(event.currentTarget.value))
                      }
                    >
                      {voiceSpeedOptions.map((option) => (
                        <option key={option} value={option}>
                          {option === 1
                            ? "1.0×（正常）"
                            : `${option.toFixed(1)}×（${option < 1 ? "更慢" : "更快"}）`}
                        </option>
                      ))}
                    </select>
                  </label>
                  <p className={styles.fieldHint}>
                    只改变说话的节奏，不改变音色和音高；范围 0.8×–1.3×，默认
                    1.0× 原速，开始通话时生效。
                  </p>
                  <Textarea
                    label={
                      fixedVoiceId
                        ? `语气描述（音色已固定为 ${fixedVoiceId}，这里只调语气）`
                        : "语气 / 音色描述（尚无固定音色时用来设计音色）"
                    }
                    aria-label="语气描述"
                    value={instruction}
                    onChange={(event) =>
                      changeInstruction(event.currentTarget.value)
                    }
                    autosize
                    minRows={2}
                    maxRows={4}
                    maxLength={1000}
                    disabled={engineChecking}
                    classNames={{ input: styles.voiceInput }}
                  />
                  <TextInput
                    label="固定 seed"
                    aria-label="固定 seed"
                    type="number"
                    value={seedText}
                    onChange={(event) => changeSeed(event.currentTarget.value)}
                    min={0}
                    max={2147483647}
                    disabled={engineChecking}
                    className={styles.seedField}
                  />
                  <details className={styles.cloneBox}>
                    <summary className={styles.cloneSummary}>
                      克隆音色：用参考音频保存为固定 .breeze 音色
                    </summary>
                    <div className={styles.cloneFields}>
                      <p className={styles.fieldHint}>
                        准备 5–20 秒清晰人声
                        WAV，并填写这段音频里说的原话（必须一字不差）。保存会覆盖当前固定音色（
                        {fixedVoiceId ?? "dafeiyu"}），下一句立即生效。
                      </p>
                      <label className={styles.cloneFile}>
                        <span>参考音频（WAV，≤8MB）</span>
                        <input
                          ref={cloneInputRef}
                          type="file"
                          accept=".wav,audio/wav,audio/x-wav"
                          disabled={cloneBusy}
                          onChange={(event) => {
                            void handleCloneFile(event);
                          }}
                        />
                      </label>
                      {cloneFileName && (
                        <p className={styles.cloneFileName}>
                          已选择：{cloneFileName}
                        </p>
                      )}
                      <Textarea
                        label="参考音频里的原话"
                        aria-label="参考音频里的原话"
                        value={cloneText}
                        onChange={(event) =>
                          setCloneText(event.currentTarget.value)
                        }
                        autosize
                        minRows={2}
                        maxRows={4}
                        maxLength={2000}
                        disabled={cloneBusy}
                        classNames={{ input: styles.voiceInput }}
                      />
                      <Button
                        type="button"
                        variant="default"
                        radius="xl"
                        size="sm"
                        onClick={() => {
                          void saveClone();
                        }}
                        disabled={
                          cloneBusy ||
                          !cloneBase64 ||
                          !cloneText.trim() ||
                          !startEnabled
                        }
                      >
                        {cloneBusy ? "正在保存音色…" : "保存克隆音色"}
                      </Button>
                    </div>
                  </details>
                </div>
                <div className={styles.readyActions}>
                  <Button
                    variant="subtle"
                    color="gray"
                    radius="xl"
                    onClick={onClose}
                  >
                    {settingsOnly ? "关闭" : "返回聊天"}
                  </Button>
                </div>
              </div>
            </div>
          ) : phase === "ringing" ||
            phase === "declined" ||
            phase === "missed" ? (
            <div className={styles.live} data-call-state={phase}>
              <div className={styles.callInfo}>
                {identity}
                {phase !== "ringing" && (declineReply || notice) && (
                  <p className={styles.callReply} role="status">
                    {phase === "declined" && declineReply
                      ? `“${declineReply}”`
                      : notice}
                  </p>
                )}
              </div>
              <div className={styles.controls}>
                {phase === "ringing" ? (
                  <Button
                    radius="xl"
                    className={styles.hangup}
                    leftSection={<Icon name="phone" width="18" height="18" />}
                    onClick={cancelOutgoingCall}
                  >
                    取消
                  </Button>
                ) : (
                  <Button radius="xl" className={styles.back} onClick={onClose}>
                    返回聊天
                  </Button>
                )}
              </div>
            </div>
          ) : (
            <div className={styles.live}>
              {identity}
              {notice && (
                <div role="alert" className={styles.alert}>
                  <Icon name="alert" width="18" height="18" />
                  <span>{notice}</span>
                </div>
              )}
              <div
                className={styles.transcript}
                ref={transcriptRef}
                role="log"
                aria-label="通话文字"
              >
                {turns.length === 0 && (
                  <p className={styles.placeholder}>
                    直接开口说话就好，说完稍停一下。
                  </p>
                )}
                {turns.map((turn) => (
                  <p
                    key={turn.key}
                    className={styles.line}
                    data-role={turn.role}
                  >
                    <span className={styles.speaker}>
                      {turn.role === "user"
                        ? turn.speakerName || "你"
                        : companionName}
                    </span>
                    <span className={styles.said}>{turn.text}</span>
                    {turn.status === "stopped" && (
                      <span className={styles.tag}>已打断</span>
                    )}
                    {turn.status === "failed" && (
                      <span className={styles.tag} data-error>
                        未说完
                      </span>
                    )}
                  </p>
                ))}
              </div>
              <div className={styles.controls}>
                <Button
                  variant="default"
                  radius="xl"
                  className={styles.control}
                  aria-pressed={muted}
                  leftSection={
                    <Icon
                      name={muted ? "micOff" : "mic"}
                      width="18"
                      height="18"
                    />
                  }
                  onClick={toggleMute}
                >
                  {muted ? "取消静音" : "静音"}
                </Button>
                <Button
                  variant="default"
                  radius="xl"
                  className={styles.control}
                  disabled={!canInterrupt}
                  leftSection={<Icon name="stop" width="14" height="14" />}
                  onClick={interruptByTap}
                >
                  打断
                </Button>
                <Button
                  radius="xl"
                  className={styles.hangup}
                  leftSection={<Icon name="phone" width="18" height="18" />}
                  onClick={hangUp}
                >
                  挂断
                </Button>
              </div>
            </div>
          )}
        </div>
      </div>
    </Modal>
  );
}
