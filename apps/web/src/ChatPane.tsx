import { Avatar, Button, Skeleton } from "@mantine/core";
import type { Message } from "@xder/contracts";
import { m, useReducedMotion } from "motion/react";
import {
  Fragment,
  memo,
  useCallback,
  useLayoutEffect,
  useRef,
  useState,
  type ReactNode,
} from "react";
import ReactMarkdown, { type Components } from "react-markdown";
import remarkGfm from "remark-gfm";
import { Icon } from "./Icon";
import type { ChatPresentation } from "./plugins/types";
import { companionName, WhaleCompanion } from "./WhaleCompanion";
import styles from "./ChatPane.module.css";
import { MessageImages } from "./MessageImages";

const clockFormat = new Intl.DateTimeFormat("zh-CN", {
  hour: "2-digit",
  minute: "2-digit",
  hour12: false,
});
const timestampGapMs = 5 * 60_000;
const messageEase: [number, number, number, number] = [0.22, 1, 0.36, 1];
/** 距底部多少像素内算「跟着最新消息」：沿用原有阈值，控制跟随滚动与「回到最新消息」。 */
const FOLLOW_BOTTOM_PX = 72;

/** 对白区在哪个方向被内容截断：只有真正超出可视高度的方向才渐隐，短消息保持原样。 */
type EdgeFade = "none" | "top" | "bottom" | "both";

function edgeFade(pane: HTMLDivElement): EdgeFade {
  const top = pane.scrollTop > 1;
  const bottom = pane.scrollHeight - pane.scrollTop - pane.clientHeight > 1;
  if (top && bottom) return "both";
  if (top) return "top";
  return bottom ? "bottom" : "none";
}

function startOfDay(date: Date) {
  return new Date(
    date.getFullYear(),
    date.getMonth(),
    date.getDate(),
  ).getTime();
}
function formatTimestamp(iso: string) {
  const date = new Date(iso);
  if (!Number.isFinite(date.getTime())) return "";
  const now = new Date();
  const dayGap = Math.round((startOfDay(now) - startOfDay(date)) / 86_400_000);
  const clock = clockFormat.format(date);
  if (dayGap === 0) return clock;
  if (dayGap === 1) return `昨天 ${clock}`;
  if (date.getFullYear() === now.getFullYear())
    return `${date.getMonth() + 1}月${date.getDate()}日 ${clock}`;
  return `${date.getFullYear()}年${date.getMonth() + 1}月${date.getDate()}日 ${clock}`;
}

const markdownComponents: Components = {
  img: ({ alt }) => (
    <span className={styles.mediaPlaceholder}>
      [图片未加载{alt ? `：${alt}` : ""}]
    </span>
  ),
  a: ({ href, children }) =>
    href ? (
      <a
        href={href}
        target="_blank"
        rel="noopener noreferrer"
        referrerPolicy="no-referrer"
      >
        {children}
      </a>
    ) : (
      <span>{children}</span>
    ),
  table: ({ children }) => (
    <div
      className={styles.tableScroll}
      role="region"
      aria-label="表格"
      tabIndex={0}
    >
      <table>{children}</table>
    </div>
  ),
  pre: ({ children }) => <pre tabIndex={0}>{children}</pre>,
};

function Bubble({
  side,
  children,
}: {
  side: Message["role"];
  children: ReactNode;
}) {
  return (
    <>
      <Avatar
        size="var(--chat-avatar-size)"
        radius="var(--chat-avatar-radius)"
        classNames={{ root: styles.avatar, placeholder: styles.avatarIcon }}
        aria-hidden="true"
      >
        {side === "assistant" ? (
          <WhaleCompanion className={styles.avatarImage} />
        ) : (
          <Icon name="person" />
        )}
      </Avatar>
      <div className={styles.bubble}>{children}</div>
    </>
  );
}

type MessageWithImages = Message & { images?: readonly string[] };

