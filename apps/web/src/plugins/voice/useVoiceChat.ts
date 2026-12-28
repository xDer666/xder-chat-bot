import type { Message } from "@xder/contracts";
import { useEffect, useRef, useState } from "react";
import { chatApi, streamGeneration } from "../../chatApi";
import type { DesktopSpeech } from "../../desktopCompanionChannel";
import { createGenerationId } from "../../useChat";
import {
  fetchVoiceStatus,
  openSpeech,
  prepareVoiceEngine,
  saveMessageAudio,
  transcribeWav,
} from "./voiceApi";
import {
  buildCaptureConstraints,
  ContinuousAudioTimeline,
  defaultVoiceMicOptions,
  EnergyVad,
  encodeWavMono,
  prepareCaptureAudio,
  publishCaptureDiagnostics,
  readCaptureMessage,
  voiceCaptureSampleRate,
  voiceMinSubmitMs,
  voicePeakDb,
  voiceSilenceOptions,
  voiceVadConfig,
  type VoiceMicOptions,
  type VoiceTimelineStats,
} from "./voiceCapture";
import { toSpeakable } from "./voiceText";
import type { VoicePlayback } from "./voicePlayback";
import { VoiceStreamClient } from "./voiceStream";
import {
  defaultVoiceInstruction,
  normalizeVoiceInstruction,
  voiceInstructionStorageKey,
} from "./voiceSettings";
import {
  defaultVoiceSpeed,
  isVoiceSpeed,
  WsolaTimeStretcher,
  type VoiceSpeed,
} from "./voiceTempo";

export type VoicePhase =
  "off" | "starting" | "listening" | "transcribing" | "thinking" | "speaking";

type TurnStatus = Exclude<Message["status"], "streaming">;
// Narrow host contract: the voice plugin owns audio capture/TTS/call state,
// while core chat owns transcripts, navigation and query invalidation. Keeping
// this interface structural breaks the previous hook-to-whole-controller cycle.
interface ChatBridge {
  createSession(): Promise<{ id: string } | null>;
  appendMessages(id: string, messages: Message[]): void;
  hidePluginReplies(ids: readonly string[]): void;
  releasePluginReplies(ids: readonly string[]): void;
  refreshSession(id: string): unknown;
  refreshSessions(): unknown;
  trackPluginGeneration(id: string): void;
}

interface ActiveTurn {
  generationId: string;
  submitToken: number;
  sessionId: string;
  controller: AbortController;
  stopRequested: boolean;
  settled: boolean;
  voiceReply: boolean;
  speakerId?: string;
  speakerName?: string;
  done: Promise<void>;
}

interface ReplyState {
  key: string;
  turn: ActiveTurn;
  llmDone: boolean;
  finalStatus: TurnStatus | null;
  replies: Message[];
  rawSpeech: string;
  sentSpeech: string;
  streamed: boolean;
  replyMode: "text" | "voice" | null;
  instructionApplied: boolean;
  instruction?: string;
  chunks: Float32Array[];
  sampleRate: number | null;
  sampleCount: number;
  audioComplete: boolean;
  finalizing: boolean;
  persisted: boolean;
}

const seedStorageKey = "xder-voice-seed";
const silenceStorageKey = "xder-voice-dispatch-silence-ms";
const speedStorageKey = "xder-voice-speed";
const fallbackSeed = 42;
/** 太短的录音（例如误触）不送识别。 */
const minSubmitSamples = Math.round(
  (voiceMinSubmitMs / 1000) * voiceCaptureSampleRate,
);

function readStored(key: string) {
  try {
    return window.localStorage.getItem(key);
  } catch {
    return null;
  }
}

function readVoiceSettings() {
  const seed = Number.parseInt(readStored(seedStorageKey) ?? "", 10);
  const silence = Number.parseInt(readStored(silenceStorageKey) ?? "", 10);
  const speed = Number.parseFloat(readStored(speedStorageKey) ?? "");
  return {
    instruction: normalizeVoiceInstruction(
      readStored(voiceInstructionStorageKey),
    ),
    seed:
      Number.isFinite(seed) && seed >= 0 && seed <= 2147483647
        ? seed
        : fallbackSeed,
    silenceMs: voiceSilenceOptions.some((option) => option === silence)
      ? silence
      : voiceVadConfig.dispatchSilenceMs,
    speed: isVoiceSpeed(speed) ? (speed as VoiceSpeed) : defaultVoiceSpeed,
  };
}

function micErrorMessage(error: unknown) {
  if (error instanceof DOMException) {
    if (error.name === "NotAllowedError" || error.name === "SecurityError")
      return "浏览器没有麦克风权限，请在地址栏允许后重试。";
    if (error.name === "NotFoundError") return "没有找到可用的麦克风。";
  }
  return error instanceof Error
    ? error.message
    : "无法开始语音发送，请检查麦克风。";
}

function bytesToBase64(buffer: ArrayBuffer) {
  const bytes = new Uint8Array(buffer);
  let binary = "";
  const chunk = 0x8000;
  for (let offset = 0; offset < bytes.length; offset += chunk) {
    binary += String.fromCharCode(...bytes.subarray(offset, offset + chunk));
  }
  return btoa(binary);
}

function assistantText(messages: readonly Message[]) {
  return messages
    .filter((message) => message.role === "assistant")
    .map((message) => message.content)
    .join("\n")
    .trim();
}

function mergeSamples(chunks: readonly Float32Array[], total: number) {
  const merged = new Float32Array(total);
  let offset = 0;
  for (const chunk of chunks) {
    merged.set(chunk, offset);
    offset += chunk.length;
  }
  return merged;
}

