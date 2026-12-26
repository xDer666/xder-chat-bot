import type { Message } from "@xder/contracts";
import { openSpeech, saveMessageAudio } from "./voiceApi";
import { encodeWavMono } from "./voiceCapture";
import { toSpeakable } from "./voiceText";
import {
  normalizeVoiceInstruction,
  voiceInstructionStorageKey,
} from "./voiceSettings";
import {
  defaultVoiceSpeed,
  isVoiceSpeed,
  WsolaTimeStretcher,
} from "./voiceTempo";

const seedStorageKey = "xder-voice-seed";
const speedStorageKey = "xder-voice-speed";
const fallbackSeed = 42;

function readStored(key: string) {
  try {
    return window.localStorage.getItem(key);
  } catch {
    return null;
  }
}

/** 音色种子：整段合成和流式朗读必须读到同一个值，否则同一条回复的音色会漂。 */
export function readVoiceSeed() {
  const parsed = Number.parseInt(readStored(seedStorageKey) ?? "", 10);
  return Number.isFinite(parsed) && parsed >= 0 && parsed <= 2147483647
    ? parsed
    : fallbackSeed;
}

/** 语速：两条路径共用同一份读法，流式只是把 WSOLA 用在边到边的碎块上。 */
export function readVoiceSpeed() {
  const parsed = Number.parseFloat(readStored(speedStorageKey) ?? "");
  return isVoiceSpeed(parsed) ? parsed : defaultVoiceSpeed;
}

/** 本轮真正要用的语气描述：模型给的 tone 优先，其次才是用户保存的设置。 */
export function resolveVoiceInstruction(tone: string | undefined) {
  return (
    tone?.trim() ||
    normalizeVoiceInstruction(readStored(voiceInstructionStorageKey))
  );
}

/** 把若干块 PCM 拼成一段连续的样本。 */
export function mergeSamples(chunks: readonly Float32Array[], total: number) {
  const merged = new Float32Array(total);
  let offset = 0;
  for (const chunk of chunks) {
    merged.set(chunk, offset);
    offset += chunk.length;
  }
  return merged;
}

export interface SpeechWav {
  wav: ArrayBuffer;
  samples: Float32Array;
  sampleRate: number;
}

/**
 * 把一段完整文本一次性合成成整段 WAV（HTTP 一次到底）。
 *
 * 整段回复和「流式连不上时的兜底」都走这一份实现，两条路径的音色、语速、
 * 结果完全一致；区别只在于流式平时是边收边播，这里是一次收完。
 */
export async function synthesizeSpeechWav({
  text,
  instruction,
  seed,
  speed,
  signal,
}: {
  text: string;
  instruction?: string;
  seed?: number;
  speed: number;
  signal?: AbortSignal;
}): Promise<SpeechWav> {
  // 流式兜底这一侧没有可用的 AbortSignal；内部补一个永远不会触发的，
  // 两条路径就都走同一个 openSpeech 调用。
  const response = await openSpeech({
    text,
    instruction,
    seed,
    signal: signal ?? new AbortController().signal,
  });
  const reader = response.stream.getReader();
  const stretcher =
    speed === 1 ? null : new WsolaTimeStretcher(speed, response.sampleRate);
  const chunks: Float32Array[] = [];
  let total = 0;
  let leftover: Uint8Array | null = null;
  try {
    for (;;) {
      const { done, value } = await reader.read();
      if (done) break;
      if (!value || value.byteLength === 0) continue;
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
        chunks.push(stretched.slice());
        total += stretched.length;
      }
    }
  } finally {
    reader.releaseLock();
  }
  if (stretcher) {
    const tail = stretcher.flush();
    if (tail.length > 0) {
      chunks.push(tail.slice());
      total += tail.length;
    }
  }
  if (total === 0) throw new Error("语音合成没有返回音频。");
  const samples = mergeSamples(chunks, total);
  return {
    wav: encodeWavMono(samples, response.sampleRate),
    samples,
    sampleRate: response.sampleRate,
  };
}

/** Whole-turn TTS for a model-chosen voice reply from text chat; returns the message with audio metadata. */
export async function synthesizeVoiceReply(
  message: Message,
  tone: string | undefined,
  signal: AbortSignal,
): Promise<Message> {
  const text = toSpeakable(message.content);
  if (!text) throw new Error("回复里没有可朗读的文字。");
  const { wav } = await synthesizeSpeechWav({
    text,
    instruction: resolveVoiceInstruction(tone),
    seed: readVoiceSeed(),
    speed: readVoiceSpeed(),
    signal,
  });
  const audio = await saveMessageAudio(
    message.id,
    new Blob([wav], { type: "audio/wav" }),
    signal,
  );
  return { ...message, audio };
}
