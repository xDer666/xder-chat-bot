import { Avatar, Modal } from "@mantine/core";
import type { Message, VoiceCallRecord } from "@xder/contracts";
import { m, useReducedMotion } from "motion/react";
import {
  memo,
  useEffect,
  useRef,
  type CSSProperties,
  type ReactNode,
} from "react";
import ReactMarkdown, { type Components } from "react-markdown";
import remarkGfm from "remark-gfm";
import { Icon } from "../../Icon";
import { companionName, WhaleCompanion } from "../../WhaleCompanion";
import { clearLiveSpokenReply } from "./voiceLivePlayback";
import { useVoicePlaybackState, type VoicePlayback } from "./voicePlayback";
import styles from "../../ChatPane.module.css";

// Voice-specific rows and modal. These are bundled native plugin UI, not data
// received from an MCP server; they reuse the host theme classes for visual parity.
const clockFormat = new Intl.DateTimeFormat("zh-CN", {
  hour: "2-digit",
  minute: "2-digit",
  hour12: false,
});
const messageEase: [number, number, number, number] = [0.22, 1, 0.36, 1];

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

function formatCallDuration(durationMs: number) {
  const seconds = Math.max(0, Math.round(durationMs / 1000));
  const minutes = Math.floor(seconds / 60);
  return `${String(minutes).padStart(2, "0")}:${String(seconds % 60).padStart(2, "0")}`;
}

function callRecordMeta(call: VoiceCallRecord) {
  switch (call.status) {
    case "ringing":
      return "正在呼叫…";
    case "active":
      return "通话中…";
    case "completed":
      return formatCallDuration(call.durationMs);
    case "cancelled":
      return "已取消";
    case "declined":
      return "对方已拒绝";
    case "missed":
      return "未接通";
  }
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
  above,
  compact = false,
  children,
}: {
  side: Message["role"];
  above?: string;
  compact?: boolean;
  children: ReactNode;
}) {
  const bubble = (
    <div
      className={
        compact ? `${styles.bubble} ${styles.voiceBubble}` : styles.bubble
      }
    >
      {children}
    </div>
  );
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
      {above ? (
        <div className={styles.bubbleColumn}>
          <span className={styles.voiceSpeaker}>{above}</span>
          {bubble}
        </div>
      ) : (
        bubble
      )}
    </>
  );
}

const voiceBarHeights = [
  0.42, 0.66, 0.9, 0.56, 0.78, 1, 0.5, 0.72, 0.94, 0.6, 0.82, 0.46, 0.64, 0.88,
  0.7, 0.52, 0.96, 0.74, 0.58, 0.84, 1, 0.48, 0.7, 0.36,
];

function VoiceBars({ active, quiet }: { active: boolean; quiet?: boolean }) {
  return (
    <span
      className={styles.voiceBars}
      data-playing={active || undefined}
      data-quiet={quiet || undefined}
      aria-hidden="true"
    >
      {voiceBarHeights.map((height, index) => (
        <span key={index} style={{ height: `${Math.round(height * 100)}%` }} />
      ))}
    </span>
  );
}