const MessageRow = memo(function MessageRow({
  message,
  onImageLoad,
}: {
  message: Message;
  onImageLoad?: () => void;
}) {
  const reduceMotion = useReducedMotion();
  const { role, status, content } = message;
  const isAssistant = role === "assistant";
  const images = (message as MessageWithImages).images;
  return (
    <m.article
      className={styles.message}
      data-side={role}
      initial={reduceMotion ? false : { opacity: 0, y: 8, scale: 0.99 }}
      animate={{ opacity: 1, y: 0, scale: 1 }}
      transition={{ duration: 0.22, ease: messageEase }}
      data-testid={`${role}-message`}
      data-status={status}
      aria-label={isAssistant ? "助手消息" : "你的消息"}
    >
      <Bubble side={role}>
        {isAssistant ? (
          <>
            {content && (
              <div className={styles.markdown}>
                <ReactMarkdown
                  skipHtml
                  remarkPlugins={[remarkGfm]}
                  components={markdownComponents}
                >
                  {content}
                </ReactMarkdown>
              </div>
            )}
            {status === "stopped" && (
              <span className={styles.messageStatus}>已停止</span>
            )}
            {status === "failed" && (
              <span className={styles.messageStatus} data-error>
                生成失败
              </span>
            )}
            {status === "complete" && !content && (
              <span className={styles.messageStatus}>未收到回复文本</span>
            )}
          </>
        ) : (
          <div className={styles.userMessageContent}>
            {content && <div className={styles.userText}>{content}</div>}
            <MessageImages images={images} onImageLoad={onImageLoad} />
          </div>
        )}
      </Bubble>
    </m.article>
  );
});

interface ChatPaneProps {
  messages: readonly Message[];
  presentation?: ChatPresentation;
  loading: boolean;
  error: string | null;
  onRetry: () => void;
  view?: "list" | "dialogue" | "history";
}

function Welcome() {
  const reduceMotion = useReducedMotion();
  return (
    <m.article
      className={styles.message}
      data-side="assistant"
      aria-label="开场白"
      initial={reduceMotion ? false : { y: 4 }}
      animate={{ y: 0 }}
      transition={{ duration: 0.18, ease: messageEase }}
    >
      <Bubble side="assistant">
        <div className={styles.welcome}>
          <p>你好，我是{companionName}</p>
          <p>嗨，今天过得怎么样？想聊的话，我在听。</p>
        </div>
      </Bubble>
    </m.article>
  );
}

function buildTimeline(
  messages: readonly Message[],
  presentation?: ChatPresentation,
) {
  const extras = presentation?.timeline ?? [];
  // 空回复不占位：实时通话里她可以选择不出声（模型只回控制对象、没有正文），
  // 那条助手消息仍然落库，但界面上不该出现一个空气泡。
  const spoken = messages.filter(
    (message) =>
      message.role !== "assistant" ||
      message.content.trim() !== "" ||
      message.status === "streaming",
  );
  return [
    ...spoken.map((message, order) => ({
      kind: "message" as const,
      id: message.id,
      createdAt: message.createdAt,
      order,
      message,
    })),
    ...extras.map((extra, index) => ({
      kind: "extra" as const,
      id: extra.id,
      createdAt: extra.createdAt,
      order: messages.length + index,
      node: extra.node,
    })),
  ].sort((left, right) => {
    const leftTime = Date.parse(left.createdAt);
    const rightTime = Date.parse(right.createdAt);
    if (
      Number.isFinite(leftTime) &&
      Number.isFinite(rightTime) &&
      leftTime !== rightTime
    )
      return leftTime - rightTime;
    return left.order - right.order;
  });
}

/** 连续分条仍是同一次发言；遇到用户、通话或较早的消息就截断。 */
function currentDialogue(timeline: ReturnType<typeof buildTimeline>) {
  const latest = timeline.at(-1);
  if (latest?.kind !== "message" || latest.message.role !== "assistant") {
    return timeline.slice(-1);
  }
  const end = Date.parse(latest.createdAt);
  const boundary = timeline.findLastIndex(
    (item) =>
      item.kind !== "message" ||
      item.message.role !== "assistant" ||
      end - Date.parse(item.createdAt) >= timestampGapMs,
  );
  return timeline.slice(boundary + 1);
}

