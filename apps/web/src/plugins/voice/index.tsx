import type { Message, VoiceCallRecord } from "@xder/contracts";
import { useEffect, useMemo, useRef, useState } from "react";
import type {
  DesktopCall,
  DesktopCommand,
  DesktopSpeech,
} from "../../desktopCompanionChannel";
import type { useChat } from "../../useChat";
import type { ChatPresentation, PluginChrome } from "../types";
import {
  CallRecordRow,
  VoiceCallDetail,
  VoiceLiveRow,
  VoiceMessageRow,
} from "./ChatVoiceRows";
import { useVoiceChat, type VoicePhase } from "./useVoiceChat";
import {
  primeLiveSpeechAudio,
  releaseLiveSpeechAudio,
  useLiveSpokenReplyId,
} from "./voiceLivePlayback";
import { useVoicePlayback } from "./voicePlayback";
import { synthesizeVoiceReply } from "./voiceReply";
import { createSpokenReplyStream } from "./voiceStreamReply";
import { VoiceBar } from "./VoiceBar";
import {
  VoiceCall,
  type VoiceCallControl,
  type VoiceCallSnapshot,
} from "./VoiceCall";
import { defaultVoiceMicOptions, type VoiceMicOptions } from "./voiceCapture";

export const VOICE_PLUGIN_ID = "voice";
/** Native frontend runtime for one enabled voice plugin activation. */
export function useVoiceRuntime(enabled: boolean) {
  const playback = useVoicePlayback();
  useEffect(() => {
    // 启动预热由服务端按 warmOnStart 决定；进入聊天不应绕过开关。
    if (!enabled) releaseLiveSpeechAudio();
  }, [enabled]);
  const spokenReply = enabled
    ? {
        // Called synchronously from the text-send gesture. Reusing this media
        // element lets the reply play after the later, async TTS completes.
        prime: () => {
          playback.unlock();
          // WebAudio 的流式排程同样得在用户手势里解锁：不预热的话，合成回来的
          // 每一块 PCM 都排不进一个正在跑的上下文，用户只会看到波形在跳。
          primeLiveSpeechAudio();
        },
        // 边生成边朗读。返回 null 表示这一轮不做流式（浏览器没有 WebSocket，或
        // 刚连接失败过），聊天层照旧整段 synthesize，不会因为流式不可用而失声。
        openStream: (instruction: string | undefined, messageId: string) =>
          createSpokenReplyStream({
            instruction,
            messageId,
            // 这一轮一声都没出（WebAudio 被自动播放策略挡住）时，音频已经落库，
            // 用语音条自己的播放入口补播，至少让回复被听见。
            onSilent: (audio) => {
              void playback.playFromStart({
                messageId,
                audioId: audio.id,
                durationMs: audio.durationMs,
              });
            },
          }),
        synthesize: (
          message: Message,
          instruction: string | undefined,
          signal: AbortSignal,
        ) => synthesizeVoiceReply(message, instruction, signal),
        autoPlay: async (message: Message) => {
          if (!message.audio) return true;
          const outcome = await playback.playFromStart({
            messageId: message.id,
            audioId: message.audio.id,
            durationMs: message.audio.durationMs,
          });
          // A policy block is handled inline by the bubble ("点按播放");
          // only a real playback failure should raise the shared error notice.
          return outcome !== "failed";
        },
      }
    : undefined;
  return { playback, spokenReply };
}

export function useVoicePresentation({
  enabled,
  calls,
  playback,
}: {
  enabled: boolean;
  calls: readonly VoiceCallRecord[];
  playback: ReturnType<typeof useVoicePlayback>;
}): ChatPresentation {
  const [openCallId, setOpenCallId] = useState<string | null>(null);
  // 正在流式朗读的那条消息：音频落库之前先占一个「没有时长的语音条」。
  const liveReplyId = useLiveSpokenReplyId();
  useEffect(() => {
    if (!enabled) setOpenCallId(null);
  }, [enabled]);
  const openCall =
    enabled && openCallId
      ? calls.find((call) => call.id === openCallId)
      : undefined;
  return useMemo(() => {
    if (!enabled) return {};
    return {
      renderMessage: (message: Message) => {
        if (message.audio)
          return <VoiceMessageRow message={message} playback={playback} />;
        // 时长后置：整段音频真正落库之前，这条回复只有跳动的波形和「正在朗读」；
        // 落库之后 message.audio 出现，上一行就会换成带时长、可拖动的语音条。
        if (message.id === liveReplyId)
          return <VoiceLiveRow message={message} />;
        return null;
      },
      timeline: calls.map((call) => ({
        id: call.id,
        createdAt: call.startedAt,
        node: (
          <CallRecordRow
            key={call.id}
            call={call}
            onOpen={() => setOpenCallId(call.id)}
          />
        ),
      })),
      overlay: openCall ? (
        <VoiceCallDetail
          call={openCall}
          playback={playback}
          onClose={() => setOpenCallId(null)}
        />
      ) : null,
    };
  }, [enabled, calls, playback, openCall, liveReplyId]);
}

export interface DesktopVoiceController {
  voicePhase: VoicePhase;
  recording: boolean;
  call: DesktopCall | null;
  notice: string | null;
  speech: DesktopSpeech | null;
  handle: (command: DesktopCommand) => boolean;
}

/**
 * The single extension hook consumed by CompanionChat. Disabled plugins return
 * an inert chrome so no voice controls, scripts, requests or overlays appear.
 */
