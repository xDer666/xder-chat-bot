import {
  messageLimit,
  type Message,
  type Session,
  type SessionDetail,
} from "@xder/contracts";
import { useQuery, useQueryClient } from "@tanstack/react-query";
import { useLayoutEffect, useRef, useState } from "react";
import { useNavigate } from "react-router";
import { chatApi, streamGeneration } from "./chatApi";
import { sessionHref } from "./companionRoutes";
import { nextReplyGapMs, waitForReplyGap } from "./replyPacing";

const sessionsKey = ["sessions"] as const;
const sessionKey = (id: string | null) => ["session", id] as const;

// Optional spoken-reply extension supplied by a native frontend plugin. Core
// chat owns the stream and transcript; the plugin only synthesizes/plays the
// finished reply and turns failure into a boolean for the shared notice UI.
export interface SpokenReplyDelivery {
  prime?(): void;
  synthesize(
    message: Message,
    instruction: string | undefined,
    signal: AbortSignal,
  ): Promise<Message>;
  autoPlay(message: Message): Promise<boolean>;
}

export type ChatPhase =
  "idle" | "creating" | "submitting" | "streaming" | "delivering" | "stopping";

interface Operation {
  controller: AbortController;
  sessionId: string | null;
  phase: Exclude<ChatPhase, "idle">;
  generationId?: string;
  pair?: [user: Message, assistant: Message];
  hiddenReplyIds?: Set<string>;
  replyMode?: "text" | "voice";
  instruction?: string;
}

interface Notice {
  sessionId: string | null;
  text: string;
}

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
  options?: { proactiveActive?: boolean },
) {
  const queryClient = useQueryClient();
  const proactiveActive = options?.proactiveActive === true;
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
  const [drafts, setDrafts] = useState(() => new Map<string | null, string>());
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
    if (currentSession.current === sessionId) return;
    currentSession.current = sessionId;
    const previous = operation.current;
    if (previous && previous.sessionId !== sessionId) {
      operation.current = null;
      previous.controller.abort();
      setActivity(null);
    }
    setNotice(null);
  }, [sessionId]);

  useLayoutEffect(
    () => () => {
      const previous = operation.current;
      operation.current = null;
      previous?.controller.abort();
    },
    [],
  );

  function setDraft(key: string | null, value: string) {
    setDrafts((existing) => {
      const next = new Map(existing);
      if (value) next.set(key, value);
      else next.delete(key);
      return next;
    });
  }

  function isCurrent(task: Operation) {
    return (
      operation.current === task && task.sessionId === currentSession.current
    );
  }

  function publish(task: Operation) {
    setActivity({ ...task });
  }

  function begin(phase: Operation["phase"]) {
    const task: Operation = {
      sessionId: currentSession.current,
      phase,
      controller: new AbortController(),
    };
    operation.current = task;
    setNotice(null);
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

  async function send(draft: string) {
    const content = draft.trim();
    if (!content || operation.current || unfinished(detail.data)) return;
    if (content.length > messageLimit) {
      setNotice({
        sessionId: currentSession.current,
        text: `消息不能超过 ${messageLimit.toLocaleString("zh-CN")} 个字符。`,
      });
      return;
    }
    // Keep this synchronous with the tap/Enter that submitted the form. Some
    // mobile browsers only permit a later asynchronous reply to autoplay when
    // the same media element was already started by that user gesture.
    spokenReply?.prime?.();
    const task = begin(
      currentSession.current === null ? "creating" : "submitting",
    );
    try {
      const generationId = createGenerationId();
      if (!generationId)
        throw new Error("当前浏览器无法生成消息标识，请刷新页面后重试。");
      task.generationId = generationId;
      if (task.sessionId === null) {
        const session = await chatApi.createSession(task.controller.signal);
        if (!isCurrent(task)) return;
        setDraft(session.id, draft);
        setDraft(null, "");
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
        messageType: "text",
        signal,
        onEvent(event) {
          if (!isCurrent(task)) return;
          if (event.type === "start") {
            task.pair = [event.user, event.assistant];
            task.phase = "streaming";
            // New text typed while submitting belongs to the next message.
            setDrafts((existing) => {
              if (existing.get(id) !== draft) return existing;
              const next = new Map(existing);
              next.delete(id);
              return next;
            });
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
            task.pair = [
              user,
              { ...assistant, content: assistant.content + event.text },
            ];
            // Buffer deltas; the transcript shows the reply only after it settles.
          }
        },
      });
      if (!isCurrent(task) || !task.pair) return;
      const [first] = replies;
      const final = replies.at(-1);
      if (!first || !final) throw new Error("回复流缺少最终状态。");
      const later = replies.slice(1);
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
        try {
          const voiced = await spokenReply.synthesize(
            first,
            task.instruction,
            signal,
          );
          if (!isCurrent(task)) return;
          const hidden = new Set(task.hiddenReplyIds ?? []);
          hidden.delete(first.id);
          task.hiddenReplyIds = hidden;
          commitMessages(id, [task.pair[0], voiced]);
          publish(task);
          setNotice(null);
          if (voiced.audio) {
            void spokenReply.autoPlay(voiced).then((played) => {
              if (!played)
                setNotice({
                  sessionId: id,
                  text: "语音没有自动播放，点按语音条可以重试。",
                });
            });
          }
        } catch (error) {
          if (!isCurrent(task)) return;
          task.hiddenReplyIds = new Set();
          commitMessages(id, [task.pair[0], ...replies]);
          publish(task);
          setNotice({
            sessionId: id,
            text: `语音回复没有生成成功，已保留文字：${errorText(error)}`,
          });
        }
      } else {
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
          setNotice({
            sessionId: id,
            text: "回复未能完成。你可以继续发送消息。",
          });
        } else {
          setNotice(null);
        }
      }
    } catch (error) {
      if (!isCurrent(task)) return;
      const id = task.sessionId;
      if (task.pair && id !== null) {
        const [user, assistant] = task.pair;
        commitMessages(id, [user, { ...assistant, status: "failed" }]);
      }
      setNotice({
        sessionId: id,
        text: task.pair ? errorText(error) : `未能发送：${errorText(error)}`,
      });
    } finally {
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

  const active = activity?.sessionId === sessionId ? activity : null;
  const settled = (detail.data?.messages ?? []).filter(
    ({ status, id }) =>
      status !== "streaming" &&
      !active?.hiddenReplyIds?.has(id) &&
      !pluginHiddenIds.has(id),
  );
  const visiblePending =
    active?.pair?.filter(({ status }) => status !== "streaming") ?? [];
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
    draft: drafts.get(sessionId) ?? "",
    setDraft: (value: string) => setDraft(sessionId, value),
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
    send,
    stop,
    leave,
  };
}
