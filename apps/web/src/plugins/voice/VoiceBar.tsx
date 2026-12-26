import { Icon } from "../../Icon";
import type { VoicePhase } from "./useVoiceChat";
import styles from "./VoiceBar.module.css";

interface VoiceBarProps {
  phase: VoicePhase;
  inputOpen: boolean;
  recording: boolean;
  notice: string | null;
  onLeave: () => void;
  onStartRecording: () => void;
  onFinishRecording: () => void;
  onBargeIn: () => void;
  onInterrupt: () => void;
  onDismiss: () => void;
}

export function VoiceBar({
  phase,
  inputOpen,
  recording,
  notice,
  onLeave,
  onStartRecording,
  onFinishRecording,
  onBargeIn,
  onInterrupt,
  onDismiss,
}: VoiceBarProps) {
  const replying = phase === "thinking" || phase === "speaking";
  const canTalk = inputOpen && (phase === "listening" || replying);
  const label =
    phase === "starting"
      ? "正在准备语音…"
      : phase === "transcribing"
        ? "正在识别…"
        : replying
          ? "点按 插话"
          : recording
            ? "点按 停止"
            : inputOpen
              ? "点按 说话"
              : "语音输入已结束";

  return (
    <section className={styles.bar} aria-label="语音输入">
      {notice && (
        <div role="alert" className={styles.notice}>
          <Icon name="alert" width="18" height="18" />
          <span>{notice}</span>
          <button
            type="button"
            className={styles.dismiss}
            aria-label="关闭语音提示"
            onClick={onDismiss}
          >
            <Icon name="close" width="15" height="15" />
          </button>
        </div>
      )}
      <div className={styles.row} data-right={replying || undefined}>
        <button
          type="button"
          className={styles.round}
          aria-label="切换到文字输入"
          title="切换到文字输入"
          onClick={onLeave}
        >
          <Icon name="keyboard" width="22" height="22" />
        </button>
        <button
          type="button"
          className={styles.talk}
          data-recording={recording || undefined}
          aria-label={label}
          aria-pressed={recording}
          title={
            canTalk
              ? replying
                ? "点按停止当前回复，并立刻开始说下一段"
                : recording
                  ? "点按停止并发送这段语音"
                  : "点按开始说话，再点一次停止并发送；停顿不会结束输入"
              : label
          }
          disabled={!canTalk}
          onClick={
            recording
              ? onFinishRecording
              : replying
                ? onBargeIn
                : onStartRecording
          }
        >
          <span>{label}</span>
        </button>
        {replying && (
          <div className={styles.right}>
            <button
              type="button"
              className={styles.round}
              aria-label="打断大肥鱼的回复"
              title="打断大肥鱼的回复"
              onClick={onInterrupt}
            >
              <Icon name="stop" width="17" height="17" />
            </button>
          </div>
        )}
      </div>
    </section>
  );
}
