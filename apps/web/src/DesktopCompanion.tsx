import { TextInput, UnstyledButton } from "@mantine/core";
import { useMediaQuery } from "@mantine/hooks";
import { messageLimit } from "@xder/contracts";
import { AnimatePresence, m, useReducedMotion } from "motion/react";
import { useCallback, useEffect, useLayoutEffect, useRef, useState } from "react";
import type { ComponentProps, PointerEvent, ReactNode } from "react";
import { readDesktopBridge } from "./desktopBridge";
import { useDesktopRemote } from "./desktopCompanionChannel";
import type { DesktopCommand, DesktopSpeech } from "./desktopCompanionChannel";
import { Icon } from "./Icon";
import { toSpeakable } from "./plugins/voice/voiceText";
import {
  CharacterStageVisualProvider,
  useCharacterStageVisualState,
} from "./plugins/live2d/stageContext";
import styles from "./DesktopCompanion.module.css";

function Control({
  label, icon, reason, tone, hint, ...events
}: {
  label: string;
  icon: ComponentProps<typeof Icon>["name"];
  reason?: string;
  tone?: "primary" | "danger" | "recording";
  hint?: string;
} & Pick<ComponentProps<"button">, "onClick" | "onPointerDown" | "onKeyDown" | "onKeyUp" | "onBlur">) {
  return (
    <UnstyledButton
      type="button"
      className={styles.control}
      data-tone={tone}
      data-tip={reason ?? hint ?? label}
      aria-label={label}
      aria-disabled={!!reason}
      aria-description={reason ?? hint}
      {...(reason ? {} : events)}
    >
      <Icon name={icon} width="18" height="18" />
    </UnstyledButton>
  );
}

// 只在标点、长句的停顿或字数上限处分页。追加文字不会重新均分之前的句子。
function captionLines(text: string, limit: number) {
  const chars = Array.from(toSpeakable(text) || text.trim());
  const lines: string[] = [];
  let start = 0;
  for (let i = 0; i < chars.length; i++) {
    const char = chars[i]!;
    const size = i - start + 1;
    const pause = /[。！？!?…；;]/.test(char) ||
      (char === "." && !/[a-zA-Z0-9]/.test(chars[i + 1] ?? ""));
    if (!pause && size < limit && !(size >= limit / 2 && /[，,、：: ]/.test(char))) continue;
    while (/[。！？!?…」』）】)”’]/.test(chars[i + 1] ?? "")) i++;
    lines.push(chars.slice(start, i + 1).join("").trim());
    start = i + 1;
  }
  lines.push(chars.slice(start).join("").trim());
  return lines.filter(Boolean);
}

function SpeechBubble({ speech }: { speech: DesktopSpeech | null }) {
  const reduceMotion = useReducedMotion();
  const compact = useMediaQuery("(max-height: 379px)");
  const [caption, setCaption] = useState("");
  const cursor = useRef<{
    id: string;
    index: number;
    since: number;
    fallback?: string[];
  } | null>(null);
  const id = speech?.id;
  const text = speech?.text;
  const durationMs = speech?.durationMs;

  // 唇形帧也会带回同一份字幕；只在正文、时长或轮次变化时重新安排计时。
  useEffect(() => {
    if (id && cursor.current?.id !== id) {
      cursor.current = { id, index: 0, since: performance.now() };
    }
    const position = cursor.current;
    if (!position) return;
    function clear() {
      cursor.current = null;
      setCaption("");
    }
    // 纯文字回退只短暂出现在快照中；音频正常结束或被打断则不再推进。
    const lines = text ? captionLines(text, compact ? 14 : 28) : position.fallback ?? [];
    if (!lines.length) {
      const timer = window.setTimeout(clear, 1800);
      return () => window.clearTimeout(timer);
    }
    if (durationMs === 0) position.fallback = lines;
    position.index = Math.min(position.index, lines.length - 1);
    // 首次拿到时长时，音频可能已经流式播过一部分。只分配剩余句子的时间。
    const weights = lines.map((line) => Math.max(4, Array.from(line).length + 2));
    const weight = weights.slice(position.index).reduce((sum, n) => sum + n, 0);
    const unit = durationMs && durationMs > 0 ? durationMs / weight : 0;
    let timer: number | undefined;
    const show = () => {
      const { index, since } = position;
      setCaption(lines[index]!);
      if (index + 1 >= lines.length) {
        if (!text) timer = window.setTimeout(clear, 1800);
        return;
      }
      const delay = unit
        ? unit * weights[index]!
        : Math.max(850, weights[index]! * 165) - (performance.now() - since);
      timer = window.setTimeout(() => {
        position.index++;
        position.since = performance.now();
        show();
      }, Math.max(0, delay));
    };
    show();
    return () => window.clearTimeout(timer);
  }, [id, text, durationMs, compact]);

  return (
    <AnimatePresence>
      {caption && (
        <m.div
          key="speech"
          className={styles.speech}
          role="status"
          initial={reduceMotion ? false : { opacity: 0 }}
          animate={{ opacity: 1 }}
          exit={{ opacity: 0 }}
          transition={{ duration: reduceMotion ? 0 : 0.16 }}
        >
          <div className={styles.speechText}>{caption}</div>
        </m.div>
      )}
    </AnimatePresence>
  );
}