function VoiceBubble({
  message,
  playback,
}: {
  message: Message;
  playback: VoicePlayback;
}) {
  const audio = message.audio;
  const seekInput = useRef<HTMLInputElement>(null);
  const draggingSeek = useRef(false);
  const pressRef = useRef<{
    x: number;
    y: number;
    moved: boolean;
    wasActive: boolean;
  } | null>(null);
  const state = useVoicePlaybackState(
    playback,
    message.id,
    audio?.durationMs ?? 0,
  );
  const durationMs = state.durationMs || audio?.durationMs || 0;
  const durationSeconds = Math.max(0.1, durationMs / 1000);
  useEffect(() => {
    const input = seekInput.current;
    if (!input || draggingSeek.current) return;
    const next = Math.min(durationSeconds, state.positionMs / 1000);
    if (Number(input.value) !== next) input.value = String(next);
  }, [durationSeconds, state.positionMs]);
  if (!audio) return null;
  const seconds = Math.max(1, Math.round(durationSeconds));
  const active = state.status === "loading" || state.status === "playing";
  const target = {
    messageId: message.id,
    audioId: audio.id,
    durationMs: audio.durationMs,
  };
  const progress = Math.min(
    100,
    Math.max(0, (state.positionMs / (durationMs || 1)) * 100),
  );
  const seekStyle = {
    "--voice-progress": `${progress}%`,
  } as CSSProperties;
  function finishSeekDrag(cancelled: boolean) {
    if (!draggingSeek.current) return;
    draggingSeek.current = false;
    const press = pressRef.current;
    pressRef.current = null;
    const input = seekInput.current;
    if (!input) return;
    const latest = playback.getSnapshot(message.id, target.durationMs);
    input.value = String(Math.min(durationSeconds, latest.positionMs / 1000));
    if (cancelled || !press) return;
    if (!press.moved) {
      // A plain tap plays this message from the beginning; tapping it again
      // while it is playing stops and rewinds. A press-and-slide is a seek
      // gesture instead (handled below), never a tap.
      if (press.wasActive) playback.toggle(target);
      else void playback.playFromStart(target);
      return;
    }
    // Dragging while playing keeps playing; choosing a region while stopped
    // starts playback from that selected position once the pointer is released.
    if (!press.wasActive && latest.status === "paused") playback.toggle(target);
  }
  return (
    <div className={styles.voiceMessage}>
      <div className={styles.voiceRow}>
        <span className={styles.voiceWave} style={seekStyle}>
          <VoiceBars active={active} quiet />
          <span className={styles.voiceWaveFill} aria-hidden="true">
            <VoiceBars active={active} />
          </span>
          <input
            type="range"
            className={styles.voiceWaveSeek}
            min={0}
            max={durationSeconds}
            step={0.05}
            defaultValue={0}
            ref={seekInput}
            aria-label={`语音播放进度，共 ${seconds} 秒，点按播放或暂停`}
            aria-valuetext={`${Math.round(state.positionMs / 1000)} 秒，共 ${seconds} 秒`}
            title="点按播放或暂停；左右滑动选择播放位置"
            onPointerDown={(event) => {
              draggingSeek.current = true;
              pressRef.current = {
                x: event.clientX,
                y: event.clientY,
                moved: false,
                wasActive: active,
              };
            }}
            onPointerMove={(event) => {
              const press = pressRef.current;
              if (!press || press.moved) return;
              if (
                Math.abs(event.clientX - press.x) > 4 ||
                Math.abs(event.clientY - press.y) > 4
              )
                press.moved = true;
            }}
            onPointerUp={() => finishSeekDrag(false)}
            onPointerCancel={() => finishSeekDrag(true)}
            onBlur={() => finishSeekDrag(true)}
            onKeyDown={(event) => {
              if (event.key === " " || event.key === "Enter") {
                event.preventDefault();
                playback.toggle(target);
              }
            }}
            onChange={(event) => {
              playback.seek(target, Number(event.currentTarget.value) * 1000);
            }}
          />
        </span>
        <span className={styles.voiceDuration}>{seconds}″</span>
      </div>
      {message.content.trim() && (
        <div className={styles.voiceTranscript} role="group" aria-label="文字转写">
          <span className={styles.voiceTranscriptLabel} aria-hidden="true">
            文字转写
          </span>
          <span className={styles.voiceTranscriptText}>{message.content}</span>
        </div>
      )}
      {state.status === "error" && (
        <span className={styles.voiceStatus} data-error>
          播放失败，点按重试
        </span>
      )}
      {state.status === "blocked" && (
        <span className={styles.voiceStatus}>点按播放</span>
      )}
      {message.status === "stopped" && (
        <span className={styles.voiceStatus}>已打断</span>
      )}
      {message.status === "failed" && (
        <span className={styles.voiceStatus} data-error>
          生成失败
        </span>
      )}
    </div>
  );
}

