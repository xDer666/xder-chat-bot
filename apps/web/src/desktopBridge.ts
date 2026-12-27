import { useEffect, useState } from "react";

/**
 * 桌面宿主注入的最小桥（apps/desktop/src/preload.ts）。
 * Web 侧不能 import 桌面包，所以这里保留一份等价类型，改动时两处一起对。
 */
export type DesktopWindowMode = "foreground" | "companion";

export interface DesktopBridge {
  getWindowMode(): Promise<DesktopWindowMode>;
  openMain(): Promise<void>;
  enterCompanionMode(): Promise<void>;
  onWindowModeChange(listener: (mode: DesktopWindowMode) => void): () => void;
  /** 当前页面是否有立绘可展示；false 时主进程不做失焦自动变形。 */
  setCompanionCapable(capable: boolean): void;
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

/**
 * 当前窗口形态。浏览器返回 null（不启用任何桌面专属表现）；
 * 桌面宿主里返回 foreground / companion，并跟随主进程的切换。
 */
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
        // 宿主正在退出时 invoke 会失败，退化成浏览器行为即可。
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