// 麦克风和拖动共用一个手势所有者；先摘掉手势再结束，避免 pointerup 后的
// lostpointercapture 二次提交。松手不等待 holdStart 回执，主窗按消息顺序处理。
function useGestures(
  send: ReturnType<typeof useDesktopRemote>["send"],
  report: (message: string | null) => void,
) {
  type Mode = "hold" | "drag";
  const [mode, setMode] = useState<Mode | null>(null);
  const active = useRef<{ mode: Mode; id: number | string } | null>(null);

  const end = useCallback((cancel: boolean, id?: number | string) => {
    const current = active.current;
    if (!current || (id !== undefined && current.id !== id)) return;
    active.current = null;
    setMode(null);
    if (current.mode === "drag") {
      readDesktopBridge()?.dragCompanion?.("end");
    } else if (cancel) {
      void send({ type: "holdCancel" }).catch(() => false);
    } else {
      void send({ type: "holdEnd" }).catch(() => false).then((ok) => {
        if (!ok && !active.current) report("未能发送语音，请再试一次");
      });
    }
  }, [report, send]);

  useLayoutEffect(() => {
    const abort = () => end(true);
    const escape = (event: KeyboardEvent) => {
      if (event.key === "Escape") abort();
    };
    window.addEventListener("blur", abort);
    window.addEventListener("keydown", escape);
    return () => {
      window.removeEventListener("blur", abort);
      window.removeEventListener("keydown", escape);
      abort();
    };
  }, [end]);

  function start(kind: Mode, id: number | string) {
    if (active.current) return;
    const gesture = { mode: kind, id };
    active.current = gesture;
    setMode(kind);
    if (kind === "drag") {
      readDesktopBridge()?.dragCompanion?.("start");
      return;
    }
    report(null);
    void send({ type: "holdStart" }).catch(() => false).then((ok) => {
      if (!ok && active.current === gesture) {
        end(true);
        report("麦克风暂不可用");
      }
    });
  }

  function capture(event: PointerEvent<HTMLElement>, kind: Mode) {
    if (event.button !== 0 || !event.isPrimary || active.current) return;
    event.preventDefault();
    event.currentTarget.setPointerCapture(event.pointerId);
    start(kind, event.pointerId);
  }

  return {
    mode,
    capture,
    end,
    start,
    move(event: PointerEvent) {
      if (active.current?.mode === "drag" && active.current.id === event.pointerId)
        readDesktopBridge()?.dragCompanion?.("move");
    },
  };
}

