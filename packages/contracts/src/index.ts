import Type, { type Static } from "typebox";

export const apiPrefix = "/api/v1";
export const messageLimit = 12_000;
export const IdSchema = Type.String({
  pattern: "^[0-9a-f]{8}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{12}$",
});
export const SessionSchema = Type.Object({
  id: IdSchema,
  title: Type.String(),
  updatedAt: Type.String(),
});
export const MessageStatusSchema = Type.Union([
  Type.Literal("streaming"),
  Type.Literal("complete"),
  Type.Literal("stopped"),
  Type.Literal("failed"),
]);
export const MessageAudioSchema = Type.Object({
  id: IdSchema,
  durationMs: Type.Integer({ minimum: 0 }),
});
// The server checks the decoded size, dimensions, format and image data.
export const MessageImagesSchema = Type.Array(
  Type.String({
    pattern: "^data:image/(?:png|jpeg);base64,[A-Za-z0-9+/]+={0,2}$",
    maxLength: "data:image/jpeg;base64,".length + 4 * Math.ceil((1 << 20) / 3),
  }),
  { minItems: 1, maxItems: 4 },
);
const MessageBaseSchema = Type.Object({
  id: IdSchema,
  content: Type.String(),
  status: MessageStatusSchema,
  createdAt: Type.String(),
  /** Local speaker cluster for a voice message, e.g. user-1. */
  speakerId: Type.Optional(Type.String({ pattern: "^user-[1-9][0-9]*$" })),
  speakerName: Type.Optional(Type.String({ maxLength: 80 })),
  audio: Type.Optional(MessageAudioSchema),
});
// Image attachments are user input; assistant messages intentionally reject them.
const UserMessageSchema = Type.Intersect([
  MessageBaseSchema,
  Type.Object({
    role: Type.Literal("user"),
    images: Type.Optional(MessageImagesSchema),
  }),
]);
const AssistantMessageSchema = Type.Intersect([
  MessageBaseSchema,
  Type.Object({
    role: Type.Literal("assistant"),
    images: Type.Optional(Type.Never()),
  }),
]);
export const MessageSchema = Type.Union([UserMessageSchema, AssistantMessageSchema]);
export const VoiceCallStatusSchema = Type.Union([
  Type.Literal("ringing"),
  Type.Literal("active"),
  Type.Literal("completed"),
  Type.Literal("cancelled"),
  Type.Literal("declined"),
  Type.Literal("missed"),
]);
export const VoiceCallClipSchema = Type.Object({
  id: IdSchema,
  role: Type.Union([Type.Literal("user"), Type.Literal("assistant")]),
  kind: Type.Union([Type.Literal("greeting"), Type.Literal("turn")]),
  createdAt: Type.String(),
  speakerId: Type.Optional(Type.String({ pattern: "^user-[1-9][0-9]*$" })),
  speakerName: Type.Optional(Type.String({ maxLength: 80 })),
  audio: MessageAudioSchema,
});
export const VoiceCallRecordSchema = Type.Object({
  id: IdSchema,
  sessionId: Type.Optional(IdSchema),
  status: VoiceCallStatusSchema,
  startedAt: Type.String(),
  endedAt: Type.Optional(Type.String()),
  durationMs: Type.Integer({ minimum: 0 }),
  clips: Type.Array(VoiceCallClipSchema),
});
export const SessionDetailSchema = Type.Object({
  session: SessionSchema,
  messages: Type.Array(MessageSchema),
  calls: Type.Array(VoiceCallRecordSchema),
});
export const defaultContextWindowTokens = 100_000;
export const minContextWindowTokens = 8_000;
export const maxContextWindowTokens = 2_000_000;
/** Percentages of the configured per-character context window. */
export const contextBudgetPercents = {
  outputReserve: 8,
  compressTrigger: 80,
  compactTarget: 60,
  recentRaw: 45,
  summary: 8,
  memoryRecall: 2,
} as const;
export const SessionSettingsSchema = Type.Object(
  {
    contextWindowTokens: Type.Integer({
      minimum: minContextWindowTokens,
      maximum: maxContextWindowTokens,
    }),
  },
  { additionalProperties: false },
);
export const SessionSettingsRequestSchema = SessionSettingsSchema;
export const ChatEventSchema = Type.Union([
  Type.Object({
    type: Type.Literal("start"),
    user: MessageSchema,
    assistant: MessageSchema,
  }),
  Type.Object({ type: Type.Literal("delta"), text: Type.String() }),
  Type.Object({
    type: Type.Literal("tone"),
    instruction: Type.String({ minLength: 1, maxLength: 1000 }),
  }),
  Type.Object({
    type: Type.Literal("replyMode"),
    mode: Type.Union([Type.Literal("text"), Type.Literal("voice")]),
  }),
  Type.Object({
    type: Type.Literal("end"),
    message: MessageSchema,
    messages: Type.Optional(Type.Array(MessageSchema)),
  }),
]);
const ModelModeSchema = Type.Union([
  Type.Literal("mock"),
  Type.Literal("openai"),
]);
export const StatusSchema = Type.Object({ mode: ModelModeSchema });