export function useVoiceChat(
  sessionId: string | null,
  chat: ChatBridge,
  playback: VoicePlayback,
  micOptions: VoiceMicOptions = defaultVoiceMicOptions,
  desktopAway = false,
) {
  const bridgeRef = useRef(chat);
  bridgeRef.current = chat;
  // 识别期间可在两个窗口间切换，发送时再读取当前模式，不重建录音器。
  const desktopAwayRef = useRef(desktopAway);
  desktopAwayRef.current = desktopAway;
  const sessionRef = useRef(sessionId);
  const [phase, setPhaseState] = useState<VoicePhase>("off");
  const [notice, setNotice] = useState<string | null>(null);
  const [speech, setSpeech] = useState<DesktopSpeech | null>(null);
  const [inputOpen, setInputOpenState] = useState(false);
  const [recording, setRecordingState] = useState(false);

  const phaseRef = useRef<VoicePhase>("off");
  const activeRef = useRef(false);
  const mountedRef = useRef(true);
  const inputOpenRef = useRef(false);
  const recordingRef = useRef(false);
  // 一次录音模式对应一个启动令牌。旧权限弹窗或引擎请求返回时，不能操作下一次采集。
  const setupRef = useRef<AbortController | null>(null);
  const holdRef = useRef<{
    ready: Promise<boolean>;
    released: boolean;
  } | null>(null);
  /** 本次录音的连续时间轴：每一帧都按顺序保存，停止时整段编码。 */
  const timelineRef = useRef<ContinuousAudioTimeline | null>(null);
  /** VAD 只负责判断「有没有人在说」，不参与音频取舍。 */
  const speechDetectedRef = useRef(false);
  const instructionRef = useRef(defaultVoiceInstruction);
  const seedRef = useRef(fallbackSeed);
  const silenceRef = useRef(voiceVadConfig.dispatchSilenceMs);
  const speedRef = useRef<VoiceSpeed>(defaultVoiceSpeed);

  const streamRef = useRef<MediaStream | null>(null);
  const captureContextRef = useRef<AudioContext | null>(null);
  const captureSourceRef = useRef<MediaStreamAudioSourceNode | null>(null);
  const captureNodeRef = useRef<AudioWorkletNode | null>(null);
  const vadRef = useRef<EnergyVad | null>(null);
  const transcribeAbortRef = useRef<AbortController | null>(null);

  // 采集开关跟着插件配置走；用 ref 读，避免 getUserMedia 拿到某次渲染的旧值。
  const micOptionsRef = useRef(micOptions);
  micOptionsRef.current = micOptions;

  const ttsActiveRef = useRef(false);
  const ttsAbortRef = useRef<AbortController | null>(null);
  const audioEpochRef = useRef(0);
  const playbackContextRef = useRef<AudioContext | null>(null);
  const liveSourcesRef = useRef<Set<AudioBufferSourceNode>>(new Set());
  const nextLiveTimeRef = useRef(0);
  const streamTurnActiveRef = useRef(false);
  const streamEpochRef = useRef(0);
  const streamSampleRateRef = useRef(0);
  const streamStretcherRef = useRef<WsolaTimeStretcher | null>(null);
  const speechStreamAvailableRef = useRef(false);
  const replyRef = useRef<ReplyState | null>(null);
  const turnRef = useRef<ActiveTurn | null>(null);
  const finalizeRef = useRef<Promise<void> | null>(null);
  const cancelAutoplayRef = useRef(false);
  const autoPlaybackTokenRef = useRef(0);
  const submitSeqRef = useRef(0);
  const speechStreamRef = useRef<VoiceStreamClient | null>(null);
  if (!speechStreamRef.current) {
    speechStreamRef.current = new VoiceStreamClient({
      onAudio: (samples, sampleRate) => receiveStreamAudio(samples, sampleRate),
      onError: (message) => handleVoiceStreamError(message),
      onUnexpectedClose: () =>
        handleVoiceStreamError("实时语音连接已中断，请重新进入语音模式。"),
    });
  }
  const speechStream = speechStreamRef.current;

  function setPhase(next: VoicePhase) {
    phaseRef.current = next;
    if (mountedRef.current) setPhaseState(next);
  }

  function publishSpeech(reply: ReplyState, text: string, durationMs?: number) {
    if (
      !text ||
      !mountedRef.current ||
      !activeRef.current ||
      reply.turn.sessionId !== sessionRef.current ||
      reply.turn.submitToken !== submitSeqRef.current
    )
      return;
    setSpeech((previous) =>
      previous?.id === reply.key &&
      previous.text === text &&
      previous.durationMs === durationMs
        ? previous
        : { id: reply.key, text, ...(durationMs ? { durationMs } : {}) },
    );
  }

  function setInputOpen(next: boolean) {
    inputOpenRef.current = next;
    if (mountedRef.current) setInputOpenState(next);
  }

  function setRecording(next: boolean) {
    recordingRef.current = next;
    if (mountedRef.current) setRecordingState(next);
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
    vadRef.current?.reset();
    vadRef.current = null;
    // 时间轴随麦克风一起结束；需要整段音频的调用方在关麦前先拿到引用。
    timelineRef.current = null;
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

  function stopLivePlayback() {
    for (const source of liveSourcesRef.current) {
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
    liveSourcesRef.current.clear();
    nextLiveTimeRef.current = 0;
  }

  function scheduleLiveAudio(
    samples: Float32Array,
    sampleRate: number,
    replyKey: string,
    epoch: number,
  ) {
    const reply = replyRef.current;
    if (
      !streamTurnActiveRef.current ||
      !activeRef.current ||
      epoch !== audioEpochRef.current ||
      reply?.key !== replyKey ||
      samples.length === 0
    )
      return;
    const context = ensurePlaybackContext();
    if (context.state === "closed") return;
    const buffer = context.createBuffer(1, samples.length, sampleRate);
    buffer.getChannelData(0).set(samples);
    const source = context.createBufferSource();
    source.buffer = buffer;
    source.connect(context.destination);
    const when = Math.max(nextLiveTimeRef.current, context.currentTime + 0.06);
    nextLiveTimeRef.current = when + buffer.duration;
    liveSourcesRef.current.add(source);
    source.onended = () => {
      if (!liveSourcesRef.current.delete(source)) return;
      try {
        source.disconnect();
      } catch {
        // Already disconnected.
      }
      maybeSettlePlayback();
    };
    try {
      source.start(when);
    } catch {
      liveSourcesRef.current.delete(source);
      return;
    }
    if (phaseRef.current === "thinking") {
      setPhase("speaking");
      publishSpeech(reply, reply.sentSpeech);
    }
  }

  function receiveStreamAudio(samples: Float32Array, sampleRate: number) {
    const reply = replyRef.current;
    if (
      !streamTurnActiveRef.current ||
      !activeRef.current ||
      !reply?.streamed ||
      streamEpochRef.current !== audioEpochRef.current
    )
      return;
    if (streamSampleRateRef.current === 0) {
      streamSampleRateRef.current = sampleRate;
      streamStretcherRef.current =
        speedRef.current === 1
          ? null
          : new WsolaTimeStretcher(speedRef.current, sampleRate);
    }
    if (streamSampleRateRef.current !== sampleRate) return;
    const stretcher = streamStretcherRef.current;
    const stretched = stretcher ? stretcher.push(samples) : samples;
    if (stretched.length === 0) return;
    recordReplyAudio(reply.key, stretched, sampleRate, streamEpochRef.current);
    scheduleLiveAudio(stretched, sampleRate, reply.key, streamEpochRef.current);
  }

  function settleStreamTurn(reply: ReplyState) {
    if (
      !streamTurnActiveRef.current ||
      replyRef.current?.key !== reply.key ||
      streamEpochRef.current !== audioEpochRef.current
    )
      return;
    const sampleRate = streamSampleRateRef.current;
    const stretcher = streamStretcherRef.current;
    streamStretcherRef.current = null;
    if (stretcher && sampleRate > 0) {
      const tail = stretcher.flush();
      if (tail.length > 0) {
        recordReplyAudio(reply.key, tail, sampleRate, streamEpochRef.current);
        scheduleLiveAudio(tail, sampleRate, reply.key, streamEpochRef.current);
      }
    }
    streamTurnActiveRef.current = false;
    ttsActiveRef.current = false;
    maybeSettlePlayback();
  }

  function handleVoiceStreamError(message: string) {
    speechStreamAvailableRef.current = false;
    speechStream.close();
    const reply = replyRef.current;
    // 桌宠的连接与识别并行。若这轮已走整段合成，迟到的连接错误不能结束它。
    if (holdRef.current && !reply?.streamed) return;
    if (reply?.streamed) {
      reply.streamed = false;
      streamTurnActiveRef.current = false;
      ttsActiveRef.current = false;
      streamStretcherRef.current = null;
      stopLivePlayback();
    }
    if (mountedRef.current && activeRef.current) setNotice(message);
    if (reply && reply.llmDone && replyRef.current === reply) {
      replyRef.current = null;
      abandonReply(reply);
    }
  }

  async function connectVoiceStream(signal: AbortSignal) {
    try {
      await speechStream.connect(instructionRef.current, seedRef.current);
      if (!signal.aborted) speechStreamAvailableRef.current = true;
    } catch {
      if (!signal.aborted) speechStreamAvailableRef.current = false;
    }
  }

  function pumpStreamSpeech(reply: ReplyState) {
    if (!reply.streamed || !streamTurnActiveRef.current) return;
    if (!reply.instructionApplied) {
      reply.instruction = reply.instruction || instructionRef.current;
      speechStream.setInstruction(reply.instruction);
      reply.instructionApplied = true;
    }
    const speech = toSpeakable(reply.rawSpeech);
    if (!speech.startsWith(reply.sentSpeech)) return;
    const suffix = speech.slice(reply.sentSpeech.length);
    if (!suffix) return;
    speechStream.sendText(suffix);
    reply.sentSpeech = speech;
    if (phaseRef.current === "speaking") publishSpeech(reply, speech);
  }

  function applyTurnInstruction(reply: ReplyState, tone: string) {
    reply.instruction = tone || instructionRef.current;
    if (!reply.streamed || !streamTurnActiveRef.current) return;
    if (!reply.instructionApplied) {
      // instruction_set travels before any text on the same persistent WS.
      speechStream.setInstruction(reply.instruction);
      reply.instructionApplied = true;
    }
    pumpStreamSpeech(reply);
  }

  function cancelSpeechGeneration() {
    audioEpochRef.current += 1;
    const abort = ttsAbortRef.current;
    ttsAbortRef.current = null;
    if (abort) abort.abort();
    ttsActiveRef.current = false;
    streamStretcherRef.current = null;
    stopLivePlayback();
    if (streamTurnActiveRef.current) {
      streamTurnActiveRef.current = false;
      speechStream.cancelTurn();
    }
  }

  function teardownPlayback() {
    setupRef.current?.abort();
    setupRef.current = null;
    holdRef.current = null;
    cancelSpeechGeneration();
    autoPlaybackTokenRef.current += 1;
    speechStreamAvailableRef.current = false;
    speechStream.close();
    const context = playbackContextRef.current;
    playbackContextRef.current = null;
    if (context) void context.close().catch(() => undefined);
  }

  function commitReply(reply: ReplyState, messages: readonly Message[]) {
    if (reply.persisted) return;
    reply.persisted = true;
    if (messages.length > 0)
      bridgeRef.current.appendMessages(reply.turn.sessionId, [...messages]);
    void bridgeRef.current.refreshSession(reply.turn.sessionId);
    void bridgeRef.current.refreshSessions();
  }

  function abandonReply(reply: ReplyState) {
    // If the LLM is still winding down, runTurn finally finalizes this reply.
    if (reply.persisted || reply.finalizing || !reply.llmDone) return;
    startFinalize(reply);
  }

  async function finalizeReply(reply: ReplyState) {
    if (reply.persisted || reply.finalizing) return;
    reply.finalizing = true;
    cancelAutoplayRef.current = false;
    // Keep a later utterance from treating this upload as an active reply.
    if (replyRef.current === reply) replyRef.current = null;
    let messages: Message[] = reply.replies;
    const primary = messages[0];
    let completedSamples: Float32Array | null = null;
    let completedSampleRate: number | null = null;
    let audioSaved = false;
    if (
      reply.turn.voiceReply &&
      reply.audioComplete &&
      primary &&
      reply.sampleRate !== null &&
      reply.sampleCount > 0
    ) {
      completedSamples = mergeSamples(reply.chunks, reply.sampleCount);
      completedSampleRate = reply.sampleRate;
      try {
        const wav = encodeWavMono(completedSamples, reply.sampleRate);
        const audio = await saveMessageAudio(
          primary.id,
          new Blob([wav], { type: "audio/wav" }),
        );
        messages = messages.map((message, index) =>
          index === 0 ? { ...message, audio } : message,
        );
        audioSaved = Boolean(messages[0]?.audio);
      } catch (error) {
        if (mountedRef.current && activeRef.current)
          setNotice(
            error instanceof Error
              ? `语音已生成，但保存语音条失败：${error.message}`
              : "语音已生成，但保存语音条失败。",
          );
      }
    }
    reply.replies = messages;
    commitReply(reply, messages);
    // Reveal only after the audio-bearing message (or the final text fallback)
    // is in the cache. Until here, session polling must not expose raw text.
    bridgeRef.current.releasePluginReplies([
      reply.turn.generationId,
      ...reply.replies.map((message) => message.id),
    ]);
    if (reply.turn.submitToken !== submitSeqRef.current) return;
    if (cancelAutoplayRef.current) return;
    // 整段合成在落库后才播放；纯文字降级也只取本轮助手交付的内容。
    if (!reply.streamed && reply.finalStatus === "complete") {
      const text = assistantText(messages);
      publishSpeech(
        reply,
        audioSaved
          ? toSpeakable(reply.rawSpeech.trim() || text)
          : text || reply.rawSpeech.trim(),
        audioSaved ? messages[0]?.audio?.durationMs : undefined,
      );
    }
    if (
      completedSamples &&
      completedSampleRate !== null &&
      audioSaved &&
      !reply.streamed &&
      startCompletedPlayback(
        messages[0]!.id,
        messages[0]!.audio!.id,
        messages[0]!.audio!.durationMs,
      )
    )
      return;
    finishAfterReply();
  }

  function startFinalize(reply: ReplyState) {
    const job = finalizeReply(reply).catch((error) => {
      if (mountedRef.current && activeRef.current)
        setNotice(
          error instanceof Error
            ? `保存语音消息失败：${error.message}`
            : "保存语音消息失败。",
        );
      if (holdRef.current?.released && reply.turn.submitToken === submitSeqRef.current)
        finishAfterReply();
    });
    finalizeRef.current = job;
    void job.then(() => {
      if (finalizeRef.current === job) finalizeRef.current = null;
    });
  }

  function maybeSettlePlayback() {
    if (!activeRef.current) return;
    const reply = replyRef.current;
    const livePlaybackBusy =
      reply?.streamed === true && liveSourcesRef.current.size > 0;
    const ttsIdle = !ttsActiveRef.current && !livePlaybackBusy;
    if (reply && reply.llmDone && reply.finalStatus === "complete" && ttsIdle)
      reply.audioComplete = true;
    if (!ttsIdle) return;
    if (finalizeRef.current) return;
    if (!reply) return;
    if (!reply.llmDone || reply.finalStatus === null) {
      return;
    }
    startFinalize(reply);
  }

  function recordReplyAudio(
    replyKey: string,
    samples: Float32Array,
    sampleRate: number,
    epoch: number,
  ) {
    const reply = replyRef.current;
    if (
      !activeRef.current ||
      epoch !== audioEpochRef.current ||
      !reply ||
      reply.key !== replyKey ||
      !reply.turn.voiceReply
    )
      return;
    if (reply.sampleRate === null) reply.sampleRate = sampleRate;
    if (reply.sampleRate !== sampleRate) return;
    reply.chunks.push(samples.slice());
    reply.sampleCount += samples.length;
  }

  function finishAfterReply() {
    if (!mountedRef.current || !activeRef.current) return;
    if (inputOpenRef.current) {
      setPhase("listening");
      return;
    }
    activeRef.current = false;
    teardownPlayback();
    setPhase("off");
  }

  /** Autoplay is just the voice bubble's own play action, after its WAV is committed. */
  function startCompletedPlayback(
    messageId: string,
    audioId: string,
    durationMs: number,
  ) {
    if (!activeRef.current || !mountedRef.current) return false;
    const token = ++autoPlaybackTokenRef.current;
    if (mountedRef.current) setPhase("speaking");
    void playback
      .playFromStart({ messageId, audioId, durationMs })
      .then((outcome) => {
        if (autoPlaybackTokenRef.current !== token) return;
        autoPlaybackTokenRef.current += 1;
        if (!activeRef.current || !mountedRef.current) return;
        if (outcome === "failed")
          setNotice("语音没有自动播放，点按语音条可以重试。");
        if (phaseRef.current === "speaking") finishAfterReply();
      });
    return true;
  }

  async function synthesizeReplySpeech(text: string, replyKey: string) {
    const reply = replyRef.current;
    if (
      ttsActiveRef.current ||
      !activeRef.current ||
      !reply ||
      reply.key !== replyKey
    )
      return;
    const epoch = audioEpochRef.current;
    ttsActiveRef.current = true;
    const controller = new AbortController();
    ttsAbortRef.current = controller;
    try {
      const settings = readVoiceSettings();
      const response = await openSpeech({
        text,
        instruction:
          reply.instruction || instructionRef.current || settings.instruction,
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
        if (stretched.length > 0) {
          recordReplyAudio(replyKey, stretched, response.sampleRate, epoch);
        }
      }
      if (epoch !== audioEpochRef.current) return;
      if (stretcher) {
        const tail = stretcher.flush();
        if (tail.length > 0) {
          recordReplyAudio(replyKey, tail, response.sampleRate, epoch);
        }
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
      cancelSpeechGeneration();
      replyRef.current = null;
      if (reply) abandonReply(reply);
      const turn = reply?.turn ?? turnRef.current;
      if (turn) requestStopTurn(turn);
      if (activeRef.current) {
        if (inputOpenRef.current) setPhase("listening");
        else {
          activeRef.current = false;
          teardownPlayback();
          setPhase("off");
        }
      }
      return;
    } finally {
      if (ttsAbortRef.current === controller) ttsAbortRef.current = null;
      if (epoch === audioEpochRef.current) {
        ttsActiveRef.current = false;
        maybeSettlePlayback();
      }
    }
  }

  function interruptPlayback() {
    if (!activeRef.current) return;
    submitSeqRef.current += 1;
    autoPlaybackTokenRef.current += 1;
    playback.stop();
    const reply = replyRef.current;
    const turn = turnRef.current;
    const busy =
      reply !== null ||
      turn !== null ||
      phaseRef.current === "speaking" ||
      ttsActiveRef.current ||
      finalizeRef.current !== null;
    if (busy) {
      cancelAutoplayRef.current = true;
      cancelSpeechGeneration();
      replyRef.current = null;
      if (reply) abandonReply(reply);
      if (turn) requestStopTurn(turn);
    }
    if (mountedRef.current) {
      if (inputOpenRef.current) setPhase("listening");
      else {
        activeRef.current = false;
        teardownPlayback();
        setPhase("off");
      }
    }
  }

  /** Tapping the capsule while she is generating or speaking interrupts her and starts a new take. */
  function bargeIn() {
    if (!activeRef.current || !inputOpenRef.current) return;
    if (phaseRef.current !== "thinking" && phaseRef.current !== "speaking")
      return;
    interruptPlayback();
    setPhase("listening");
    startRecording();
  }

  /** Starts one tap-to-talk recording. Pauses do not end it; the next tap does. */
  async function startRecording() {
    const signal = setupRef.current?.signal;
    if (
      !signal ||
      !activeRef.current ||
      !inputOpenRef.current ||
      phaseRef.current !== "listening" ||
      recordingRef.current
    )
      return;
    setNotice(null);
    setPhase("starting");
    await openMicrophone(signal);
  }

  async function openMicrophone(signal: AbortSignal) {
    try {
      if (!holdRef.current) {
        playback.stop();
        playback.unlock();
        ensurePlaybackContext();
      }
      await startCapture(signal);
      if (signal.aborted) return;
      if (holdRef.current && !desktopAwayRef.current) {
        cancelHold();
        return;
      }
      speechDetectedRef.current = false;
      vadRef.current?.reset();
      setRecording(true);
      setPhase("listening");
    } catch (error) {
      if (signal.aborted) return;
      if (holdRef.current) {
        discardInput(micErrorMessage(error));
        return;
      }
      stopCapture();
      if (mountedRef.current) {
        setNotice(micErrorMessage(error));
        setPhase("listening");
      }
    }
  }

  /** 两种录音共用关麦、静音判断和连续时间轴，只在桌宠模式提示短按。 */
  function takeRecording() {
    if (!recordingRef.current) return "麦克风还没准备好，请按住稍久一点。";
    setRecording(false);
    // 先关麦再取时间轴：此刻不会再有新帧进来，这一整段就是全部录音。
    const timeline = timelineRef.current;
    const voiced = speechDetectedRef.current;
    speechDetectedRef.current = false;
    // Only the time between the start and stop taps holds the microphone.
    stopCapture();
    // 连续时间轴里是从开麦到关麦的每一帧：中间静音、停顿、接缝全都保留，
    // 不需要（也不会）再用 VAD 切片拼接。
    const samples = timeline ? timeline.merge() : new Float32Array(0);
    if (samples.length < minSubmitSamples) return "录音太短，请按住说话，松开发送。";
    // 整段没人说话就不送识别；但短促的一声（VAD 还没攒够确认时长）只要过了
    // 阈值也照送，避免「嗯」「好」这类短句被整段丢弃。
    if (!voiced && voicePeakDb(samples) <= voiceVadConfig.thresholdDb)
      return "没有听清，再说一次吧。";
    // 丢帧统计记在时间轴对象上，这里连同音频一起交给诊断，别只报「一卡一卡」。
    const timelineStats: VoiceTimelineStats = {
      gapCount: timeline?.gapCount ?? 0,
      lostSamples: timeline?.lostSamples ?? 0,
      overflowed: timeline?.overflowed ?? false,
    };
    return { samples, timelineStats };
  }

  /** The second tap ends input and submits the whole recording for a normal reply. */
  function finishRecording() {
    if (holdRef.current || !activeRef.current || !recordingRef.current) return;
    const take = takeRecording();
    if (typeof take !== "string")
      void transcribeUtterance(take.samples, take.timelineStats);
  }

  function discardInput(message: string | null) {
    activeRef.current = false;
    setInputOpen(false);
    setRecording(false);
    stopCapture();
    teardownPlayback();
    setPhase("off");
    if (mountedRef.current) setNotice(message);
  }

  // 桌宠按住即开麦，和模型预热并行；不进入主窗连续语音输入模式。
  function startHold() {
    if (!desktopAwayRef.current || activeRef.current || phaseRef.current !== "off")
      return false;
    const signal = beginVoiceSession(true);
    const ready = prepareVoice(signal, true).catch((error) => {
      if (!signal.aborted) discardInput(micErrorMessage(error));
      return false;
    });
    holdRef.current = { ready, released: false };
    void openMicrophone(signal);
    return true;
  }

  function cancelHold() {
    if (!holdRef.current || holdRef.current.released) return false;
    discardInput(null);
    return true;
  }

  function endHold() {
    const hold = holdRef.current;
    if (!hold || hold.released) return false;
    if (!desktopAwayRef.current) return cancelHold();
    // 松手同步关麦，绝不等引擎就绪后再补录。只允许本次松手消费一次音频。
    const take = takeRecording();
    if (typeof take === "string") {
      discardInput(take);
      return true;
    }
    hold.released = true;
    setPhase("transcribing");
    void hold.ready.then((ready) => {
      if (ready && holdRef.current === hold)
        void transcribeUtterance(take.samples, take.timelineStats);
    });
    return true;
  }

  function prepareCall() {
    if (
      activeRef.current &&
      (!inputOpenRef.current || recordingRef.current || phaseRef.current !== "listening")
    )
      return false;
    stopVoiceMode();
    return true;
  }

  function stopVoiceMode() {
    if (cancelHold()) return;
    if (!activeRef.current && phaseRef.current === "off") return;
    setInputOpen(false);
    // Ending voice input only closes the microphone. A reply that is already
    // being generated, spoken or saved continues to completion.
    if (recordingRef.current) finishRecording();
    stopCapture();
    if (phaseRef.current === "transcribing") {
      // Let the final utterance finish recognition; it is sent automatically
      // because the input has been closed while waiting for the text.
      return;
    }
    const replyBusy =
      replyRef.current !== null ||
      turnRef.current !== null ||
      ttsActiveRef.current ||
      phaseRef.current === "speaking" ||
      finalizeRef.current !== null;
    if (replyBusy) return;
    activeRef.current = false;
    teardownPlayback();
    setPhase("off");
  }

  async function waitForReadyEngine(signal: AbortSignal) {
    let status = await fetchVoiceStatus(signal);
    let retriedPrepare = false;
    if (
      [status.breeze, status.asr].some((service) =>
        ["stopped", "error"].includes(service.state),
      )
    ) {
      status = await prepareVoiceEngine(signal);
      retriedPrepare = true;
    }
    for (;;) {
      if (signal.aborted) return undefined;
      const problem = [status.breeze, status.asr].find(
        (service) => service.state === "missing" || service.state === "error",
      );
      // /voice/prepare answers with the snapshot from before the background
      // retry it kicked off, so give a just-retried error one poll to clear.
      if (problem && !(retriedPrepare && problem.state === "error"))
        throw new Error(
          problem.message ?? "本地语音引擎不可用，请先检查语音模型。",
        );
      const pending =
        retriedPrepare ||
        ["stopped", "starting", "loading"].includes(status.breeze.state) ||
        ["stopped", "starting", "loading"].includes(status.asr.state);
      if (!pending) return status;
      retriedPrepare = false;
      await new Promise<void>((resolve) => {
        window.setTimeout(resolve, 700);
      });
      if (signal.aborted) return undefined;
      status = await fetchVoiceStatus(signal);
    }
  }

  async function startCapture(signal: AbortSignal) {
    // 采集约束默认不带任何 WebRTC 处理（降噪 / 回声消除都关）：
    // APM 的降噪会把判定为噪声的 10 ms 帧整帧置成数字零，录音里就出现一卡一卡
    // 的空洞，识别也被切碎；SenseVoice 对底噪鲁棒，裸音频更利于识别。
    // 两项都能在 voice 插件面板里打开（外放时值得开回声消除）。
    const stream = await navigator.mediaDevices.getUserMedia({
      audio: buildCaptureConstraints(micOptionsRef.current),
    });
    if (signal.aborted) {
      for (const track of stream.getTracks()) track.stop();
      return;
    }
    streamRef.current = stream;
    const context = new AudioContext({ sampleRate: 16000 });
    captureContextRef.current = context;
    await context.audioWorklet.addModule("/voice-capture-worklet.js");
    if (signal.aborted) return;
    await context.resume().catch(() => undefined);
    if (signal.aborted) return;
    const source = context.createMediaStreamSource(stream);
    captureSourceRef.current = source;
    const node = new AudioWorkletNode(context, "xder-voice-capture");
    captureNodeRef.current = node;
    // 麦克风一打开就开始记录：从 startCapture 返回到真正进入 listening 之间
    // 的那几百毫秒也留在时间轴最前面，这就是按键后的 pre-roll。
    timelineRef.current = new ContinuousAudioTimeline();
    node.port.onmessage = (event: MessageEvent<unknown>) => {
      const message = readCaptureMessage(event.data);
      if (message) handleCapturedFrame(message.samples, message.frame);
    };
    const sink = context.createGain();
    sink.gain.value = 0;
    source.connect(node);
    node.connect(sink);
    sink.connect(context.destination);
    // Pausing only ends the current input segment. Replies are interrupted
    // exclusively by the explicit "打断" button, never by VAD.
    vadRef.current = new EnergyVad(
      {
        // VAD 仍然全程运行，但只负责判断「有没有人在说」；音频一律由时间轴提供。
        onSpeechConfirmed: () => {
          speechDetectedRef.current = true;
        },
      },
      { dispatchSilenceMs: silenceRef.current },
    );
  }

  function beginVoiceSession(singleTake: boolean) {
    const setup = new AbortController();
    setupRef.current = setup;
    activeRef.current = true;
    setNotice(null);
    setInputOpen(!singleTake);
    setPhase("starting");
    return setup.signal;
  }

  async function prepareVoice(signal: AbortSignal, singleTake: boolean) {
    if (singleTake) playback.stop();
    playback.unlock();
    ensurePlaybackContext();
    const settings = readVoiceSettings();
    instructionRef.current = settings.instruction;
    seedRef.current = settings.seed;
    silenceRef.current = settings.silenceMs;
    speedRef.current = settings.speed;
    const engine = await waitForReadyEngine(signal);
    if (!engine || signal.aborted) return false;
    // 按住录音时让流式连接与识别并行；连接未就绪仍可回退整段合成。
    const connected = connectVoiceStream(signal);
    if (!singleTake) await connected;
    return !signal.aborted;
  }

  async function startVoice() {
    if (activeRef.current || phaseRef.current !== "off") return;
    const signal = beginVoiceSession(false);
    try {
      if ((await prepareVoice(signal, false)) && !signal.aborted)
        setPhase("listening");
    } catch (error) {
      if (!signal.aborted) discardInput(micErrorMessage(error));
    }
  }

  function interrupt() {
    if (phaseRef.current === "thinking" || phaseRef.current === "speaking")
      interruptPlayback();
  }

  async function runTurn(
    turn: ActiveTurn,
    content: string,
    audioBase64: string,
  ) {
    let status: TurnStatus = "complete";
    const streamed =
      turn.voiceReply &&
      speechStreamAvailableRef.current &&
      speechStream.connected;
    if (streamed) {
      streamTurnActiveRef.current = true;
      streamEpochRef.current = audioEpochRef.current;
      streamSampleRateRef.current = 0;
      streamStretcherRef.current = null;
      ttsActiveRef.current = true;
    }
    const reply: ReplyState = {
      key: `assistant-${turn.generationId}`,
      turn,
      llmDone: false,
      finalStatus: null,
      replies: [],
      rawSpeech: "",
      sentSpeech: "",
      streamed,
      replyMode: null,
      instructionApplied: false,
      chunks: [],
      sampleRate: null,
      sampleCount: 0,
      audioComplete: false,
      finalizing: false,
      persisted: false,
    };
    replyRef.current = reply;
    try {
      const replies = await streamGeneration({
        sessionId: turn.sessionId,
        generationId: turn.generationId,
        content,
        messageType: turn.voiceReply ? "voice_message" : "text",
        ...(desktopAwayRef.current || holdRef.current?.released
          ? { voiceReply: true }
          : {}),
        audioBase64,
        speakerId: turn.speakerId,
        speakerName: turn.speakerName,
        signal: turn.controller.signal,
        onEvent(event) {
          if (!mountedRef.current) return;
          if (event.type === "start") {
            bridgeRef.current.appendMessages(turn.sessionId, [event.user]);
            void bridgeRef.current.refreshSessions();
            if (activeRef.current) setPhase("thinking");
            return;
          }
          if (event.type === "replyMode") {
            if (replyRef.current?.key === reply.key) {
              reply.replyMode = event.mode;
              if (event.mode === "text" && reply.streamed) {
                reply.streamed = false;
                reply.sentSpeech = "";
                streamTurnActiveRef.current = false;
                ttsActiveRef.current = false;
                streamStretcherRef.current = null;
                streamSampleRateRef.current = 0;
                speechStream.cancelTurn();
              }
            }
            return;
          }
          if (event.type === "tone") {
            if (
              replyRef.current?.key === reply.key &&
              reply.replyMode !== "text"
            )
              applyTurnInstruction(reply, event.instruction);
            return;
          }
          if (event.type !== "delta" || !turn.voiceReply) return;
          if (turn.stopRequested || replyRef.current?.key !== reply.key) return;
          reply.rawSpeech += event.text;
          if (reply.replyMode === "text")
            publishSpeech(reply, reply.rawSpeech.trim());
          else pumpStreamSpeech(reply);
        },
      });
      reply.replies = replies;
      // Server persistence is text-first. Keep every assistant part hidden
      // while streaming speech/final WAV is still being delivered.
      bridgeRef.current.hidePluginReplies(
        replies
          .filter((message) => message.role === "assistant")
          .map((message) => message.id),
      );
      const final = replies.at(-1);
      if (!final) throw new Error("回复流缺少最终状态。");
      if (turn.stopRequested) status = "stopped";
      else if (final.status === "failed") status = "failed";
      else if (final.status === "stopped") status = "stopped";
      if (
        status !== "complete" &&
        turn.voiceReply &&
        streamTurnActiveRef.current
      ) {
        cancelSpeechGeneration();
      } else if (status === "complete" && replyRef.current?.key === reply.key) {
        if (reply.replyMode !== "text") {
          const speech = toSpeakable(
            reply.rawSpeech.trim() || assistantText(replies),
          );
          if (reply.streamed && streamTurnActiveRef.current) {
            if (!speech) {
              streamTurnActiveRef.current = false;
              ttsActiveRef.current = false;
              speechStream.cancelTurn();
              maybeSettlePlayback();
            } else {
              const remainder = speech.startsWith(reply.sentSpeech)
                ? speech.slice(reply.sentSpeech.length)
                : "";
              reply.sentSpeech = speech;
              if (phaseRef.current === "speaking") publishSpeech(reply, speech);
              void speechStream
                .endTurn(remainder)
                .then(() => settleStreamTurn(reply));
            }
          } else if (speech) {
            void synthesizeReplySpeech(speech, reply.key);
          }
        }
      }
    } catch (error) {
      if (turn.stopRequested || turn.controller.signal.aborted)
        status = "stopped";
      else {
        status = "failed";
        if (mountedRef.current && activeRef.current)
          setNotice(
            error instanceof Error
              ? `回复没有说完：${error.message}`
              : "回复没有说完，请再试一次。",
          );
      }
    } finally {
      if (status !== "complete" && streamTurnActiveRef.current) {
        cancelSpeechGeneration();
      }
      turn.settled = true;
      if (turnRef.current === turn) turnRef.current = null;
      reply.llmDone = true;
      reply.finalStatus = status;
      if (replyRef.current === reply) {
        if (status === "failed" && mountedRef.current && activeRef.current)
          setNotice((previous) => previous ?? "回复没有说完，请再试一次。");
        maybeSettlePlayback();
      } else {
        // An explicit interruption detached this reply. Finalize it; only a
        // complete audio turn gets a voice bar, otherwise keep its status/text.
        startFinalize(reply);
      }
    }
  }

  async function submitUtterance(
    rawText: string,
    wav: ArrayBuffer,
    speakerId?: string,
    speakerName?: string,
  ) {
    if (!activeRef.current) return;
    const content = rawText.trim();
    if (!content) return;
    const submitToken = ++submitSeqRef.current;
    setNotice(null);
    const previous = turnRef.current;
    if (previous) requestStopTurn(previous);
    // The LLM may already be done while its TTS is still playing; turnRef is
    // null then, so playback cleanup cannot depend on an active generation.
    if (replyRef.current) {
      const interrupted = replyRef.current;
      replyRef.current = null;
      cancelSpeechGeneration();
      abandonReply(interrupted);
    }
    const generationId = createGenerationId();
    if (!generationId) {
      setNotice("当前浏览器无法生成消息标识，请刷新页面后重试。");
      if (inputOpenRef.current) setPhase("listening");
      else if (activeRef.current) {
        activeRef.current = false;
        teardownPlayback();
        setPhase("off");
      }
      return;
    }
    if (mountedRef.current) setPhase("thinking");
    if (previous) await waitForTurn(previous);
    if (finalizeRef.current) await finalizeRef.current;
    if (!activeRef.current || submitToken !== submitSeqRef.current) return;
    try {
      let targetSession = sessionRef.current;
      if (!targetSession) {
        const created = await bridgeRef.current.createSession();
        if (!created) throw new Error("无法创建会话，请稍后再试。");
        targetSession = created.id;
        sessionRef.current = targetSession;
        if (!activeRef.current || submitToken !== submitSeqRef.current) return;
      }
      if (submitToken !== submitSeqRef.current) return;
      const turn: ActiveTurn = {
        generationId,
        sessionId: targetSession,
        controller: new AbortController(),
        stopRequested: false,
        settled: false,
        voiceReply: true,
        submitToken,
        speakerId,
        speakerName,
        done: Promise.resolve(),
      };
      bridgeRef.current.trackPluginGeneration(generationId);
      turnRef.current = turn;
      turn.done = runTurn(turn, content, bytesToBase64(wav));
      void turn.done;
    } catch (error) {
      if (submitToken !== submitSeqRef.current) return;
      if (mountedRef.current) {
        setNotice(
          error instanceof Error
            ? error.message
            : "没能开始这轮语音对话，请再试一次。",
        );
        if (inputOpenRef.current) setPhase("listening");
        else if (activeRef.current) {
          activeRef.current = false;
          teardownPlayback();
          setPhase("off");
        }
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
      // 编码前统一处理：裁掉过长的头尾预热零值、把中间被掐成数字零的帧填回极低
      // 电平抖动，再沿用原来的峰值归一化（-3 dBFS，最多放大 20 dB）。识别和存下来
      // 的语音条用的是同一份音频，两端听到的电平一致。
      const prepared = prepareCaptureAudio(samples, {
        mic: micOptionsRef.current,
        timeline: timelineStats,
      });
      // 采集健康度：一行结构化日志 + 插件面板里的「最近一次录音」。
      publishCaptureDiagnostics(prepared.diagnostics);
      const wav = prepared.wav;
      const result = await transcribeWav(
        new Blob([wav], { type: "audio/wav" }),
        controller.signal,
      );
      if (!activeRef.current || controller.signal.aborted) return;
      const text = result.text.trim();
      if (!text) {
        setNotice("没有听清，再说一次吧。");
        if (inputOpenRef.current) setPhase("listening");
        else {
          activeRef.current = false;
          teardownPlayback();
          setPhase("off");
        }
        return;
      }
      await submitUtterance(text, wav, result.speakerId, result.speakerName);
      // The transcription route returns a locally learned anonymous speaker id.
    } catch (error) {
      if (!activeRef.current || controller.signal.aborted) return;
      setNotice(
        error instanceof Error
          ? error.message
          : "本地语音识别失败，请再试一次。",
      );
      if (inputOpenRef.current) setPhase("listening");
      else {
        activeRef.current = false;
        teardownPlayback();
        setPhase("off");
      }
    } finally {
      if (transcribeAbortRef.current === controller)
        transcribeAbortRef.current = null;
    }
  }

  function handleCapturedFrame(frame: Float32Array, frameIndex?: number) {
    // 只要麦克风还开着就先写进连续时间轴：VAD 的判断不再决定音频的去留，
    // 因此片段之间的静音不会被挖空，也不存在被硬拼的接缝。
    timelineRef.current?.push(frame, frameIndex);
    if (!activeRef.current || !recordingRef.current) return;
    if (phaseRef.current !== "listening") return;
    const vad = vadRef.current;
    if (!vad) return;
    // VAD 继续吃帧，只用于确认有人说话（整段静音的点击不送识别）。
    vad.push(frame);
  }

  // 先让无音频的短回复随交付提交一次快照，再清空；淡出由桌面气泡负责。
  useEffect(() => {
    if (speech && phase !== "speaking" && phase !== "thinking") setSpeech(null);
  }, [speech, phase]);

  // 只取消仍按住的桌宠录音；松手后识别、合成与播放仍由原来的生命周期收尾。
  useEffect(() => {
    if (!desktopAway) cancelHold();
  }, [desktopAway]);

  useEffect(() => {
    if (sessionRef.current === sessionId) return;
    setSpeech(null);
    const switching = activeRef.current;
    autoPlaybackTokenRef.current += 1;
    playback.stop();
    sessionRef.current = sessionId;
    // 识别完成前切换了聊天，不能把上一会话的录音发给新会话。
    if (holdRef.current && phaseRef.current === "transcribing") {
      transcribeAbortRef.current?.abort();
      discardInput(null);
      return;
    }
    if (switching) stopVoiceMode();
  }, [sessionId]);

  useEffect(() => {
    mountedRef.current = true;
    return () => {
      mountedRef.current = false;
      activeRef.current = false;
      transcribeAbortRef.current?.abort();
      transcribeAbortRef.current = null;
      stopCapture();
      teardownPlayback();
      autoPlaybackTokenRef.current += 1;
      playback.stop();
      const turn = turnRef.current;
      if (turn && !turn.settled) {
        turn.stopRequested = true;
        void chatApi
          .stop(turn.sessionId, turn.generationId, new AbortController().signal)
          .catch(() => undefined);
      }
    };
  }, []);

  return {
    phase,
    active: phase !== "off",
    inputOpen,
    recording,
    notice,
    speech,
    startHold,
    endHold,
    cancelHold,
    prepareCall,
    startVoice,
    stopVoice: stopVoiceMode,
    startRecording,
    finishRecording,
    bargeIn,
    interrupt,
    clearNotice: () => setNotice(null),
  };
}
