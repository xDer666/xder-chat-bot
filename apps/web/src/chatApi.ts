import {
  apiPrefix,
  ChatEventSchema,
  ErrorSchema,
  GenerationRequestSchema,
  ModelConnectionSchema,
  ModelSettingsSchema,
  SessionDetailSchema,
  SessionSchema,
  SessionSettingsSchema,
  StatusSchema,
  StopResultSchema,
  type ChatEvent,
  type Message,
  type ModelSettingsRequest,
  type SessionSettingsRequest,
} from "@xder/contracts";
import { createParser } from "eventsource-parser";
import { Array as ArraySchema, type Static, type TSchema } from "typebox";
import { Check } from "typebox/value";
import { withCharacterHeaders } from "./plugins/scope";

const requestTimeoutMs = 15_000;
const sessionListSchema = ArraySchema(SessionSchema);

function decode<Schema extends TSchema>(
  schema: Schema,
  value: unknown,
): Static<Schema> {
  if (!Check(schema, value)) {
    throw new Error("服务返回了无法识别的数据，请重试。");
  }
  return value;
}

/**
 * 模型接入属于人物卡，所以模型相关调用接受显式人物；其余调用沿用模块级的当前人物。
 */
type ScopedInit = RequestInit & { characterId?: string };

async function request(path: string, init: ScopedInit) {
  // characterId 只用来生成请求头，不能传给 fetch 的选项对象。
  const { characterId, ...requestInit } = init;
  let response: Response;
  try {
    response = await fetch(`${apiPrefix}${path}`, {
      ...requestInit,
      headers: withCharacterHeaders(requestInit.headers, characterId),
      cache: "no-store",
    });
  } catch (error) {
    if (init.signal?.aborted) throw error;
    throw new Error("无法连接本地服务，请检查服务是否已启动。");
  }
  if (!response.ok) {
    const problem: unknown = await response.json().catch(() => undefined);
    throw new Error(
      Check(ErrorSchema, problem)
        ? problem.error
        : `请求失败（${response.status}）。`,
    );
  }
  return response;
}

async function json<Schema extends TSchema>(
  path: string,
  schema: Schema,
  init: ScopedInit = {},
) {
  const timeout = AbortSignal.timeout(requestTimeoutMs);
  const signal = init.signal
    ? AbortSignal.any([init.signal, timeout])
    : timeout;
  try {
    const response = await request(path, { ...init, signal });
    const value: unknown = await response.json();
    return decode(schema, value);
  } catch (error) {
    if (timeout.aborted) throw new Error("等待本地服务响应超时，请重试。");
    if (error instanceof SyntaxError)
      throw new Error("服务返回了无法识别的数据，请重试。");
    throw error;
  }
}

const sessionPath = (id: string) => `/sessions/${encodeURIComponent(id)}`;
const generationPath = (id: string) => `${sessionPath(id)}/generations`;
const modelSettingsPath = "/model-settings";

function modelSettingsBody(
  method: "POST" | "PUT",
  settings: ModelSettingsRequest,
  characterId: string,
  signal?: AbortSignal,
): ScopedInit {
  return {
    method,
    headers: { "Content-Type": "application/json" },
    body: JSON.stringify(settings),
    redirect: "error",
    characterId,
    signal,
  };
}

export const chatApi = {
  status: (signal: AbortSignal) => json("/status", StatusSchema, { signal }),
  modelSettings: (characterId: string, signal: AbortSignal) =>
    json(modelSettingsPath, ModelSettingsSchema, { characterId, signal }),
  testModelSettings: (
    settings: ModelSettingsRequest,
    characterId: string,
    signal: AbortSignal,
  ) =>
    json(
      `${modelSettingsPath}/test`,
      ModelConnectionSchema,
      modelSettingsBody("POST", settings, characterId, signal),
    ),
  saveModelSettings: (settings: ModelSettingsRequest, characterId: string) =>
    json(
      modelSettingsPath,
      ModelSettingsSchema,
      modelSettingsBody("PUT", settings, characterId),
    ),
  sessions: (signal: AbortSignal) =>
    json("/sessions", sessionListSchema, { signal }),
  session: (id: string, signal: AbortSignal) =>
    json(sessionPath(id), SessionDetailSchema, { signal }),
  sessionSettings: (id: string, signal: AbortSignal) =>
    json(`${sessionPath(id)}/settings`, SessionSettingsSchema, { signal }),
  saveSessionSettings: (id: string, settings: SessionSettingsRequest) =>
    json(`${sessionPath(id)}/settings`, SessionSettingsSchema, {
      method: "PUT",
      headers: { "Content-Type": "application/json" },
      body: JSON.stringify(settings),
      redirect: "error",
    }),
  createSession: (signal: AbortSignal) =>
    json("/sessions", SessionSchema, { method: "POST", signal }),
  stop: (id: string, generationId: string, signal: AbortSignal) =>
    json(
      `${generationPath(id)}/${encodeURIComponent(generationId)}/stop`,
      StopResultSchema,
      {
        method: "POST",
        signal,
      },
    ),
};