export const CharacterSchema = Type.Object({
  id: Type.String(),
  name: Type.String(),
  slug: Type.String(),
  createdAt: Type.String(),
  updatedAt: Type.String(),
});
export const CharacterListSchema = Type.Object({
  characters: Type.Array(CharacterSchema),
});
export const PluginStateSchema = Type.Union([
  Type.Literal("available"),
  Type.Literal("disabled"),
  Type.Literal("active"),
  Type.Literal("error"),
]);
export const PluginConfigOptionSchema = Type.Object({
  value: Type.String(),
  label: Type.String(),
});
export const PluginConfigFieldSchema = Type.Object({
  key: Type.String(),
  label: Type.String(),
  description: Type.Optional(Type.String()),
  type: Type.Union([
    Type.Literal("boolean"),
    Type.Literal("string"),
    Type.Literal("number"),
    Type.Literal("select"),
  ]),
  default: Type.Optional(Type.Unknown()),
  options: Type.Optional(Type.Array(PluginConfigOptionSchema)),
  group: Type.Optional(Type.String()),
  advanced: Type.Optional(Type.Boolean()),
  secret: Type.Optional(Type.Boolean()),
  restartRequired: Type.Optional(Type.Boolean()),
  min: Type.Optional(Type.Number()),
  max: Type.Optional(Type.Number()),
  placeholder: Type.Optional(Type.String()),
});
export const PluginEntrySchema = Type.Object({
  id: Type.String(),
  name: Type.String(),
  version: Type.String(),
  description: Type.String(),
  kind: Type.String(),
  official: Type.Boolean(),
  /** 核心插件：内置官方能力，随人物自动安装，不能卸载也不能停用。 */
  core: Type.Optional(Type.Boolean()),
  installed: Type.Boolean(),
  enabled: Type.Boolean(),
  state: PluginStateSchema,
  error: Type.Optional(Type.String()),
  installedAt: Type.Optional(Type.String()),
  updatedAt: Type.Optional(Type.String()),
  configSchema: Type.Array(PluginConfigFieldSchema),
  config: Type.Record(Type.String(), Type.Unknown()),
  diagnostics: Type.Optional(Type.Unknown()),
});
export const PluginCatalogSchema = Type.Object({
  characterId: Type.String(),
  plugins: Type.Array(PluginEntrySchema),
});
export const PluginLogEntrySchema = Type.Object({
  timestamp: Type.String(),
  level: Type.String(),
  characterId: Type.String(),
  pluginId: Type.String(),
  event: Type.String(),
  message: Type.Optional(Type.String()),
  fields: Type.Optional(Type.Record(Type.String(), Type.Unknown())),
});
export const PluginLogsSchema = Type.Object({
  logs: Type.Array(PluginLogEntrySchema),
});
export const ToolApprovalRequestSchema = Type.Object({
  id: Type.String(),
  characterId: Type.String(),
  pluginId: Type.String(),
  tool: Type.String(),
  command: Type.String(),
  shell: Type.String(),
  workingDirectory: Type.String(),
  timeoutSeconds: Type.Integer({ minimum: 1 }),
  createdAt: Type.String(),
  expiresAt: Type.String(),
});
export const ToolApprovalListSchema = Type.Object({
  approvals: Type.Array(ToolApprovalRequestSchema),
});
export const ModelSettingsSchema = Type.Object(
  {
    mode: ModelModeSchema,
    baseUrl: Type.Optional(Type.String()),
    model: Type.Optional(Type.String()),
    hasApiKey: Type.Boolean(),
  },
  { additionalProperties: false },
);
export const ModelSettingsRequestSchema = Type.Union([
  Type.Object({ mode: Type.Literal("mock") }, { additionalProperties: false }),
  Type.Object(
    {
      mode: Type.Literal("openai"),
      baseUrl: Type.String(),
      model: Type.String(),
      apiKey: Type.Optional(Type.String()),
    },
    { additionalProperties: false },
  ),
]);
export const ModelConnectionSchema = Type.Object({ ok: Type.Literal(true) });
const generationWithoutImages = Type.Object(
  {
    content: Type.String({ minLength: 1, maxLength: messageLimit, pattern: "\\S" }),
    images: Type.Optional(Type.Never()),
    generationId: IdSchema,
    /** Message kind shown to the model: text, voice message (语音条), or live voice call. */
    messageType: Type.Optional(
      Type.Union([
        Type.Literal("text"),
        Type.Literal("voice_message"),
        Type.Literal("voice_call"),
      ]),
    ),
    /** Prefer spoken output without changing the type of the user message. */
    voiceReply: Type.Optional(Type.Boolean()),
    /** Voice call bubble this call turn belongs to (voice_call messageType only). */
    callId: Type.Optional(IdSchema),
    /** A 16 kHz mono PCM WAV recording kept with the user message. */
    audioBase64: Type.Optional(
      Type.String({ minLength: 1, maxLength: 2_000_000 }),
    ),
    speakerId: Type.Optional(Type.String({ pattern: "^user-[1-9][0-9]*$" })),
    speakerName: Type.Optional(Type.String({ maxLength: 80 })),
  },
  { additionalProperties: false },
);
export const GenerationRequestSchema = Type.Union([
  generationWithoutImages,
  Type.Object(
    {
      content: Type.String({ maxLength: messageLimit }),
      generationId: IdSchema,
      images: MessageImagesSchema,
      messageType: Type.Optional(Type.Literal("text")),
      voiceReply: Type.Optional(Type.Boolean()),
      callId: Type.Optional(Type.Never()),
      audioBase64: Type.Optional(Type.Never()),
      speakerId: Type.Optional(Type.Never()),
      speakerName: Type.Optional(Type.Never()),
    },
    { additionalProperties: false },
  ),
]);
export const StopResultSchema = Type.Object({ stopping: Type.Boolean() });
export const VoiceEngineStateSchema = Type.Union([
  Type.Literal("missing"),
  Type.Literal("stopped"),
  Type.Literal("starting"),
  Type.Literal("loading"),
  Type.Literal("ready"),
  Type.Literal("error"),
]);
export const VoiceServiceStatusSchema = Type.Object({
  state: VoiceEngineStateSchema,
  message: Type.Optional(Type.String()),
});
export const VoiceStatusSchema = Type.Object({
  breeze: VoiceServiceStatusSchema,
  asr: VoiceServiceStatusSchema,
  defaults: Type.Object({
    instruction: Type.String(),
    seed: Type.Number(),
    voiceId: Type.Optional(Type.String()),
  }),
});
export const VoiceTranscriptionSchema = Type.Object({
  text: Type.String(),
  elapsedMs: Type.Number(),
  speakerId: Type.Optional(Type.String({ pattern: "^user-[1-9][0-9]*$" })),
  speakerName: Type.Optional(Type.String({ maxLength: 80 })),
  // 转写模型顺带识别出的语气和声音事件（happy、laughter 之类），
  // 只回有信息量的值：中性语气和普通的「在说话」不回。
  emotion: Type.Optional(Type.String({ maxLength: 24 })),
  event: Type.Optional(Type.String({ maxLength: 24 })),
  // 通话模式才返回：这段该不该交给她。语音条自己按开关，不带这两个字段。
  addressed: Type.Optional(Type.Boolean()),
  prefixMerged: Type.Optional(Type.Boolean()),
  gateReason: Type.Optional(Type.String({ maxLength: 80 })),
});
export const VoiceSpeechRequestSchema = Type.Object(
  {
    text: Type.String({ minLength: 1, maxLength: messageLimit }),
    instruction: Type.Optional(Type.String({ maxLength: 1000 })),
    seed: Type.Optional(Type.Integer({ minimum: 0, maximum: 2147483647 })),
  },
  { additionalProperties: false },
);
export const VoiceCloneRequestSchema = Type.Object(
  {
    refText: Type.String({ minLength: 1, maxLength: 2000 }),
    audioBase64: Type.String({ minLength: 1, maxLength: 14_000_000 }),
    description: Type.Optional(Type.String({ maxLength: 1000 })),
  },
  { additionalProperties: false },
);
export const VoiceCloneResultSchema = Type.Object({
  voiceId: Type.String(),
});
export const VoiceCallRequestSchema = Type.Object(
  { sessionId: Type.Optional(Type.String()) },
  { additionalProperties: false },
);
export const VoiceCallDecisionSchema = Type.Object({
  decision: Type.Union([Type.Literal("accept"), Type.Literal("reject")]),
  reply: Type.String(),
  tone: Type.Optional(Type.String()),
});
export const VoiceCallEndReasonSchema = Type.Union([
  Type.Literal("hangup"),
  Type.Literal("declined"),
  Type.Literal("missed"),
  Type.Literal("cancelled"),
]);
export const VoiceCallEndRequestSchema = Type.Object(
  {
    sessionId: Type.Optional(Type.String()),
    reason: VoiceCallEndReasonSchema,
  },
  { additionalProperties: false },
);
export const OkSchema = Type.Object({ ok: Type.Literal(true) });
export const ErrorSchema = Type.Object({ error: Type.String() });

