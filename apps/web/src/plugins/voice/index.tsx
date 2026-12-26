import type { Message, VoiceCallRecord } from "@xder/contracts";
import { useEffect, useMemo, useState } from "react";
import type { useChat } from "../../useChat";
import type { ChatPresentation, PluginChrome } from "../types";
import {
  CallRecordRow,
  VoiceCallDetail,
  VoiceMessageRow,
} from "./ChatVoiceRows";
import { useVoiceChat } from "./useVoiceChat";
import { prepareVoiceEngine } from "./voiceApi";
import { useVoicePlayback } from "./voicePlayback";
import { synthesizeVoiceReply } from "./voiceReply";
import { VoiceBar } from "./VoiceBar";
import { VoiceCall } from "./VoiceCall";

export const VOICE_PLUGIN_ID = "voice";
/** Native frontend runtime for one enabled voice plugin activation. */
export function useVoiceRuntime(enabled: boolean) {
  const playback = useVoicePlayback();
  useEffect(() => {
    if (enabled) void prepareVoiceEngine().catch(() => undefined);
  }, [enabled]);
  const spokenReply = enabled
    ? {
        // Called synchronously from the text-send gesture. Reusing this media
        // element lets the reply play after the later, async TTS completes.
        prime: () => playback.unlock(),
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
      renderMessage: (message: Message) =>
        message.audio ? (
          <VoiceMessageRow message={message} playback={playback} />
        ) : null,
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
  }, [enabled, calls, playback, openCall]);
}

/**
 * The single extension hook consumed by CompanionChat. Disabled plugins return
 * an inert chrome so no voice controls, scripts, requests or overlays appear.
 */
export function useVoiceChrome({
  enabled,
  allowMessages = true,
  allowCalls = true,
  sessionId,
  chat,
  playback,
  chatBusy,
  chatUnavailable,
}: {
  enabled: boolean;
  allowMessages?: boolean;
  allowCalls?: boolean;
  sessionId: string | null;
  chat: ReturnType<typeof useChat>;
  playback: ReturnType<typeof useVoicePlayback>;
  chatBusy: boolean;
  chatUnavailable: boolean;
}): PluginChrome {
  const voice = useVoiceChat(sessionId, chat, playback);
  const [callMode, setCallMode] = useState<"settings" | "call" | null>(null);
  useEffect(() => {
    if (!enabled) {
      voice.stopVoice();
      setCallMode(null);
    }
    // Only a plugin state transition should dispose a live voice session.
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [enabled]);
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
  const voiceBusy =
    chatBusy ||
    voice.recording ||
    voice.phase === "starting" ||
    voice.phase === "transcribing" ||
    voice.phase === "thinking" ||
    voice.phase === "speaking";
  return {
    busy: voiceBusy,
    blocksCoreInput: voice.active,
    composer: {
      speechMode: allowMessages && voice.inputOpen,
      onSpeechStart: allowMessages
        ? () => {
            setCallMode(null);
            void voice.startVoice();
          }
        : undefined,
      speechDisabled: chatUnavailable || chatBusy || voice.active,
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
                voice.stopVoice();
                setCallMode("call");
              },
            },
          ]
        : [],
      actionsDisabled: voiceBusy,
    },
    menuItems: [
      {
        id: "voice-settings",
        label: "语音设置",
        icon: "mic",
        disabled: voiceBusy,
        onSelect: () => {
          voice.stopVoice();
          setCallMode("settings");
        },
      },
    ],
    overlay: callMode ? (
      <VoiceCall
        key={callMode}
        sessionId={sessionId}
        settingsOnly={callMode === "settings"}
        onClose={() => setCallMode(null)}
      />
    ) : null,
  };
}
