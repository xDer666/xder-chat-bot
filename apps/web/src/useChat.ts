import {
  messageLimit,
  type Message,
  type MessageAudio,
  type Session,
  type SessionDetail,
} from "@xder/contracts";
import { useQuery, useQueryClient } from "@tanstack/react-query";
import { useEffect, useLayoutEffect, useRef, useState } from "react";
import { useNavigate } from "react-router";
import { chatApi, streamGeneration } from "./chatApi";
import { sessionHref } from "./companionRoutes";
import { activeCharacter } from "./plugins/scope";
import { nextReplyGapMs, waitForReplyGap } from "./replyPacing";

export const sessionsKey = ["sessions"] as const;
const sessionKey = (id: string | null) => ["session", id] as const;

/**
 * 流式文字的渲染节流间隔。delta 常常几十毫秒就到一条，逐条 setState 只是让 React
 * 反复合并同一段正文；约每 80ms 刷一次，肉眼看到的就是字一个个长出来。
 * 用时间戳判断而不是 setTimeout/setInterval：这里不额外持有需要清理的定时器，
 * 流结束、用户停止、离开会话时都不会有迟到的 setState，每条出口也不必清 timer。
 */
const deltaPublishIntervalMs = 80;

// Optional spoken-reply extension supplied by a native frontend plugin. Core
// chat owns the stream and transcript; the plugin only turns reply text into
// speech. Two paths, and the plugin decides per turn: `openStream` speaks the
// reply while it is still being generated, `synthesize` renders the whole turn
// after it ends.
export interface SpokenReplyDelivery {
  prime?(): void;
  /**
   * 边生成边朗读：返回句柄后，聊天层每收到一段正文就 `push` 一次累积全文。
   * 返回 null 表示这个插件不做流式，聊天层回落到下面的 `synthesize`。
   */
  openStream?(
    instruction: string | undefined,
    messageId: string,
  ): SpokenReplyStream | null;
  synthesize(
    message: Message,
    instruction: string | undefined,
    signal: AbortSignal,
  ): Promise<Message>;
  autoPlay(message: Message): Promise<boolean>;
}

/**
 * 一次「边生成边朗读」的句柄。聊天层只负责喂文本和收尾；分句、合成、排程播放、
 * 落库全部归插件。
 */
export interface SpokenReplyStream {
  readonly remainingMs?: number;
  /**
   * 传入到目前为止的**完整正文**，不是增量。插件自己 diff 出还没念过的部分——
   * 聊天层手里的正文会随服务端的权威结果被替换或回退，只有累积全文能对齐。
   */
  push(text: string): void;
  /**
   * 正文说完了：把剩余文本喂进去，等音频流收尾，把它挂到这条消息上。
   * 返回 null 表示这一轮没有产生可保存的音频（例如全文没有可朗读的文字）。
   */
  finish(messageId: string): Promise<MessageAudio | null>;
  /** 用户停止、生成失败或换会话：立刻静音，之后到达的音频一律丢弃。 */
  cancel(): void;
}

export type ChatPhase =
  "idle" | "creating" | "submitting" | "streaming" | "delivering" | "stopping";

interface Operation {
  controller: AbortController;
  characterId: string;
  sessionId: string | null;
  phase: Exclude<ChatPhase, "idle">;
  generationId?: string;
  pendingUser?: Message;
  pair?: [user: Message, assistant: Message];
  hiddenReplyIds?: Set<string>;
  replyMode?: "text" | "voice";
  instruction?: string;
  /** 语音插件正在「边生成边朗读」时的句柄；为空表示这一轮没有活动语音流。 */
  spokenStream?: SpokenReplyStream;
  /** 上一次因 delta 触发 publish 的时间戳，只用于节流，不参与渲染。 */
  lastDeltaPublishAt?: number;
}

/**
 * 掐掉正在出声的语音流。幂等：先摘掉句柄再 cancel，
 * 所以「停止 → 失败 → 离开」这类多条出口重复调用也安全，不会 cancel 第二次。
 */
function cancelSpokenStream(task: Operation | null | undefined) {
  if (!task) return;
  const stream = task.spokenStream;
  if (!stream) return;
  task.spokenStream = undefined;
  stream.cancel();
}

interface Notice {
  sessionId: string | null;
  text: string;
}

