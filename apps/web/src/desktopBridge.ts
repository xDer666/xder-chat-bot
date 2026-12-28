import { useEffect, useState } from "react";

/**
 * 桌面宿主注入的最小桥（apps/desktop/src/preload.ts）。
 * Web 侧不能 import 桌面包，所以这里保留一份等价类型，改动时两处一起对。
 */
export type DesktopWindowMode = "foreground" | "companion";
export type DesktopPresence = "home" | "away";
export interface PresenceSnapshot {
  presence: DesktopPresence;
  /** 仅原持有窗口收到这个编号；卸载舞台后按编号确认。 */
  releaseId?: number;
}

export interface DesktopBridge {
  getWindowMode(): Promise<DesktopWindowMode>;
  getPresence(): Promise<PresenceSnapshot>;
  openMain(): Promise<void>;
  enterCompanionMode(): Promise<void>;
  onWindowModeChange(listener: (mode: DesktopWindowMode) => void): () => void;
  onPresenceChange(listener: (snapshot: PresenceSnapshot) => void): () => void;
  confirmStageReleased(releaseId: number): void;
  /** 仅主聊天页上报是否能出门。 */
  setCompanionCapable(capable: boolean): void;
  dragCompanion?(phase: "start" | "move" | "end"): void;
}

declare global {
  interface Window {
    xderDesktop?: DesktopBridge;
  }
}

/** 浏览器里没有这个桥；只有 Electron 桌面宿主会注入。 */
export function readDesktopBridge(): DesktopBridge | null {
  if (typeof window === "undefined") return null;
  return window.xderDesktop ?? null;
}

/** 窗口身份在创建时固定，和实体位置无关。浏览器返回 null。 */
export function useDesktopWindowMode(): DesktopWindowMode | null {
  const [mode, setMode] = useState<DesktopWindowMode | null>(null);
  useEffect(() => {
    const bridge = readDesktopBridge();
    if (!bridge) return;
    let active = true;
    void bridge
      .getWindowMode()
      .then((next) => {
        if (active) setMode(next);
      })
      .catch(() => {
        // 宿主退出时不再挂载新的舞台。
      });
    const unsubscribe = bridge.onWindowModeChange((next) => {
      if (active) setMode(next);
    });
    return () => {
      active = false;
      unsubscribe();
    };
  }, []);
  return mode;
}

/**
 * 桌面宿主里的单实体位置。home 表示聊天窗口拥有立绘，away 表示桌面陪伴窗拥有立绘。
 * 浏览器里没有桌面实体，因此返回 null。
 */
export function useDesktopPresence(): DesktopPresence | null {
  const [snapshot, setSnapshot] = useState<PresenceSnapshot | null>(null);
  useEffect(() => {
    const bridge = readDesktopBridge();
    if (!bridge) return;
    let active = true;
    let receivedChange = false;
    const unsubscribe = bridge.onPresenceChange((next) => {
      if (!active) return;
      receivedChange = true;
      setSnapshot(next);
    });
    // 先订阅再读初值；较晚返回的初值不能覆盖已收到的交接请求。
    void bridge
      .getPresence()
      .then((initial) => {
        if (active && !receivedChange) setSnapshot(initial);
      })
      .catch(() => {
        // 宿主退出时保持当前状态。
      });
    return () => {
      active = false;
      unsubscribe();
    };
  }, []);

  // 在提交后的被动 effect 中确认：旧舞台的 effect 清理（含 WebGL dispose）已完成。
  useEffect(() => {
    if (snapshot?.releaseId !== undefined) {
      readDesktopBridge()?.confirmStageReleased(snapshot.releaseId);
    }
  }, [snapshot]);
  return snapshot?.presence ?? null;
}