export const VoiceMessageRow = memo(function VoiceMessageRow({
  message,
  playback,
}: {
  message: Message;
  playback: VoicePlayback;
}) {
  const { role, status, content } = message;
  const reduceMotion = useReducedMotion();
  const isAssistant = role === "assistant";
  const isVoice = message.audio !== undefined;
  // 音频真正落库之后，流式朗读的无时长占位条就该退休了：这一刻渲染的已经是
  // 带时长、可拖动的真语音条，顺手把「正在朗读」的标记清掉。
  // clearLiveSpokenReply 只清当前那一条，其它语音条走到这里是空操作。
  useEffect(() => {
    if (message.audio) clearLiveSpokenReply(message.id);
  }, [message.audio, message.id]);
  // The speaker caption sits outside the outgoing bubble, above it, like a
  // sender name; assistant voice messages never carry one.
  const speaker =
    !isAssistant && isVoice && message.speakerId
      ? message.speakerName || "熟悉的声音"
      : "";
  return (
    <m.article
      className={styles.message}
      data-side={role}
      initial={reduceMotion ? false : { opacity: 0, y: 8, scale: 0.99 }}
      animate={{ opacity: 1, y: 0, scale: 1 }}
      transition={{ duration: 0.22, ease: messageEase }}
      data-testid={`${role}-message`}
      data-status={status}
      data-speaker={speaker || undefined}
      aria-label={isAssistant ? "助手消息" : "你的消息"}
    >
      <Bubble side={role} above={speaker || undefined} compact={isVoice}>
        {isVoice ? (
          <VoiceBubble message={message} playback={playback} />
        ) : isAssistant ? (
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

/**
 * 流式朗读期间的占位语音条：音频还没落库，时长未知，所以只有跳动的波形和
 * 「正在朗读」，不显示秒数、也没有可拖动的进度——进度未知就不该画出一个
 * 假的百分比。音频一到（message.audio 存在）就换回 VoiceMessageRow。
 * 样式全部复用入口处的既有语音条规则，只是少了时长和 seek 层。
 */
export const VoiceLiveRow = memo(function VoiceLiveRow({
  message,
}: {
  message: Message;
}) {
  const reduceMotion = useReducedMotion();
  return (
    <m.article
      className={styles.message}
      data-side={message.role}
      data-live="true"
      initial={reduceMotion ? false : { opacity: 0, y: 8, scale: 0.99 }}
      animate={{ opacity: 1, y: 0, scale: 1 }}
      transition={{ duration: 0.22, ease: messageEase }}
      data-testid="voice-live-reply"
      data-status={message.status}
      aria-label="助手消息，正在朗读"
    >
      <Bubble side={message.role} compact>
        <div className={styles.voiceMessage}>
          <div className={styles.voiceRow}>
            <span className={styles.voiceWave}>
              <VoiceBars active />
            </span>
            <span className={styles.voiceDuration}>正在朗读</span>
          </div>
        </div>
      </Bubble>
    </m.article>
  );
});

export const CallRecordRow = memo(function CallRecordRow({
  call,
  onOpen,
}: {
  call: VoiceCallRecord;
  onOpen: () => void;
}) {
  const meta = callRecordMeta(call);
  const reduceMotion = useReducedMotion();
  return (
    <m.article
      className={styles.callRecord}
      data-status={call.status}
      initial={reduceMotion ? false : { opacity: 0, y: 8, scale: 0.99 }}
      animate={{ opacity: 1, y: 0, scale: 1 }}
      transition={{ duration: 0.22, ease: messageEase }}
      data-testid="voice-call-record"
      aria-label="语音通话记录"
    >
      <button
        type="button"
        className={styles.callBubble}
        onClick={onOpen}
        aria-label={`语音通话，${meta}${call.clips.length ? "，点按查看语音条" : ""}`}
      >
        <span className={styles.callIcon} aria-hidden="true">
          <Icon name="phone" width="18" height="18" />
        </span>
        <span className={styles.callCopy}>
          <span className={styles.callTitle}>语音通话</span>
          <span className={styles.callMeta}>{meta}</span>
        </span>
        {call.clips.length > 0 && (
          <span className={styles.callChevron} aria-hidden="true">
            <Icon name="next" width="16" height="16" />
          </span>
        )}
      </button>
    </m.article>
  );
});

export function VoiceCallDetail({
  call,
  playback,
  onClose,
}: {
  call: VoiceCallRecord;
  playback: VoicePlayback;
  onClose: () => void;
}) {
  const meta = callRecordMeta(call);
  const reduceMotion = useReducedMotion();
  const summary = call.status === "completed" ? `通话时长 ${meta}` : meta;
  return (
    <Modal
      opened
      onClose={onClose}
      title="语音通话详情"
      transitionProps={{ duration: reduceMotion ? 0 : 200 }}
      closeButtonProps={{ "aria-label": "关闭通话详情" }}
      centered
      size="md"
      radius="lg"
      classNames={{
        content: styles.callDetailModal,
        header: styles.callDetailHeader,
        body: styles.callDetailBody,
        title: styles.callDetailTitle,
      }}
    >
      <div className={styles.callDetailSummary} data-status={call.status}>
        <span className={styles.callDetailIcon} aria-hidden="true">
          <Icon name="phone" width="20" height="20" />
        </span>
        <div className={styles.callDetailCopy}>
          <strong>语音通话</strong>
          <span>
            {summary} · {formatTimestamp(call.startedAt)}
          </span>
        </div>
      </div>
      {call.clips.length > 0 ? (
        <div className={styles.callClipList} aria-label="通话语音条记录">
          {call.clips.map((clip) => {
            const message: Message = {
              id: clip.id,
              role: clip.role,
              content: "",
              status: "complete",
              createdAt: clip.createdAt,
              audio: clip.audio,
            };
            const when = new Date(clip.createdAt);
            const clock = Number.isFinite(when.getTime())
              ? clockFormat.format(when)
              : "";
            return (
              <div
                key={clip.id}
                className={styles.callClipRow}
                data-side={clip.role}
                data-testid="voice-call-clip"
              >
                <div className={styles.callClipMeta}>
                  <span>
                    {clip.role === "user"
                      ? clip.speakerName ||
                        (clip.speakerId ? "熟悉的声音" : "你")
                      : companionName}
                  </span>
                  {clip.kind === "greeting" && (
                    <span className={styles.callClipTag}>开场白</span>
                  )}
                  <time dateTime={clip.createdAt}>{clock}</time>
                </div>
                <div
                  className={`${styles.bubble} ${styles.voiceBubble} ${styles.callClipBubble}`}
                >
                  <VoiceBubble message={message} playback={playback} />
                </div>
              </div>
            );
          })}
        </div>
      ) : (
        <p className={styles.callDetailEmpty}>
          {call.status === "completed"
            ? "这次通话没有找到可播放的语音条。"
            : "这次通话没有接通，没有语音条记录。"}
        </p>
      )}
    </Modal>
  );
}