interface ChatDraft {
  text: string;
  images: string[];
}

const emptyDraft: ChatDraft = { text: "", images: [] };

function hasUnfinishedMessage(
  detail: SessionDetail | undefined,
  voiceGenerationIds?: ReadonlySet<string>,
) {
  return (
    detail?.messages.some(
      ({ status, id }) =>
        status === "streaming" && !voiceGenerationIds?.has(id),
    ) ?? false
  );
}

function mergeMessages(
  saved: readonly Message[],
  incoming: readonly Message[],
) {
  const messages = new Map(saved.map((message) => [message.id, message]));
  for (const message of incoming) messages.set(message.id, message);
  return [...messages.values()];
}

function errorText(error: unknown) {
  return error instanceof Error ? error.message : "请检查本地服务后重试。";
}

export function createGenerationId() {
  const crypto = globalThis.crypto;
  if (typeof crypto?.randomUUID === "function") return crypto.randomUUID();
  if (typeof crypto?.getRandomValues !== "function") return undefined;
  // getRandomValues is available on plain HTTP LAN pages where randomUUID is not.
  const bytes = crypto.getRandomValues(new Uint8Array(16));
  bytes[6] = (bytes[6]! & 0x0f) | 0x40;
  bytes[8] = (bytes[8]! & 0x3f) | 0x80;
  const hex = Array.from(bytes, (byte) =>
    byte.toString(16).padStart(2, "0"),
  ).join("");
  return `${hex.slice(0, 8)}-${hex.slice(8, 12)}-${hex.slice(12, 16)}-${hex.slice(16, 20)}-${hex.slice(20)}`;
}

