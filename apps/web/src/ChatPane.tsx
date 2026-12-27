import { Avatar, Button, Skeleton } from "@mantine/core";
import type { Message } from "@xder/contracts";
import { m, useReducedMotion } from "motion/react";
import {
  Fragment,
  memo,
  useCallback,
  useEffect,
  useLayoutEffect,
  useRef,
  useState,
  type CSSProperties,
  type ReactNode,
  type TouchEvent,
} from "react";
import ReactMarkdown, { type Components } from "react-markdown";
import remarkGfm from "remark-gfm";
import { ratioToPercent } from "./character/layout";
import { Icon } from "./Icon";
import type { ChatPresentation } from "./plugins/types";
import { companionName, WhaleCompanion } from "./WhaleCompanion";
import styles from "./ChatPane.module.css";

const clockFormat = new Intl.DateTimeFormat("zh-CN", {
  hour: "2-digit",
  minute: "2-digit",
  hour12: false,
});
const timestampGapMs = 5 * 60_000;
const messageEase: [number, number, number, number] = [0.22, 1, 0.36, 1];
/** 距底部多少像素内算「在底部」：回到这个范围才启动顶部渐隐的恢复计时。 */
const AT_BOTTOM_PX = 24;
/** 距底部多少像素内算「跟着最新消息」：沿用原有阈值，控制跟随滚动与「回到最新消息」。 */
const FOLLOW_BOTTOM_PX = 72;

/**
 * 顶部渐隐的恢复延迟（毫秒）：窄屏滚回底部后，稳定这么久才重新出现顶部渐隐。
 * 这段等待里的任何滚动都会取消本次恢复（见 handleScroll）。
 */
const FADE_RESTORE_DELAY_MS = 1500;
/** 顶部渐隐高度占消息区高度的比例：0.12 = 顶部 12% 逐渐透明。 */
const TOP_FADE_RATIO = 0.12;
/** 渐隐落点写成 CSS 变量交给样式表：比例只在这个文件里定义一次。 */
const fadeExtentStyle = {
  "--chat-top-fade-extent": ratioToPercent(TOP_FADE_RATIO),
} as CSSProperties;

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

