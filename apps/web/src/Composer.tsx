import { ActionIcon, Button, Textarea } from "@mantine/core";
import { useReducedMotion } from "@mantine/hooks";
import { messageLimit } from "@xder/contracts";
import { AnimatePresence, m } from "motion/react";
import { useEffect, useRef, useState, type Ref } from "react";
import { useComposerImages, type ComposerImageProps } from "./ComposerImages";
import { Icon } from "./Icon";
import type { ComposerExtension } from "./plugins/types";
import type { ChatPhase } from "./useChat";
import styles from "./Composer.module.css";

interface ComposerProps extends ComposerImageProps {
  inputRef: Ref<HTMLTextAreaElement>;
  draft: string;
  phase: ChatPhase;
  blocked: boolean;
  notice: string | null;
  onDraft: (value: string) => void;
  onSend: () => void;
  onStop: () => void;
  onDismiss: () => void;
  extension?: ComposerExtension;
}

const emptyExtension: ComposerExtension = {
  speechMode: false,
  speechDisabled: true,
  actions: [],
  actionsDisabled: true,
};

const phaseText: Record<ChatPhase, string> = {
  idle: "",
  creating: "正在新建对话…",
  submitting: "",
  streaming: "",
  delivering: "",
  stopping: "正在停止…",
};
const drawerEase: [number, number, number, number] = [0.22, 1, 0.36, 1];