export function useChat(
  sessionId: string | null,
  spokenReply?: SpokenReplyDelivery,
  options?: { proactiveActive?: boolean; desktopAway?: boolean },
) {
  const queryClient = useQueryClient();
  const proactiveActive = options?.proactiveActive === true;
  const desktopAway = options?.desktopAway === true;
  const navigate = useNavigate();
  const operation = useRef<Operation | null>(null);
  const pluginGenerationIds = useRef(new Set<string>());
  // Assistant rows that a native plugin (voice) is still turning into their
  // final delivered form. They must stay out of the transcript even if a
  // session poll sees the server's text-first persistence.
  const [pluginHiddenIds, setPluginHiddenIds] = useState<Set<string>>(
    () => new Set(),
  );
  const currentSession = useRef(sessionId);
  const [activity, setActivity] = useState<Operation | null>(null);
  const [notice, setNotice] = useState<Notice | null>(null);
  // 只记本次实际交付的消息，不能从历史列表末尾推断「正在说话」。
  const [desktopReply, setDesktopReply] = useState<{
    sessionId: string;
    id: string;
    text: string;
    durationMs: number;
  } | null>(null);
  useEffect(() => {
    if (!desktopReply) return;
    if (!desktopAway || desktopReply.sessionId !== sessionId) {
      setDesktopReply(null);
      return;
    }
    // 整段合成的播放在交付后才开始；即使没有音频，也要让小窗收到最终文字。
    const timer = window.setTimeout(
      () => setDesktopReply(null),
      Math.max(600, desktopReply.durationMs),
    );
    return () => window.clearTimeout(timer);
  }, [desktopAway, desktopReply, sessionId]);
  // 草稿只留在内存里。尚未建会话的 /new 也按当前角色隔离。
  const characterId = activeCharacter();
  const scopeFor = (id: string | null) => `${characterId}:${id ?? "new"}`;
  const imageScope = scopeFor(sessionId);
  const [drafts, setDrafts] = useState(() => new Map<string, ChatDraft>());
  const currentDraft = drafts.get(imageScope) ?? emptyDraft;
  const unfinished = (data: SessionDetail | undefined) =>
    hasUnfinishedMessage(data, pluginGenerationIds.current);

  const status = useQuery({
    queryKey: ["status"],
    queryFn: ({ signal }) => chatApi.status(signal),
  });
  const sessions = useQuery({
    queryKey: sessionsKey,
    queryFn: ({ signal }) => chatApi.sessions(signal),
    refetchInterval: proactiveActive ? 5_000 : false,
  });
  const detail = useQuery<
    SessionDetail,
    Error,
    SessionDetail,
    ReturnType<typeof sessionKey>
  >({
    queryKey: sessionKey(sessionId),
    enabled: sessionId !== null,
    // Fast re-entry (or a second tab) can observe a task before the server finalizes it.
    refetchInterval: (query) =>
      unfinished(query.state.data)
        ? 1_000
        : proactiveActive
          ? 3_000
          : false,
    queryFn: ({ queryKey: [, id], signal }) => {
      if (id === null) throw new Error("未选择对话。");
      return chatApi.session(id, signal);
    },
  });

  useLayoutEffect(() => {
    const previous = operation.current;
    const changedCharacter = previous && previous.characterId !== characterId;
    if (currentSession.current === sessionId && !changedCharacter) return;
    currentSession.current = sessionId;
    if (previous && (changedCharacter || previous.sessionId !== sessionId)) {
      operation.current = null;
      previous.controller.abort();
      // 换会话：上一轮还在播的语音必须先静音，别把旧会话的声音带到新会话。
      cancelSpokenStream(previous);
      setActivity(null);
    }
    setNotice(null);
  }, [characterId, sessionId]);

  useLayoutEffect(
    () => () => {
      const previous = operation.current;
      operation.current = null;
      previous?.controller.abort();
      // 卸载：同样是立刻静音，不给插件留下无人接管的声音。
      cancelSpokenStream(previous);
    },
    [],
  );

  function updateDraft(key: string, update: (value: ChatDraft) => ChatDraft) {
    setDrafts((existing) => {
      const current = existing.get(key) ?? emptyDraft;
      const value = update(current);
      if (value === current) return existing;
      const next = new Map(existing);
      if (value.text || value.images.length) next.set(key, value);
      else next.delete(key);
      return next;
    });
  }

  function isCurrent(task: Operation) {
    return (
      operation.current === task &&
      task.sessionId === currentSession.current &&
      task.characterId === activeCharacter()
    );
  }

  function publish(task: Operation) {
    setActivity({ ...task });
  }

  function begin(phase: Operation["phase"]) {
    const task: Operation = {
      characterId,
      sessionId: currentSession.current,
      phase,
      controller: new AbortController(),
    };
    operation.current = task;
    setNotice(null);
    setDesktopReply(null);
    publish(task);
    return task;
  }

  function finish(task: Operation) {
    if (!isCurrent(task)) return;
    operation.current = null;
    setActivity(null);
  }

  function leave() {
    const task = operation.current;
    operation.current = null;
    task?.controller.abort();
    // 离开（新建对话、切走、卸载）＝ 立刻静音。
    cancelSpokenStream(task);
    setActivity(null);
    setNotice(null);
  }

  function seedSession(session: Session) {
    queryClient.setQueryData<Session[]>(sessionsKey, (existing = []) => [
      session,
      ...existing.filter(({ id }) => id !== session.id),
    ]);
    queryClient.setQueryData<SessionDetail>(sessionKey(session.id), {
      session,
      messages: [],
      calls: [],
    });
  }

  function adoptSession(task: Operation, session: Session) {
    seedSession(session);
    task.sessionId = session.id;
    currentSession.current = session.id;
    publish(task);
    void navigate(sessionHref(session.id));
  }

  async function createSession() {
    if (operation.current?.phase === "creating") return null;
    leave();
    const task = begin("creating");
    try {
      const session = await chatApi.createSession(task.controller.signal);
      if (!isCurrent(task)) return null;
      adoptSession(task, session);
      return session;
    } catch (error) {
      if (isCurrent(task))
        setNotice({
          sessionId: task.sessionId,
          text: `无法新建对话：${errorText(error)}`,
        });
      return null;
    } finally {
      finish(task);
      void queryClient.invalidateQueries({ queryKey: sessionsKey });
    }
  }

  function commitMessages(id: string, messages: Message[]) {
    queryClient.setQueryData<SessionDetail>(
      sessionKey(id),
      (saved) =>
        saved && {
          ...saved,
          messages: mergeMessages(saved.messages, messages),
        },
    );
  }

  function hidePluginReplies(ids: readonly string[]) {
    setPluginHiddenIds((current) => {
      let next: Set<string> | null = null;
      for (const id of ids) {
        if (id && !current.has(id)) {
          next ??= new Set(current);
          next.add(id);
        }
      }
      return next ?? current;
    });
  }

  function releasePluginReplies(ids: readonly string[]) {
    setPluginHiddenIds((current) => {
      let next: Set<string> | null = null;
      for (const id of ids) {
        if (id && (next ?? current).has(id)) {
          next ??= new Set(current);
          next.delete(id);
        }
      }
      return next ?? current;
    });
  }

  // 同步判定是否受理：小窗收到确认才清空自己的输入，不等待整轮回复。
  function submit(draft: string, images: string[], fromDesktop: boolean) {
    const content = draft.trim();
    if (
      (!content && !images.length) ||
      operation.current ||
      unfinished(detail.data) ||
      sessionId !== currentSession.current ||
      characterId !== activeCharacter()
    )
      return;
    if (content.length > messageLimit) {
      setNotice({
        sessionId: currentSession.current,
        text: `消息不能超过 ${messageLimit.toLocaleString("zh-CN")} 个字符。`,
      });
      return;
    }
    return sendAccepted(draft, images, fromDesktop);
  }

  async function sendAccepted(draft: string, images: string[], fromDesktop: boolean) {
    const content = draft.trim();
    // Keep this synchronous with the tap/Enter that submitted the form. Some
    // mobile browsers only permit a later asynchronous reply to autoplay when
    // the same media element was already started by that user gesture.
    spokenReply?.prime?.();
    const task = begin(
      currentSession.current === null ? "creating" : "submitting",
    );
    // start 之前保留原草稿；之后若回复失败，只在输入框仍为空时恢复，
    // 不覆盖用户在等待回复时为下一轮准备的文字或图片。
    function restoreImageDraft(id: string) {
      if (!images.length) return;
      updateDraft(scopeFor(id), (current) =>
        current === emptyDraft ? { text: draft, images } : current,
      );
    }
    try {
      const generationId = createGenerationId();
      if (!generationId)
        throw new Error("当前浏览器无法生成消息标识，请刷新页面后重试。");
      task.generationId = generationId;
      if (images.length) {
        // 上传前立即展示，临时消息不进查询缓存，start 到达后换成服务端的 id。
        task.pendingUser = {
          id: `pending-${generationId}`,
          role: "user",
          content,
          images,
          status: "complete",
          createdAt: new Date().toISOString(),
        };
        publish(task);
      }
      if (task.sessionId === null) {
        const session = await chatApi.createSession(task.controller.signal);
        if (!isCurrent(task)) return;
        setDrafts((existing) => {
          const next = new Map(existing);
          next.set(
            scopeFor(session.id),
            existing.get(imageScope) ?? (fromDesktop ? emptyDraft : { text: draft, images }),
          );
          next.delete(imageScope);
          return next;
        });
        task.phase = "submitting";
        adoptSession(task, session);
      }
      const id = task.sessionId;
      if (id === null) return;
      const { signal } = task.controller;
      const replies = await streamGeneration({
        sessionId: id,
        generationId,
        content,
        ...(images.length ? { images } : {}),
        messageType: "text",
        ...(desktopAway && spokenReply ? { voiceReply: true } : {}),
        signal,
        onEvent(event) {
          if (!isCurrent(task)) return;
          if (event.type === "start") {
            delete task.pendingUser;
            task.pair = [event.user, event.assistant];
            task.phase = "streaming";
            // 上传期间新输入的内容属于下一轮，只清除本次提交的部分。
            if (!fromDesktop) {
              updateDraft(scopeFor(id), (current) => ({
                text: current.text === draft ? "" : current.text,
                images: current.images === images ? [] : current.images,
              }));
            }
            void queryClient.invalidateQueries({ queryKey: sessionsKey });
            publish(task);
          } else if (event.type === "replyMode") {
            task.replyMode = event.mode;
            // The server persists voice replies as text before the plugin has
            // synthesized and attached their audio. Hide the assistant row as
            // soon as voice mode is known so polling cannot flash that text.
            if (event.mode === "voice" && spokenReply && task.pair) {
              task.hiddenReplyIds = new Set([task.pair[1].id]);
              publish(task);
            }
          } else if (event.type === "tone") {
            task.instruction = event.instruction;
          } else if (
            event.type === "delta" &&
            task.phase === "streaming" &&
            task.pair
          ) {
            const [user, assistant] = task.pair;
            const text = assistant.content + event.text;
            task.pair = [user, { ...assistant, content: text }];
            // 语音流式要等到第一个 delta 才开店，不能更早。服务端的事件顺序是
            // start → replyMode → tone → delta：在 replyMode 那一刻语气还没到，
            // 提前开店会把这一轮的表演指令丢掉（这正是上一轮修过的「语气从不生效」）。
            // 而第一个 delta 之前本来就没有字可念，推迟到这里没有任何延迟代价。
            if (
              task.replyMode === "voice" &&
              !task.spokenStream &&
              spokenReply?.openStream
            ) {
              // 拿不到句柄（null）就静默回落到收尾时的 synthesize 整段合成，
              // 下面那条老路径一行都不用改。
              const stream = spokenReply.openStream(task.instruction, assistant.id);
              if (stream) task.spokenStream = stream;
            }
            // 喂的是累积后的完整正文（不是增量），插件自己 diff 出没念过的部分。
            // 这里不节流——朗读要跟着文字走，掉句子比多推一次难看得多。
            task.spokenStream?.push(text);
            // 渲染节流：约每 80ms 最多 publish 一次，气泡随文字增长而不是整段蹦出。
            // 被跳过的中间几帧不会丢字：下一次 publish 带的就是最新累积值，
            // 流结束时还有一次收尾 publish + commit 兜底。
            const now = Date.now();
            if (now - (task.lastDeltaPublishAt ?? 0) >= deltaPublishIntervalMs) {
              task.lastDeltaPublishAt = now;
              publish(task);
            }
          }
        },
      });
      if (!isCurrent(task) || !task.pair) {
        // 这轮已经不是当前任务（换会话、被新任务顶掉）：语音不能继续出声。
        cancelSpokenStream(task);
        return;
      }
      // 节流可能压掉了最后几个 delta；流已结束，补一次 publish 让气泡走完最终正文，
      // 紧随其后的 commitMessages 会用服务端权威内容覆盖这份本地累积值。
      publish(task);
      const [first] = replies;
      const final = replies.at(-1);
      if (!first || !final) throw new Error("回复流缺少最终状态。");
      const later = replies.slice(1);
      const caption = (durationMs = 0) => {
        if (!desktopAway || final.status !== "complete") return;
        setDesktopReply({
          sessionId: id,
          id: first.id,
          text: replies.map((reply) => reply.content).join("\n"),
          durationMs,
        });
      };
      if (
        task.replyMode === "voice" &&
        final.status === "complete" &&
        spokenReply
      ) {
        // Keep every returned part hidden while its voice is synthesized. A
        // background session refetch may already contain the text fallback;
        // it must not flash as a text bubble before it becomes a voice bar.
        task.hiddenReplyIds = new Set(replies.map((reply) => reply.id));
        task.phase = "delivering";
        publish(task);
        // replyMode 那一刻开的流：正文已经随 delta 喂完，这里只等音频收尾。
        const stream = task.spokenStream;
        try {
          let voiced: Message;
          if (stream) {
            const audio = await stream.finish(first.id);
            // finish 一返回这轮流式就结束了：先摘掉句柄，
            // 免得后面的失败/离开出口去 cancel 一个已经收尾的流。
            if (task.spokenStream === stream) task.spokenStream = undefined;
            if (!isCurrent(task)) return;
            // 音频在流式期间已经边生成边播过，这里只是把可保存的 audio 挂回消息；
            // 拿不到音频（例如正文没有可朗读的字）就退回纯文字，别把回复静默吞掉。
            voiced = audio ? { ...first, audio } : first;
          } else {
            voiced = await spokenReply.synthesize(
              first,
              task.instruction,
              signal,
            );
            if (!isCurrent(task)) return;
          }
          const hidden = new Set(task.hiddenReplyIds ?? []);
          hidden.delete(first.id);
          task.hiddenReplyIds = hidden;
          commitMessages(id, [task.pair[0], voiced]);
          publish(task);
          setNotice(null);
          caption(stream?.remainingMs ?? voiced.audio?.durationMs);
          // 流式路径的音频已经播过了，不能再 autoPlay 一遍；整段合成的老路径保持原样。
          if (!stream && voiced.audio) {
            void spokenReply.autoPlay(voiced).then((played) => {
              if (!played)
                setNotice({
                  sessionId: id,
                  text: "语音没有自动播放，点按语音条可以重试。",
                });
            });
          }
        } catch (error) {
          // 合成/收尾失败：先把还在出声的流掐掉，再照现状退回文字。
          cancelSpokenStream(task);
          if (!isCurrent(task)) return;
          task.hiddenReplyIds = new Set();
          commitMessages(id, [task.pair[0], ...replies]);
          caption();
          publish(task);
          setNotice({
            sessionId: id,
            text: `语音回复没有生成成功，已保留文字：${errorText(error)}`,
          });
        }
      } else {
        // 不是「语音 + 完整结束」的路径（纯文字、停止、失败）：这一轮不该留下还开着的语音流。
        cancelSpokenStream(task);
        caption();
        if (later.length > 0)
          task.hiddenReplyIds = new Set(later.map((reply) => reply.id));
        commitMessages(id, [task.pair[0], first]);
        if (later.length > 0) {
          task.phase = "delivering";
          publish(task);
          for (const reply of later) {
            await waitForReplyGap(nextReplyGapMs(), signal);
            if (!isCurrent(task)) return;
            const hidden = new Set(task.hiddenReplyIds ?? []);
            hidden.delete(reply.id);
            task.hiddenReplyIds = hidden;
            commitMessages(id, [reply]);
            publish(task);
          }
        }
        if (final.status === "failed") {
          restoreImageDraft(id);
          setNotice({
            sessionId: id,
            text: "回复未能完成。你可以继续发送消息。",
          });
        } else {
          setNotice(null);
        }
      }
    } catch (error) {
      // 生成中断或失败：先静音，别让语音继续往下念。
      cancelSpokenStream(task);
      if (!isCurrent(task)) return;
      const id = task.sessionId;
      if (task.pair && id !== null) {
        const [user, assistant] = task.pair;
        commitMessages(id, [user, { ...assistant, status: "failed" }]);
        restoreImageDraft(id);
      }
      setNotice({
        sessionId: id,
        text: task.pair ? errorText(error) : `未能发送：${errorText(error)}`,
      });
    } finally {
      // 兜底：这一轮已经结束，任何还挂着的语音流都不该继续出声
      // （正常路径上句柄早已清空或 finish 过了，这里是一次空操作）。
      cancelSpokenStream(task);
      finish(task);
      if (task.sessionId !== null) {
        void queryClient.invalidateQueries({
          queryKey: sessionKey(task.sessionId),
        });
      }
      void queryClient.invalidateQueries({ queryKey: sessionsKey });
    }
  }

  async function stop() {
    const task = operation.current;
    if (
      !task ||
      !isCurrent(task) ||
      task.phase !== "streaming" ||
      !task.sessionId ||
      !task.generationId
    )
      return;
    task.phase = "stopping";
    // 用户按了停止：立刻静音，音频不能比文字多念一段。
    // 这里只掐声音；能否停止的判断（phase === "streaming"）保持原样。
    cancelSpokenStream(task);
    setNotice(null);
    publish(task);
    try {
      // Keep reading for the authoritative end event; do not append deltas while stopping.
      await chatApi.stop(
        task.sessionId,
        task.generationId,
        task.controller.signal,
      );
    } catch (error) {
      if (!isCurrent(task)) return;
      task.phase = "streaming";
      setNotice({
        sessionId: task.sessionId,
        text: `无法停止生成：${errorText(error)}`,
      });
      publish(task);
    }
  }

  const active =
    activity?.sessionId === sessionId && activity.characterId === characterId
      ? activity
      : null;
  // 正在流式朗读的那一条助手消息必须放出来：音频已经边生成边响了，屏幕上不能空着，
  // 要交给 voice 插件的 renderMessage 画成「正在朗读」的无时长语音条。它同时被两条
  // 藏匿规则挡着（hiddenReplyIds 在 replyMode 那一刻就设好了），所以这里单独开口子。
  // 文字仍然不会露出来：renderMessage 认领了这条 id 就轮不到默认的气泡渲染。
  // 音频落库、句柄清掉之后就回到普通路径，换成带时长的真语音条。
  const speakingId = active?.spokenStream ? active.pair?.[1]?.id : undefined;
  const speaking = active?.pair?.[1];
  const desktopSpeech =
    desktopAway && speaking?.content && (speakingId || active?.phase === "delivering")
      ? { id: speaking.id, text: speaking.content }
      : desktopAway && desktopReply && desktopReply.sessionId === sessionId
        ? { id: desktopReply.id, text: desktopReply.text, durationMs: desktopReply.durationMs }
        : null;
  // 两条藏匿规则对「服务端行」和「本地流式行」一视同仁：语音插件还没交付完的
  // 回复不能露文字，语音模式下也不能把文字先闪出来。
  const hiddenReply = (id: string) =>
    id !== speakingId &&
    (pluginHiddenIds.has(id) || active?.hiddenReplyIds?.has(id) === true);
  const settled = (detail.data?.messages ?? []).filter(
    ({ status, id }) => status !== "streaming" && !hiddenReply(id),
  );
  const settledIds = new Set(settled.map(({ id }) => id));
  /*
   * 本次生成还没结束：本地 pair 也要进消息列表，气泡才能边收边长。
   * - 用户那条 start 一到就显示（服务端把它标成什么状态都不影响）；
   * - 助手那条在文字模式下随 delta 长出来；语音模式默认藏着（否则文字会先闪一下
   *   再变成语音条），只有 `speakingId` 那一条例外——音频正在响，屏幕上不能空着；
   * - 已经在 settled 里的 id 直接跳过：mergeMessages 是后者覆盖前者，
   *   本地流式副本不能盖掉权威内容（否则 commit 上来的 audio 会被抹掉）。
   */
  const visiblePending =
    active?.pair?.filter(({ id, role, status, content }) => {
      if (settledIds.has(id) || hiddenReply(id)) return false;
      if (role === "user") return true;
      return (
        status !== "streaming" ||
        id === speakingId ||
        (active?.replyMode !== "voice" && content.length > 0)
      );
    }) ?? [];
  // 会话轮询可能比携带大图的 start 帧更早看到已落库的消息对。
  const pendingUser = active?.pendingUser;
  const lastPersistedUser = detail.data?.messages.findLast(
    ({ role }) => role === "user",
  );
  const pendingUserPersisted =
    pendingUser !== undefined &&
    lastPersistedUser?.content === pendingUser.content &&
    Date.parse(lastPersistedUser.createdAt) >= Date.parse(pendingUser.createdAt) &&
    lastPersistedUser.images?.length === pendingUser.images?.length &&
    lastPersistedUser.images?.every(
      (image, index) => image === pendingUser.images?.[index],
    ) === true;
  if (
    pendingUser &&
    !pendingUserPersisted &&
    !detail.data?.messages.some(({ id }) => id === active.generationId)
  ) {
    visiblePending.push(pendingUser);
  }
  const messages = mergeMessages(settled, visiblePending);
  const phase: ChatPhase = active?.phase ?? "idle";
  const waitingForReply =
    active?.phase === "submitting" ||
    active?.phase === "streaming" ||
    active?.phase === "delivering" ||
    (active === null && unfinished(detail.data));
  return {
    status,
    sessions,
    detail,
    messages,
    phase,
    waitingForReply,
    awaitingSnapshot: active === null && unfinished(detail.data),
    notice: notice?.sessionId === sessionId ? notice.text : null,
    draft: currentDraft.text,
    setDraft: (text: string) =>
      updateDraft(imageScope, (current) => ({ ...current, text })),
    imageScope,
    images:
      active?.pendingUser?.images === currentDraft.images
        ? emptyDraft.images
        : currentDraft.images,
    setImages: (images: string[]) =>
      updateDraft(imageScope, (current) => ({ ...current, images })),
    clearNotice: () => setNotice(null),
    createSession,
    appendMessages: commitMessages,
    hidePluginReplies,
    releasePluginReplies,
    trackPluginGeneration: (id: string) => {
      pluginGenerationIds.current.add(id);
      hidePluginReplies([id]);
    },
    refreshSession: (id: string) =>
      queryClient.invalidateQueries({ queryKey: sessionKey(id) }),
    refreshSessions: () =>
      queryClient.invalidateQueries({ queryKey: sessionsKey }),
    send: async (draft: string, images: string[] = []) => submit(draft, images, false),
    sendDesktop: (text: string) => desktopAway && submit(text, [], true) !== undefined,
    desktopSpeech,
    stop,
    leave,
  };
}
