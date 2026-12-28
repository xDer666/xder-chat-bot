import {
  apiPrefix,
  ErrorSchema,
  IdSchema,
  MessageAudioSchema,
  OkSchema,
  VoiceCallDecisionSchema,
  VoiceCallRecordSchema,
  VoiceCloneResultSchema,
  VoiceStatusSchema,
  VoiceTranscriptionSchema,
  type VoiceStatus,
  type MessageAudio,
  type VoiceCallDecision,
  type VoiceCallEndReason,
  type VoiceCallRecord,
  type VoiceCallStatus,
  type VoiceCloneResult,
  type VoiceTranscription,
} from "@xder/contracts";
import { Check } from "typebox/value";
import { characterQuery, withCharacterHeaders } from "../scope";

async function readError(response: Response) {
  const problem: unknown = await response.json().catch(() => undefined);
  return Check(ErrorSchema, problem)
    ? problem.error
    : `请求失败（${response.status}）。`;
}

async function jsonRequest(path: string, init: RequestInit = {}) {
  let response: Response;
  try {
    response = await fetch(`${apiPrefix}${path}`, {
      cache: "no-store",
      ...init,
      headers: withCharacterHeaders(init.headers),
    });
  } catch (error) {
    if (init.signal?.aborted) throw error;
    throw new Error("无法连接本地服务，请检查服务是否已启动。");
  }
  if (!response.ok) throw new Error(await readError(response));
  return response;
}

export async function fetchVoiceStatus(signal?: AbortSignal) {
  const response = await jsonRequest("/voice/status", { signal });
  const value: unknown = await response.json();
  if (!Check(VoiceStatusSchema, value))
    throw new Error("服务返回了无法识别的语音状态。");
  return value as VoiceStatus;
}

export async function prepareVoiceEngine(signal?: AbortSignal) {
  const response = await jsonRequest("/voice/prepare", {
    method: "POST",
    signal,
  });
  const value: unknown = await response.json();
  if (!Check(VoiceStatusSchema, value))
    throw new Error("服务返回了无法识别的语音状态。");
  return value as VoiceStatus;
}

export async function requestVoiceCall(
  sessionId: string | null,
  signal?: AbortSignal,
): Promise<VoiceCallDecision> {
  const response = await jsonRequest("/voice/call-request", {
    method: "POST",
    headers: { "Content-Type": "application/json" },
    body: JSON.stringify(sessionId ? { sessionId } : {}),
    signal,
  });
  const value: unknown = await response.json();
  if (!Check(VoiceCallDecisionSchema, value))
    throw new Error("服务返回了无法识别的通话应答。");
  return value as VoiceCallDecision;
}

export async function endVoiceCall(
  sessionId: string | null,
  reason: VoiceCallEndReason,
  signal?: AbortSignal,
) {
  const response = await jsonRequest("/voice/call-end", {
    method: "POST",
    headers: { "Content-Type": "application/json" },
    body: JSON.stringify({
      ...(sessionId ? { sessionId } : {}),
      reason,
    }),
    signal,
  });
  const value: unknown = await response.json();
  if (!Check(OkSchema, value)) throw new Error("服务返回了无法识别的结果。");
  return value;
}

// gate 只在通话里开：让服务端判断这段是不是在跟她说话。
// 语音条是用户自己按着说的，永远不带 gate，行为保持原样。
export async function transcribeWav(
  audio: Blob,
  signal: AbortSignal,
  options: { gate?: boolean; asked?: boolean } = {},
): Promise<VoiceTranscription> {
  const query = new URLSearchParams();
  if (options.gate) query.set("gate", "1");
  if (options.asked) query.set("asked", "1");
  const suffix = query.size > 0 ? `?${query.toString()}` : "";
  const response = await jsonRequest(`/voice/transcribe${suffix}`, {
    method: "POST",
    headers: { "Content-Type": "audio/wav" },
    body: audio,
    signal,
  });
  const value: unknown = await response.json();
  if (!Check(VoiceTranscriptionSchema, value))
    throw new Error("服务返回了无法识别的识别结果。");
  return value as VoiceTranscription;
}