export function Composer({
  inputRef,
  draft,
  images = [],
  onImagesChange,
  imageScope,
  phase,
  blocked,
  notice,
  onDraft,
  onSend,
  onStop,
  onDismiss,
  extension = emptyExtension,
}: ComposerProps) {
  const {
    speechMode,
    speechBar,
    onSpeechStart,
    speechDisabled,
    actions,
    actionsDisabled,
  } = extension;
  const composing = useRef(false);
  const shellRef = useRef<HTMLDivElement>(null);
  const plusRef = useRef<HTMLButtonElement>(null);
  const content = draft.trim();
  const attachments = useComposerImages({
    images,
    onImagesChange,
    imageScope,
    disabled: speechMode || blocked || phase !== "idle",
  });
  const hasImages = images.length > 0;
  const hasDraft = !!content || hasImages;
  const overLimit = content.length > messageLimit;
  const showCount = draft.length >= messageLimit * 0.9;
  const canSend =
    phase === "idle" &&
    !blocked &&
    hasDraft &&
    !overLimit &&
    attachments.valid &&
    !attachments.pending;
  const canStop = phase === "streaming" || phase === "stopping";
  const phaseLabel = attachments.pending
    ? "正在处理图片…"
    : !attachments.valid
      ? "图片格式或大小不符合要求，请移除后重试。"
      : phaseText[phase];
  const hasHint = Boolean(phaseLabel) || showCount;
  const [drawerOpen, setDrawerOpen] = useState(false);
  const reduceMotion = useReducedMotion();
  // WeChat-style: the plus only occupies the right slot while the draft is
  // empty and idle; typing or generating swaps that slot to send / stop.
  const hasActions = actions.length > 0;
  const plusVisible =
    hasActions &&
    (speechMode || (phase === "idle" && !hasDraft && !attachments.pending));
  const plusDisabled = actionsDisabled || (!speechMode && blocked);
  const drawerVisible = drawerOpen && plusVisible && !plusDisabled;

  useEffect(() => {
    setDrawerOpen(false);
  }, [speechMode]);

  useEffect(() => {
    if (!plusVisible || plusDisabled) setDrawerOpen(false);
  }, [plusVisible, plusDisabled]);

  useEffect(() => {
    if (!drawerVisible) return;
    const closeOutside = (event: PointerEvent) => {
      if (
        event.target instanceof Node &&
        !shellRef.current?.contains(event.target)
      )
        setDrawerOpen(false);
    };
    document.addEventListener("pointerdown", closeOutside);
    return () => document.removeEventListener("pointerdown", closeOutside);
  }, [drawerVisible]);

  function runAction(action: ComposerExtension["actions"][number]) {
    if (actionsDisabled || action.disabled) return;
    setDrawerOpen(false);
    action.onSelect();
  }

  const plusButton = (
    <button
      ref={plusRef}
      type="button"
      className={styles.plusButton}
      data-open={drawerVisible || undefined}
      aria-label={drawerVisible ? "收起功能面板" : "更多功能"}
      aria-expanded={drawerVisible}
      aria-controls={drawerVisible ? "composer-drawer" : undefined}
      title={drawerVisible ? "收起" : "更多功能"}
      disabled={plusDisabled}
      onClick={() => setDrawerOpen((open) => !open)}
    >
      <Icon name="plus" width="22" height="22" />
    </button>
  );

  return (
    <footer
      className={styles.footer}
      {...attachments.events}
      data-dragging={attachments.dragging || undefined}
      onKeyDown={(event) => {
        if (event.key === "Escape" && drawerVisible) {
          event.stopPropagation();
          setDrawerOpen(false);
          plusRef.current?.focus({ preventScroll: true });
        }
      }}
    >
      <div className={styles.shell} ref={shellRef}>
        {(attachments.error || notice) && (
          <div role="alert" className={styles.notice}>
            <Icon name="alert" width="18" height="18" />
            <span>{attachments.error || notice}</span>
            <ActionIcon
              size="var(--chat-target-sm)"
              variant="subtle"
              aria-label="关闭提示"
              onClick={attachments.error ? attachments.dismiss : onDismiss}
            >
              <Icon name="close" width="16" height="16" />
            </ActionIcon>
          </div>
        )}
        {speechMode ? (
          <div className={styles.voiceArea}>
            <div className={styles.voiceSlot}>{speechBar}</div>
            {hasActions && plusButton}
          </div>
        ) : (
          <>
            {attachments.previews}
            <div
              className={styles.hint}
              id="composer-hints"
              data-visible={hasHint || undefined}
            >
              {phaseLabel && <span role="status">{phaseLabel}</span>}
              {showCount && (
                <span
                  className={styles.count}
                  data-error={overLimit || undefined}
                >
                  {content.length.toLocaleString("zh-CN")} /{" "}
                  {messageLimit.toLocaleString("zh-CN")}
                </span>
              )}
              <span className={styles.srOnly}>
                Enter 发送，Shift 加 Enter 换行。回复可能不准确，请自行核实。
                {onImagesChange &&
                  "支持选择、粘贴或拖放图片，最多 4 张，压缩后单张不超过 512 KiB、合计不超过 2 MiB。"}
              </span>
              {onImagesChange && (
                <span role="status" className={styles.srOnly}>
                  已添加 {images.length} 张图片。
                </span>
              )}
            </div>
            <form
              className={styles.composer}
              data-voice-toggle={onSpeechStart ? "true" : undefined}
              aria-label="消息编辑器"
              aria-busy={
                attachments.pending ||
                phase === "creating" ||
                phase === "submitting"
              }
              onSubmit={(event) => {
                event.preventDefault();
                if (canSend && !composing.current) onSend();
              }}
            >
              {speechMode === false && onSpeechStart && (
                <button
                  type="button"
                  className={styles.toolButton}
                  aria-label="切换到语音输入"
                  title={
                    hasImages || attachments.pending
                      ? "请先发送或移除图片"
                      : "点按开始说话，再点停止并发送语音"
                  }
                  disabled={speechDisabled || hasImages || attachments.pending}
                  onClick={onSpeechStart}
                >
                  <Icon name="mic" width="21" height="21" />
                </button>
              )}
              <Textarea
                aria-label="输入消息"
                aria-describedby="composer-hints"
                aria-invalid={overLimit || undefined}
                placeholder="想说点什么…"
                ref={inputRef}
                value={draft}
                classNames={{ root: styles.field, input: styles.input }}
                autosize
                minRows={1}
                maxRows={6}
                readOnly={phase === "creating"}
                onFocus={() => setDrawerOpen(false)}
                onChange={(event) => onDraft(event.currentTarget.value)}
                onCompositionStart={() => {
                  composing.current = true;
                }}
                onCompositionEnd={() => {
                  composing.current = false;
                }}
                onBlur={() => {
                  composing.current = false;
                }}
                onKeyDown={(event) => {
                  if (
                    event.key !== "Enter" ||
                    event.shiftKey ||
                    event.altKey ||
                    event.ctrlKey ||
                    event.metaKey ||
                    composing.current ||
                    event.nativeEvent.isComposing ||
                    event.nativeEvent.keyCode === 229
                  )
                    return;
                  event.preventDefault();
                  if (!event.repeat && canSend)
                    event.currentTarget.form?.requestSubmit();
                }}
              />
              {attachments.picker}
              {canStop ? (
                <Button
                  type="button"
                  aria-label="停止生成"
                  title="停止生成"
                  className={styles.stop}
                  disabled={phase === "stopping"}
                  variant="default"
                  onClick={onStop}
                >
                  <Icon name="stop" width="16" height="16" />
                </Button>
              ) : plusVisible ? (
                plusButton
              ) : (
                <Button
                  type="submit"
                  aria-label="发送"
                  title="发送"
                  className={styles.send}
                  disabled={!canSend}
                >
                  <Icon name="send" width="20" height="20" />
                </Button>
              )}
            </form>
          </>
        )}
        <AnimatePresence initial={false}>
          {drawerVisible && (
            <m.div
              key="composer-drawer"
              id="composer-drawer"
              className={styles.drawer}
              role="region"
              aria-label="更多功能"
              initial={{ height: 0, opacity: reduceMotion ? 1 : 0 }}
              animate={{ height: "auto", opacity: 1 }}
              exit={{ height: 0, opacity: reduceMotion ? 1 : 0 }}
              transition={{
                duration: reduceMotion ? 0 : 0.2,
                ease: drawerEase,
              }}
            >
              <div className={styles.drawerGrid}>
                {actions.map((action) => (
                  <button
                    key={action.id}
                    type="button"
                    className={styles.drawerItem}
                    disabled={actionsDisabled || action.disabled}
                    onClick={() => runAction(action)}
                  >
                    <span className={styles.drawerIcon}>
                      <Icon name={action.icon} width="24" height="24" />
                    </span>
                    <span className={styles.drawerLabel}>{action.label}</span>
                  </button>
                ))}
              </div>
            </m.div>
          )}
        </AnimatePresence>
      </div>
    </footer>
  );
}