export async function streamGeneration({
  sessionId,
  generationId,
  content,
  images,
  messageType,
  voiceReply,
  callId,
  audioBase64,
  speakerId,
  speakerName,
  signal,
  onEvent,
}: {
  sessionId: string;
  generationId: string;
  content: string;
  images?: string[];
  messageType?: "text" | "voice_message" | "voice_call";
  voiceReply?: boolean;
  callId?: string;
  audioBase64?: string;
  speakerId?: string;
  speakerName?: string;
  signal: AbortSignal;
  onEvent: (event: ChatEvent) => void;
}): Promise<Message[]> {
  const payload = {
    content,
    generationId,
    ...(images?.length ? { images } : {}),
    ...(messageType ? { messageType } : {}),
    ...(voiceReply ? { voiceReply: true } : {}),
    ...(callId ? { callId } : {}),
    ...(audioBase64 ? { audioBase64 } : {}),
    ...(speakerId ? { speakerId } : {}),
    ...(speakerName ? { speakerName } : {}),
  };
  if (images?.length) {
    if (
      (messageType ?? "text") !== "text" ||
      callId ||
      audioBase64 ||
      speakerId ||
      speakerName
    )
      throw new Error("图片不能与语音消息或通话一起发送。");
    if (!Check(GenerationRequestSchema, payload))
      throw new Error("图片消息格式无效，请重新选择图片。");
  }
  const response = await request(generationPath(sessionId), {
    method: "POST",
    headers: {
      Accept: "text/event-stream",
      "Content-Type": "application/json",
    },
    body: JSON.stringify(payload),
    ...(images?.length ? { redirect: "error" as const } : {}),
    signal,
  });
  const mediaType = response.headers
    .get("content-type")
    ?.split(";", 1)[0]
    ?.trim()
    .toLowerCase();
  if (!response.body || mediaType !== "text/event-stream") {
    throw new Error("服务未返回有效的回复流，请重试。");
  }

  const reader = response.body.getReader();
  const decoder = new TextDecoder();
  const flow: { started: boolean; terminal?: Message[] } = { started: false };
  const parser = createParser({
    // start 回传用户图片：3 MiB 二进制编码后已有 4 MiB，另需容纳正文和 JSON。
    maxBufferSize: images?.length ? 5 * 1024 * 1024 : 4_000_000,
    onError(error) {
      if (error.type === "max-buffer-size-exceeded")
        throw new Error("回复流中的单条消息过大。");
    },
    onEvent(event) {
      if (event.event !== "chat" || flow.terminal || signal.aborted) return;
      let parsed: ChatEvent;
      try {
        parsed = decode(ChatEventSchema, JSON.parse(event.data));
      } catch {
        throw new Error("回复流包含无法识别的数据。");
      }

      if (parsed.type === "start") {
        if (
          flow.started ||
          parsed.assistant.id !== generationId ||
          parsed.assistant.role !== "assistant" ||
          parsed.user.role !== "user" ||
          parsed.assistant.status !== "streaming"
        ) {
          throw new Error("回复流的起始状态无效。");
        }
        flow.started = true;
      } else if (!flow.started) {
        throw new Error("回复流缺少起始消息。");
      } else if (parsed.type === "end") {
        const messages = parsed.messages ?? [parsed.message];
        const uniqueIds = new Set(messages.map((message) => message.id));
        if (
          parsed.message.id !== generationId ||
          parsed.message.role !== "assistant" ||
          parsed.message.status === "streaming" ||
          messages.length === 0 ||
          messages[0]?.id !== generationId ||
          uniqueIds.size !== messages.length ||
          messages.some(
            (message) =>
              message.role !== "assistant" || message.status === "streaming",
          )
        ) {
          throw new Error("回复流的结束状态无效。");
        }
        flow.terminal = messages;
      }
      onEvent(parsed);
    },
  });

  try {
    while (!flow.terminal) {
      const chunk = await reader.read();
      if (chunk.done) {
        parser.feed(decoder.decode());
        break;
      }
      parser.feed(decoder.decode(chunk.value, { stream: true }));
    }
    if (!flow.terminal) throw new Error("回复连接已中断，未收到最终状态。");
    return flow.terminal;
  } finally {
    void reader.cancel().catch(() => undefined);
    reader.releaseLock();
  }
}