export async function openSpeech({
  text,
  instruction,
  seed,
  signal,
}: {
  text: string;
  instruction?: string;
  seed?: number;
  signal: AbortSignal;
}) {
  let response: Response;
  try {
    response = await fetch(`${apiPrefix}/voice/tts`, {
      method: "POST",
      headers: withCharacterHeaders({
        "Content-Type": "application/json",
        Accept: "audio/pcm",
      }),
      body: JSON.stringify({
        text,
        ...(instruction ? { instruction } : {}),
        ...(seed !== undefined ? { seed } : {}),
      }),
      cache: "no-store",
      signal,
    });
  } catch (error) {
    if (signal.aborted) throw error;
    throw new Error("无法连接本地语音服务，请检查服务是否已启动。");
  }
  if (!response.ok || !response.body)
    throw new Error(await readError(response));
  const sampleRate = Number(response.headers.get("x-sample-rate") ?? "24000");
  return {
    sampleRate:
      Number.isFinite(sampleRate) && sampleRate > 0 ? sampleRate : 24000,
    stream: response.body,
  };
}

export async function cloneVoice({
  audioBase64,
  refText,
}: {
  audioBase64: string;
  refText: string;
}): Promise<VoiceCloneResult> {
  const response = await jsonRequest("/voice/voices", {
    method: "POST",
    headers: { "Content-Type": "application/json" },
    body: JSON.stringify({ audioBase64, refText }),
  });
  const value: unknown = await response.json();
  if (!Check(VoiceCloneResultSchema, value))
    throw new Error("服务返回了无法识别的音色结果。");
  return value as VoiceCloneResult;
}

export async function createVoiceCall(
  sessionId: string | null,
  signal?: AbortSignal,
): Promise<VoiceCallRecord> {
  const response = await jsonRequest("/voice/calls", {
    method: "POST",
    headers: { "Content-Type": "application/json" },
    body: JSON.stringify(sessionId ? { sessionId } : {}),
    signal,
  });
  const value: unknown = await response.json();
  if (!Check(VoiceCallRecordSchema, value))
    throw new Error("服务返回了无法识别的语音通话记录。");
  return value as VoiceCallRecord;
}

export async function updateVoiceCall(
  callId: string,
  update: { status?: Exclude<VoiceCallStatus, "ringing">; sessionId?: string },
): Promise<VoiceCallRecord> {
  const response = await jsonRequest(
    `/voice/calls/${encodeURIComponent(callId)}/status`,
    {
      method: "POST",
      headers: { "Content-Type": "application/json" },
      body: JSON.stringify(update),
    },
  );
  const value: unknown = await response.json();
  if (!Check(VoiceCallRecordSchema, value))
    throw new Error("服务返回了无法识别的语音通话记录。");
  return value as VoiceCallRecord;
}

export async function createVoiceCallClip(
  callId: string,
  role: "user" | "assistant",
  kind: "greeting" | "turn",
  speaker?: { speakerId?: string; speakerName?: string },
): Promise<{ id: string }> {
  const response = await jsonRequest(
    `/voice/calls/${encodeURIComponent(callId)}/clips`,
    {
      method: "POST",
      headers: { "Content-Type": "application/json" },
      body: JSON.stringify({
        role,
        kind,
        ...(role === "user" && speaker?.speakerId
          ? { speakerId: speaker.speakerId }
          : {}),
        ...(role === "user" && speaker?.speakerName
          ? { speakerName: speaker.speakerName }
          : {}),
      }),
    },
  );
  const value: unknown = await response.json();
  if (!Check(IdSchema, (value as { id?: unknown } | null)?.id))
    throw new Error("服务返回了无法识别的通话语音条。");
  return { id: (value as { id: string }).id };
}

export async function saveVoiceCallClipAudio(
  clipId: string,
  audio: Blob,
): Promise<MessageAudio> {
  const response = await jsonRequest(
    `/voice/call-clips/${encodeURIComponent(clipId)}/audio`,
    {
      method: "PUT",
      headers: { "Content-Type": "audio/wav" },
      body: audio,
    },
  );
  const value: unknown = await response.json();
  if (!Check(MessageAudioSchema, value))
    throw new Error("服务返回了无法识别的通话语音条。");
  return value as MessageAudio;
}

export async function saveMessageAudio(
  messageId: string,
  audio: Blob,
  signal?: AbortSignal,
): Promise<MessageAudio> {
  const response = await jsonRequest(
    `/messages/${encodeURIComponent(messageId)}/audio`,
    {
      method: "PUT",
      headers: { "Content-Type": "audio/wav" },
      body: audio,
      signal,
    },
  );
  const value: unknown = await response.json();
  if (!Check(MessageAudioSchema, value))
    throw new Error("服务返回了无法识别的语音消息结果。");
  return value as MessageAudio;
}

export function voiceAudioUrl(audioId: string) {
  // A fresh URL also retires earlier full-file caches that media elements could not seek.
  return `${apiPrefix}/voice/messages/${encodeURIComponent(audioId)}?${characterQuery({ range: "1" })}`;
}
