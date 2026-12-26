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

function readSeed() {
  const parsed = Number.parseInt(readStored(seedStorageKey) ?? "", 10);
  return Number.isFinite(parsed) && parsed >= 0 && parsed <= 2147483647
    ? parsed
    : fallbackSeed;
}

function readSpeed() {
  const parsed = Number.parseFloat(readStored(speedStorageKey) ?? "");
  return isVoiceSpeed(parsed) ? parsed : defaultVoiceSpeed;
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

/** Whole-turn TTS for a model-chosen voice reply from text chat; returns the message with audio metadata. */
export async function synthesizeVoiceReply(
  message: Message,
  tone: string | undefined,
  signal: AbortSignal,
): Promise<Message> {
  const text = toSpeakable(message.content);
  if (!text) throw new Error("回复里没有可朗读的文字。");
  const instruction =
    tone?.trim() ||
    normalizeVoiceInstruction(readStored(voiceInstructionStorageKey));
  const response = await openSpeech({
    text,
    instruction,
    seed: readSeed(),
    signal,
  });
  const reader = response.stream.getReader();
  const speed = readSpeed();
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
  const wav = encodeWavMono(mergeSamples(chunks, total), response.sampleRate);
  const audio = await saveMessageAudio(
    message.id,
    new Blob([wav], { type: "audio/wav" }),
    signal,
  );
  return { ...message, audio };
}