// Remounted by session id so scroll position never carries between conversations.
export function ChatPane({
  messages,
  presentation,
  loading,
  error,
  onRetry,
  view = "list",
}: ChatPaneProps) {
  const scrollport = useRef<HTMLDivElement>(null);
  const transcript = useRef<HTMLDivElement>(null);
  const followLatest = useRef(true);
  const [awayFromLatest, setAwayFromLatest] = useState(false);
  const [edge, setEdge] = useState<EdgeFade>("none");
  const dialogue = view === "dialogue";
  const timeline = buildTimeline(messages, presentation);
  const visible = dialogue ? currentDialogue(timeline) : timeline;
  const latest = timeline.at(-1);
  const lastUserId = messages.findLast(({ role }) => role === "user")?.id;
  const dialogueId = dialogue ? visible[0]?.id : undefined;
  const itemCount = visible.length;

  function scrollToLatest() {
    const pane = scrollport.current;
    if (pane) pane.scrollTop = pane.scrollHeight;
  }
  function syncEdgeFade() {
    const pane = scrollport.current;
    if (pane) setEdge(edgeFade(pane));
  }
  // 稳定引用：图片加载回调每次渲染都换新函数会让 MessageRow 的 memo 失效，
  // 长会话里每次滚动都要重渲染全部 markdown。这里只读 ref，不依赖渲染值。
  const handleMessageImageLoad = useCallback(() => {
    if (!followLatest.current || typeof window === "undefined") return;
    window.requestAnimationFrame(() => {
      const pane = scrollport.current;
      if (pane && followLatest.current) pane.scrollTop = pane.scrollHeight;
    });
  }, []);
  useLayoutEffect(() => {
    const pane = scrollport.current;
    if (!pane) return;
    // 切换会话或视图时先显示最新消息，避免移动端把尾部留在输入胶囊后面。
    // 用户随后仍可手动向上滚动阅读；流式增量继续跟随到底部。
    followLatest.current = true;
    setAwayFromLatest(false);
    pane.scrollTop = pane.scrollHeight;
    setEdge(edgeFade(pane));
  }, [dialogueId, lastUserId, view]);
  useLayoutEffect(() => {
    if (followLatest.current) scrollToLatest();
    syncEdgeFade();
  }, [messages, presentation]);
  useLayoutEffect(() => {
    const pane = scrollport.current;
    if (!pane || !transcript.current) return;
    const observer = new ResizeObserver(() => {
      if (followLatest.current) scrollToLatest();
      syncEdgeFade();
    });
    observer.observe(pane);
    observer.observe(transcript.current);
    return () => observer.disconnect();
  }, []);

  function handleScroll(pane: HTMLDivElement) {
    const distanceToBottom =
      pane.scrollHeight - pane.scrollTop - pane.clientHeight;
    const nearBottom = distanceToBottom < (dialogue ? 8 : FOLLOW_BOTTOM_PX);
    followLatest.current = nearBottom;
    setAwayFromLatest(!nearBottom);
    setEdge(edgeFade(pane));
  }

  return (
    <section
      className={styles.pane}
      id="conversation-messages"
      aria-label="对话消息"
      aria-busy={loading}
      data-view={view}
      data-speaker={dialogue && latest?.kind === "message" ? latest.message.role : undefined}
    >
      <div
        className={styles.scrollport}
        ref={scrollport}
        data-fade={dialogue ? edge : undefined}
        aria-live={dialogue ? "polite" : undefined}
        onScroll={(event) => handleScroll(event.currentTarget)}
        tabIndex={itemCount ? 0 : undefined}
      >
        <div
          className={itemCount ? styles.transcript : styles.emptyPane}
          ref={transcript}
        >
          {itemCount > 0 ? (
            visible.map((item, index) => {
              const previous = visible[index - 1];
              const time = Date.parse(item.createdAt);
              const showTime =
                !dialogue &&
                Number.isFinite(time) &&
                (!previous ||
                  time - Date.parse(previous.createdAt) >= timestampGapMs);
              return (
                <Fragment key={`${item.kind}-${item.id}`}>
                  {showTime && (
                    <time
                      className={styles.timestamp}
                      dateTime={item.createdAt}
                    >
                      {formatTimestamp(item.createdAt)}
                    </time>
                  )}
                  {item.kind === "message"
                    ? (presentation?.renderMessage?.(item.message) ?? (
                        <MessageRow
                          message={item.message}
                          onImageLoad={handleMessageImageLoad}
                        />
                      ))
                    : item.node}
                </Fragment>
              );
            })
          ) : loading ? (
            <div
              className={styles.loading}
              role="status"
              aria-label="正在读取会话"
            >
              <Skeleton height={44} width="45%" ml="auto" />
              <Skeleton height={14} width="74%" />
              <Skeleton height={14} width="55%" />
            </div>
          ) : error ? (
            <div className={styles.loadError} role="alert">
              <Icon name="alert" width="24" height="24" />
              <h2>无法打开这段对话</h2>
              <p>{error}</p>
              <Button variant="default" onClick={onRetry}>
                重新加载
              </Button>
            </div>
          ) : (
            <Welcome />
          )}
        </div>
      </div>
      {presentation?.overlay}
      {!dialogue && awayFromLatest && itemCount > 0 && (
        <Button
          className={styles.jump}
          variant="default"
          leftSection={<Icon name="down" width="16" height="16" />}
          onClick={() => {
            followLatest.current = true;
            setAwayFromLatest(false);
            scrollToLatest();
            scrollport.current?.focus({ preventScroll: true });
          }}
        >
          回到最新消息
        </Button>
      )}
    </section>
  );
}