export type Session = Static<typeof SessionSchema>;
export type Message = Static<typeof MessageSchema>;
export type MessageAudio = Static<typeof MessageAudioSchema>;
export type MessageStatus = Static<typeof MessageStatusSchema>;
export type VoiceCallStatus = Static<typeof VoiceCallStatusSchema>;
export type VoiceCallClip = Static<typeof VoiceCallClipSchema>;
export type VoiceCallRecord = Static<typeof VoiceCallRecordSchema>;
export type SessionDetail = Static<typeof SessionDetailSchema>;
export type SessionSettings = Static<typeof SessionSettingsSchema>;
export type SessionSettingsRequest = Static<
  typeof SessionSettingsRequestSchema
>;
export type ChatEvent = Static<typeof ChatEventSchema>;
export type Status = Static<typeof StatusSchema>;
export type PluginState = Static<typeof PluginStateSchema>;
export type Character = Static<typeof CharacterSchema>;
export type PluginConfigOption = Static<typeof PluginConfigOptionSchema>;
export type PluginConfigField = Static<typeof PluginConfigFieldSchema>;
export type PluginEntry = Static<typeof PluginEntrySchema>;
export type PluginCatalog = Static<typeof PluginCatalogSchema>;
export type PluginLogEntry = Static<typeof PluginLogEntrySchema>;
export type PluginLogs = Static<typeof PluginLogsSchema>;
export type ToolApprovalRequest = Static<typeof ToolApprovalRequestSchema>;
export type ToolApprovalList = Static<typeof ToolApprovalListSchema>;
export type ModelSettings = Static<typeof ModelSettingsSchema>;
export type ModelSettingsRequest = Static<typeof ModelSettingsRequestSchema>;
export type ModelConnection = Static<typeof ModelConnectionSchema>;
export type GenerationRequest = Static<typeof GenerationRequestSchema>;
export type StopResult = Static<typeof StopResultSchema>;
export type VoiceStatus = Static<typeof VoiceStatusSchema>;
export type VoiceServiceStatus = Static<typeof VoiceServiceStatusSchema>;
export type VoiceTranscription = Static<typeof VoiceTranscriptionSchema>;
export type VoiceSpeechRequest = Static<typeof VoiceSpeechRequestSchema>;
export type VoiceCloneRequest = Static<typeof VoiceCloneRequestSchema>;
export type VoiceCloneResult = Static<typeof VoiceCloneResultSchema>;
export type VoiceCallRequest = Static<typeof VoiceCallRequestSchema>;
export type VoiceCallDecision = Static<typeof VoiceCallDecisionSchema>;
export type VoiceCallEndReason = Static<typeof VoiceCallEndReasonSchema>;
export type VoiceCallEndRequest = Static<typeof VoiceCallEndRequestSchema>;

const chineseDigits = "零一二三四五六七八九";

function chineseNumber(value: number) {
  if (value < 10) return chineseDigits[value] ?? String(value);
  if (value < 20) {
    const rest = value % 10;
    return rest ? `十${chineseDigits[rest]}` : "十";
  }
  if (value < 100) {
    const tens = Math.floor(value / 10);
    const rest = value % 10;
    return `${chineseDigits[tens]}十${rest ? chineseDigits[rest] : ""}`;
  }
  return String(value);
}

export function speakerLabel(speakerId: string | undefined) {
  const match = /^user-([1-9][0-9]*)$/.exec(speakerId ?? "");
  return match ? `用户${chineseNumber(Number(match[1]))}` : "";
}