export function useVoiceChrome({
  enabled,
  allowMessages = true,
  allowCalls = true,
  desktopAway = false,
  sessionId,
  chat,
  playback,
  chatBusy,
  chatUnavailable,
  micOptions = defaultVoiceMicOptions,
}: {
  enabled: boolean;
  allowMessages?: boolean;
  allowCalls?: boolean;
  desktopAway?: boolean;
  sessionId: string | null;
  chat: ReturnType<typeof useChat>;
  playback: ReturnType<typeof useVoicePlayback>;
  chatBusy: boolean;
  chatUnavailable: boolean;
  /** voice 插件配置里的浏览器采集开关。 */
  micOptions?: VoiceMicOptions;
}): PluginChrome & { desktop?: DesktopVoiceController } {
  const voice = useVoiceChat(sessionId, chat, playback, micOptions, desktopAway);
  const [callState, setCallState] = useState<VoiceCallSnapshot | null>(null);
  const callControl = useRef<VoiceCallControl | null>(null);
  const calling = useRef(false);
  function closeCall() {
    calling.current = false;
    setCallState(null);
  }
  useEffect(() => {
    if (!enabled || !allowMessages) voice.stopVoice();
    if (!enabled || !allowCalls) closeCall();
    // Only a plugin state transition should dispose a live voice session.
  }, [enabled, allowMessages, allowCalls]);
  if (!enabled || (!allowMessages && !allowCalls)) {
    return {
      composer: {
        speechMode: false,
        speechDisabled: true,
        actions: [],
        actionsDisabled: true,
      },
      menuItems: [],
      overlay: null,
      busy: false,
      blocksCoreInput: false,
    };
  }
  const replying = voice.phase === "thinking" || voice.phase === "speaking";
  const voiceBusy =
    chatBusy ||
    voice.recording ||
    voice.phase === "starting" ||
    voice.phase === "transcribing" ||
    replying;
  const speechDisabled = chatUnavailable || chatBusy || voice.active || !!callState;
  function startVoice() {
    if (!calling.current) void voice.startVoice();
  }
  function startCall() {
    // 跨窗连续到达的命令可能早于下一帧渲染，先锁定麦克风归属。
    if (calling.current || !voice.prepareCall()) return false;
    calling.current = true;
    setCallState({
      call: { status: "正在呼叫…", muted: false, canMute: false },
      notice: null,
      speech: null,
    });
    return true;
  }

  // 主窗是唯一的命令执行者。busy 只拦新入口，不拦停止、插话或挂断。
  function handle({ type }: DesktopCommand): boolean {
    if (calling.current || callState) {
      if (type === "mute" || type === "interrupt" || type === "hangUp")
        return callControl.current?.(type) ?? false;
      return false;
    }
    switch (type) {
      case "holdStart":
        return allowMessages && !speechDisabled && voice.startHold();
      case "holdEnd":
        return voice.endHold();
      case "holdCancel":
        return voice.cancelHold();
      case "voice":
        if (!allowMessages || speechDisabled) return false;
        startVoice();
        return true;
      case "call":
        if (!allowCalls || chatUnavailable || voiceBusy) return false;
        return startCall();
      case "record":
        if (!allowMessages || !voice.inputOpen || voice.recording) return false;
        if (replying) voice.bargeIn();
        else if (!chatBusy && !chatUnavailable && voice.phase === "listening")
          void voice.startRecording();
        else return false;
        return true;
      case "finish":
        if (!voice.inputOpen || !voice.recording) return false;
        voice.finishRecording();
        return true;
      case "leaveVoice":
        if (!voice.inputOpen) return false;
        voice.stopVoice();
        return true;
      case "interrupt":
        if (!replying) return false;
        voice.interrupt();
        return true;
      default:
        return false;
    }
  }
  return {
    desktop: {
      voicePhase: voice.phase,
      recording: voice.recording,
      call: callState?.call ?? null,
      notice: callState ? callState.notice : voice.notice,
      speech: callState ? callState.speech : voice.speech,
      handle,
    },
    busy: voiceBusy,
    blocksCoreInput: voice.active,
    composer: {
      speechMode: allowMessages && voice.inputOpen,
      onSpeechStart: allowMessages ? startVoice : undefined,
      speechDisabled,
      speechBar:
        allowMessages && voice.inputOpen ? (
          <VoiceBar
            phase={voice.phase}
            inputOpen={voice.inputOpen}
            recording={voice.recording}
            notice={voice.notice}
            onLeave={voice.stopVoice}
            onStartRecording={voice.startRecording}
            onFinishRecording={voice.finishRecording}
            onBargeIn={voice.bargeIn}
            onInterrupt={voice.interrupt}
            onDismiss={voice.clearNotice}
          />
        ) : undefined,
      actions: allowCalls
        ? [
            {
              id: "voice-call",
              label: "语音通话",
              icon: "phone",
              disabled: voiceBusy,
              onSelect: () => {
                startCall();
              },
            },
          ]
        : [],
      actionsDisabled: voiceBusy,
    },
    // 聊天右上角菜单不再挂「语音设置」：语音的所有设置只有一个家，就是
    // 「插件管理 → 语音」的面板（含本机偏好与克隆音色）。这里再挂一个入口，
    // 就是规范第 16 条要消灭的那种「同一设置两处入口」。
    menuItems: [],
    overlay: callState ? (
      <VoiceCall
        key="call"
        sessionId={sessionId}
        micOptions={micOptions}
        controlRef={callControl}
        onCallState={setCallState}
        onClose={closeCall}
      />
    ) : null,
  };
}