export function DesktopCompanion({ children }: { children: ReactNode }) {
  const { snapshot, send } = useDesktopRemote();
  const idleVisual = useCharacterStageVisualState();
  const [writing, setWriting] = useState(false);
  const [draft, setDraft] = useState("");
  const composing = useRef(false);
  const [pending, setPending] = useState(false);
  const [error, setError] = useState<string | null>(null);

  const call = snapshot?.call;
  const phase = snapshot?.voicePhase ?? "off";
  const recording = snapshot?.recording;
  const replying = phase === "thinking" || phase === "speaking";
  const { mode, capture, start, move, end } = useGestures(send, setError);
  const holding = mode === "hold";
  const dragging = mode === "drag";
  useLayoutEffect(() => {
    if (holding && (!snapshot || call)) end(true);
  }, [holding, snapshot, call, end]);

  const notice = snapshot?.notice;
  useEffect(() => {
    if (notice) setError(notice);
  }, [notice]);
  useEffect(() => {
    if (!error) return;
    const timer = window.setTimeout(() => setError(null), 4000);
    return () => window.clearTimeout(timer);
  }, [error]);

  const waiting = pending ? "正在等待主窗口确认" : !snapshot ? "正在连接主窗口" : undefined;
  function blocked(available: boolean | undefined, hint: string) {
    if (waiting || available) return waiting;
    return snapshot?.busy ? "请等待当前操作结束" : hint;
  }
  const noText = blocked(snapshot?.canText, "请检查主窗口的聊天状态");
  const text = draft.trim();
  const overLimit = text.length > messageLimit ? `消息不能超过 ${messageLimit} 字` : undefined;
  const noSubmit = noText ?? overLimit ?? (!text ? "请先输入消息" : undefined);
  const editing = writing && !call && phase === "off";
  const alert = error ?? (editing ? overLimit : null);

  async function request(command: DesktopCommand) {
    if (pending) return;
    setPending(true);
    setError(null);
    const accepted = await send(command).catch(() => false);
    setPending(false);
    if (!accepted) {
      setError("主窗口未确认，请检查聊天状态后重试");
    } else if (command.type === "text") {
      setDraft("");
      setWriting(false);
    }
  }

  function cancel() {
    if (pending) return;
    setWriting(false);
    setError(null);
  }

  let controls: ReactNode;
  let status: string | undefined;
  if (call && !holding) {
    status = call.status;
    controls = (
      <div className={styles.actions} key="call">
        <Control
          label={call.muted ? "取消静音" : "静音"}
          icon={call.muted ? "micOff" : "mic"}
          reason={waiting ?? (!call.canMute ? "当前通话状态不能切换静音" : undefined)}
          onClick={() => void request({ type: "mute" })}
        />
        <Control label="挂断" icon="phone" tone="danger" reason={waiting}
          onClick={() => void request({ type: "hangUp" })} />
      </div>
    );
  } else if (phase !== "off" && !holding) {
    // 主窗本来就在语音模式时仍能完成录音、打断或退出，不再显示语音面板。
    status = {
      starting: "正在准备麦克风…",
      listening: recording ? "正在录音" : "语音输入",
      transcribing: "正在识别…",
      thinking: "正在思考…",
      speaking: undefined,
    }[phase];
    controls = (
      <div className={styles.actions} key="voice">
        {(replying || phase === "listening") && (
          <Control
            label={replying ? "打断回复" : recording ? "发送语音" : "开始录音"}
            icon={replying || recording ? "stop" : "mic"}
            tone={recording ? "recording" : undefined}
            reason={waiting}
            onClick={() => void request({
              type: replying ? "interrupt" : recording ? "finish" : "record",
            })}
          />
        )}
        <Control label="退出语音" icon="close" reason={waiting}
          onClick={() => void request({ type: "leaveVoice" })} />
      </div>
    );
  } else if (editing) {
    controls = (
      <div className={styles.editor} key="editor">
        <Control label="取消输入" icon="close" reason={pending ? waiting : undefined} onClick={cancel} />
        <TextInput
          variant="unstyled"
          autoFocus
          autoComplete="off"
          aria-label="输入消息"
          placeholder="想说点什么…"
          enterKeyHint="send"
          value={draft}
          readOnly={pending}
          onChange={(event) => setDraft(event.currentTarget.value)}
          onCompositionStart={() => { composing.current = true; }}
          onCompositionEnd={() => { composing.current = false; }}
          onBlur={() => { composing.current = false; }}
          onKeyDown={(event) => {
            if (
              composing.current ||
              event.nativeEvent.isComposing ||
              event.nativeEvent.keyCode === 229
            ) return;
            if (event.key === "Escape") cancel();
            if (event.key !== "Enter") return;
            event.preventDefault();
            if (!event.repeat && !noSubmit) void request({ type: "text", text });
          }}
        />
        <Control label="发送消息" icon="send" tone="primary" reason={noSubmit}
          onClick={() => void request({ type: "text", text })} />
      </div>
    );
  } else {
    if (holding) status = recording ? "录音中 · 松开发送" : "正在准备麦克风…";
    const noMic = !snapshot ? "正在连接主窗口"
      : snapshot.canVoice ? undefined
      : snapshot.busy ? "请等待当前操作结束" : "请检查语音聊天配置";
    controls = (
      <div key="shortcuts" className={styles.actions} data-idle={!holding || undefined}>
        <Control label="输入文本" icon="keyboard" reason={noText}
          onClick={() => { setError(null); setWriting(true); }} />
        <Control
          label="语音聊天"
          icon="mic"
          hint="按住说话，松开发送"
          tone={holding ? "recording" : undefined}
          reason={holding ? undefined : noMic}
          onPointerDown={(event) => capture(event, "hold")}
          onKeyDown={(event) => {
            if (event.key !== " " && event.key !== "Enter") return;
            event.preventDefault();
            if (!event.repeat) start("hold", event.key);
          }}
          onKeyUp={(event) => end(false, event.key)}
          onBlur={() => { if (holding) end(true); }}
        />
        <Control
          label="实时通话"
          icon="phone"
          reason={blocked(snapshot?.canCall, "请检查实时通话配置")}
          onClick={() => void request({ type: "call" })}
        />
      </div>
    );
  }

  return (
    <CharacterStageVisualProvider value={snapshot?.visual ?? idleVisual}>
      {children}
      <div
        className={styles.companion}
        data-companion-ui
        data-mantine-color-scheme="light"
        data-mode={mode ?? undefined}
        onPointerUp={(event) => end(false, event.pointerId)}
        onPointerCancel={(event) => end(true, event.pointerId)}
        onLostPointerCapture={(event) => end(true, event.pointerId)}
      >
        <div
          className={styles.grip}
          aria-hidden="true"
          onPointerDown={(event) => capture(event, "drag")}
          onPointerMove={move}
        />
        <section aria-label="桌面陪伴" inert={dragging}>
          {controls}
          {(alert || status) && (
            <div className={styles.badge} role={alert ? "alert" : "status"}
              data-raised={editing || undefined} title={alert ?? status}>
              {alert ?? status}
            </div>
          )}
        </section>
        <SpeechBubble speech={snapshot?.speech ?? null} />
      </div>
    </CharacterStageVisualProvider>
  );
}