const MessageRow = memo(function MessageRow({ message }: { message: Message }) {
  const reduceMotion = useReducedMotion();
  const { role, status, content } = message;
  const isAssistant = role === "assistant";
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
          <div className={styles.userText}>{content}</div>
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
  /**
   * 窄屏形态下铺在消息背后的角色立绘（App 传入 `chat.background` 槽位内容，
   * 由立绘插件自己渲染；宿主只负责这一层的位置和顶部渐隐）。
   * 传了就启用「背景水印 + 顶部渐隐」这套逻辑；不传则保持原来的纯消息列表。
   */
  backdrop?: ReactNode;
  /** 聊天区左滑进入小世界；不传就保持纯聊天。 */
  onOpenWorld?: () => void;
}

function Welcome() {
  return (
    <m.article
      className={styles.message}
      data-side="assistant"
      aria-label="开场白"
      initial={{ y: 4 }}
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

// Remounted by session id so scroll position never carries between conversations.
export function ChatPane({
  messages,
  presentation,
  loading,
  error,
  onRetry,
  backdrop,
  onOpenWorld,
}: ChatPaneProps) {
  const scrollport = useRef<HTMLDivElement>(null);
  // 左滑进入小世界：要求明显的横向手势且够快，避免和竖向滚动或长按选择打架。
  const swipeStart = useRef<{ x: number; y: number; at: number } | null>(null);
  const handleTouchStart = (event: TouchEvent<HTMLDivElement>) => {
    const touch = event.touches[0];
    if (!onOpenWorld || !touch) return;
    swipeStart.current = { x: touch.clientX, y: touch.clientY, at: Date.now() };
  };
  const handleTouchEnd = (event: TouchEvent<HTMLDivElement>) => {
    const start = swipeStart.current;
    swipeStart.current = null;
    const touch = event.changedTouches[0];
    if (!onOpenWorld || !start || !touch) return;
    const dx = touch.clientX - start.x;
    const dy = touch.clientY - start.y;
    if (dx <= -72 && Math.abs(dx) > Math.abs(dy) * 1.4 && Date.now() - start.at < 700) {
      onOpenWorld();
    }
  };
  const transcript = useRef<HTMLDivElement>(null);
  const followLatest = useRef(true);
  const [awayFromLatest, setAwayFromLatest] = useState(false);
  /*
   * 顶部渐隐状态机（只在窄屏背景态、即传了 backdrop 时生效）：
   * 1. 静止在底部 → 渐隐生效；
   * 2. 一旦离开底部 → 立即取消渐隐（CSS 的 off 侧不设过渡，所以是瞬时的）；
   * 3. 回到底部（距底 ≤ AT_BOTTOM_PX）→ 等 FADE_RESTORE_DELAY_MS 后才恢复；
   * 4. 这段等待里任何一次滚动都取消本次恢复，再按当前位置重新判断。
   */
  const hasBackdrop = backdrop !== undefined && backdrop !== null;
  const [canFade, setCanFade] = useState(false);
  const [topFade, setTopFade] = useState(true);
  const fadeRestoreTimer = useRef<number | null>(null);
  const cancelFadeRestore = useCallback(() => {
    if (fadeRestoreTimer.current === null) return;
    window.clearTimeout(fadeRestoreTimer.current);
    fadeRestoreTimer.current = null;
  }, []);
  // 卸载（切换会话时按 key 重挂）或改走宽屏形态时，清掉待恢复的计时器。
  useEffect(() => cancelFadeRestore, [cancelFadeRestore]);
  const lastUserId = messages.findLast(({ role }) => role === "user")?.id;
  const extras = presentation?.timeline ?? [];
  const timeline = [
    ...messages.map((message, order) => ({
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
  const itemCount = timeline.length;
  function scrollToLatest() {
    const pane = scrollport.current;
    if (pane) pane.scrollTop = pane.scrollHeight;
  }
  useLayoutEffect(() => {
    followLatest.current = true;
    setAwayFromLatest(false);
    scrollToLatest();
  }, [lastUserId]);
  useLayoutEffect(() => {
    if (followLatest.current) scrollToLatest();
  }, [messages, presentation]);
  useLayoutEffect(() => {
    const pane = scrollport.current;
    if (!pane || !transcript.current) return;
    const observer = new ResizeObserver(() => {
      if (followLatest.current) scrollToLatest();
      // 开场白和短对话没有滑出视口的旧消息，不应淡化最前面的文字。
      setCanFade(pane.scrollHeight - pane.clientHeight > AT_BOTTOM_PX);
    });
    observer.observe(pane);
    observer.observe(transcript.current);
    return () => observer.disconnect();
  }, []);
  // 形态切换（例如宽屏被拖成窄屏）时按当前滚动位置同步一次，
  // 别把宽屏留下的旧状态带进背景态。放在上面几个 effect 之后：
  // 挂载时先滚到最新消息，这里读到的才是真实位置。
  useLayoutEffect(() => {
    if (!hasBackdrop) return;
    const pane = scrollport.current;
    if (!pane) return;
    cancelFadeRestore();
    setTopFade(
      pane.scrollHeight - pane.scrollTop - pane.clientHeight <= AT_BOTTOM_PX,
    );
  }, [hasBackdrop, cancelFadeRestore]);

  function handleScroll(pane: HTMLDivElement) {
    const distanceToBottom =
      pane.scrollHeight - pane.scrollTop - pane.clientHeight;
    const nearBottom = distanceToBottom < FOLLOW_BOTTOM_PX;
    followLatest.current = nearBottom;
    setAwayFromLatest(!nearBottom);
    if (!hasBackdrop) return;
    // 任何一次滚动都先撤销待恢复的计时，再看要不要重新开始等。
    cancelFadeRestore();
    if (distanceToBottom > AT_BOTTOM_PX) {
      // 离开底部：立刻取消顶部渐隐，内容恢复完全不透明。
      setTopFade(false);
      return;
    }
    if (topFade) return;
    fadeRestoreTimer.current = window.setTimeout(() => {
      fadeRestoreTimer.current = null;
      setTopFade(true);
    }, FADE_RESTORE_DELAY_MS);
  }

  return (
    <section
      className={styles.pane}
      aria-label="对话消息"
      aria-busy={loading}
      style={hasBackdrop ? fadeExtentStyle : undefined}
    >
      {hasBackdrop && (
        // 装饰层：铺在消息背后，不接收指针事件、也不进无障碍树。
        <div className={styles.backdrop} aria-hidden="true">
          {backdrop}
        </div>
      )}
      <div
        className={styles.scrollport}
        ref={scrollport}
        data-backdrop={hasBackdrop ? "" : undefined}
        data-top-fade={
          hasBackdrop && canFade ? (topFade ? "on" : "off") : undefined
        }
        onScroll={(event) => handleScroll(event.currentTarget)}
        onTouchStart={handleTouchStart}
        onTouchEnd={handleTouchEnd}
        tabIndex={itemCount ? 0 : undefined}
      >
        <div
          className={itemCount ? styles.transcript : styles.emptyPane}
          ref={transcript}
        >
          {itemCount > 0 ? (
            timeline.map((item, index) => {
              const previous = timeline[index - 1];
              const time = Date.parse(item.createdAt);
              const showTime =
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
                        <MessageRow message={item.message} />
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
      {awayFromLatest && itemCount > 0 && (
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
