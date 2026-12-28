import { useCallback, useEffect, useLayoutEffect, useRef, useState } from "react";
import type { CharacterStageVisualState } from "./plugins/live2d/stageContext";
import type { VoicePhase } from "./plugins/voice/useVoiceChat";

export type DesktopCommand =
  | { type: "text"; text: string }
  | { type: "holdStart" | "holdEnd" | "holdCancel" }
  | { type: "voice" | "record" | "finish" | "leaveVoice" | "interrupt" | "call" | "mute" | "hangUp" };

export interface DesktopSpeech {
  id: string;
  text: string;
  durationMs?: number;
}

export interface DesktopCall {
  status: string;
  muted: boolean;
  canMute: boolean;
}

export interface DesktopSnapshot {
  canText: boolean;
  canVoice: boolean;
  canCall: boolean;
  busy: boolean;
  voicePhase: VoicePhase;
  recording: boolean;
  call: DesktopCall | null;
  notice: string | null;
  speech: DesktopSpeech | null;
  visual: CharacterStageVisualState;
}

// 两个 Electron 窗口同源、同分区。只有主聊天页持有会话、麦克风和播放队列。
const channelName = "xder:desktop-companion";
type Packet =
  | { kind: "sync" }
  | { kind: "snapshot"; value: DesktopSnapshot | null }
  | { kind: "command"; id: number; command: DesktopCommand }
  | { kind: "accepted"; id: number; ok: boolean };

export function useDesktopHost(
  active: boolean,
  snapshot: DesktopSnapshot,
  onCommand: (command: DesktopCommand) => boolean,
) {
  const channel = useRef<BroadcastChannel | null>(null);
  const latest = useRef({ snapshot, onCommand });
  useLayoutEffect(() => {
    latest.current = { snapshot, onCommand };
  });
  useEffect(() => {
    if (!active) return;
    const port = new BroadcastChannel(channelName);
    channel.current = port;
    port.onmessage = ({ data }: MessageEvent<Packet>) => {
      if (data.kind === "sync") {
        port.postMessage({ kind: "snapshot", value: latest.current.snapshot } satisfies Packet);
      } else if (data.kind === "command") {
        const ok = latest.current.onCommand(data.command);
        port.postMessage({ kind: "accepted", id: data.id, ok } satisfies Packet);
      }
    };
    return () => {
      // 离开聊天路由也会撤销宿主订阅；已松手的发送和通话不会被此命令打断。
      latest.current.onCommand({ type: "holdCancel" });
      channel.current = null;
      port.postMessage({ kind: "snapshot", value: null } satisfies Packet);
      port.close();
    };
  }, [active]);
  useEffect(() => {
    channel.current?.postMessage({ kind: "snapshot", value: snapshot } satisfies Packet);
  }, [active, snapshot]);
}

export function useDesktopRemote() {
  const [snapshot, setSnapshot] = useState<DesktopSnapshot | null>(null);
  const channel = useRef<BroadcastChannel | null>(null);
  const sequence = useRef(0);
  const holding = useRef(false);
  const pending = useRef(new Map<number, (ok: boolean) => void>());
  useEffect(() => {
    const port = new BroadcastChannel(channelName);
    const requests = pending.current;
    channel.current = port;
    port.onmessage = ({ data }: MessageEvent<Packet>) => {
      if (data.kind === "snapshot") setSnapshot(data.value);
      if (data.kind === "accepted") requests.get(data.id)?.(data.ok);
    };
    // 小窗通常后加载；如果先加载，主窗订阅时也会主动推一次快照。
    port.postMessage({ kind: "sync" } satisfies Packet);
    // 重新加载或退出时不一定还有 pointerup；只取消这次尚未松手的录音。
    const cancelHold = () => {
      if (!holding.current) return;
      holding.current = false;
      port.postMessage({
        kind: "command",
        id: ++sequence.current,
        command: { type: "holdCancel" },
      } satisfies Packet);
    };
    window.addEventListener("pagehide", cancelHold);
    return () => {
      window.removeEventListener("pagehide", cancelHold);
      cancelHold();
      channel.current = null;
      port.close();
      for (const finish of requests.values()) finish(false);
    };
  }, []);

  const send = useCallback((command: DesktopCommand) => {
    const port = channel.current;
    if (!port) return Promise.resolve(false);
    if (command.type === "holdStart") holding.current = true;
    if (command.type === "holdEnd" || command.type === "holdCancel")
      holding.current = false;
    const id = ++sequence.current;
    return new Promise<boolean>((resolve) => {
      const timer = window.setTimeout(() => pending.current.get(id)?.(false), 4000);
      pending.current.set(id, (ok) => {
        window.clearTimeout(timer);
        pending.current.delete(id);
        resolve(ok);
      });
      port.postMessage({ kind: "command", id, command } satisfies Packet);
    });
  }, []);
  return { snapshot, send };
}
