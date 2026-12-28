import { contextBridge, ipcRenderer } from "electron";
import type { WindowMode } from "./windowState";

export type DesktopPresence = "home" | "away";
export interface PresenceSnapshot {
  presence: DesktopPresence;
  /** 仅原持有窗口收到这个编号；卸载舞台后按编号确认。 */
  releaseId?: number;
}

/**
 * sandbox: true 的 preload 只能拿到 electron / events / timers / url，
 * 所以这里只做 ipcRenderer 的最小封装，不引入任何 Node 能力。
 * import type 会在编译期被擦除，不会产生运行时 require；
 * 通道名必须与 main.ts 中的字面量保持一致（preload 不能 import 运行时模块）。
 */
const MODE_CHANNEL = "desktop:window-mode-changed";
const PRESENCE_CHANNEL = "desktop:presence-changed";

export interface DesktopBridge {
  getWindowMode(): Promise<WindowMode>;
  getPresence(): Promise<PresenceSnapshot>;
  openMain(): Promise<void>;
  enterCompanionMode(): Promise<void>;
  onWindowModeChange(listener: (mode: WindowMode) => void): () => void;
  onPresenceChange(listener: (snapshot: PresenceSnapshot) => void): () => void;
  confirmStageReleased(releaseId: number): void;
  /** 仅主聊天页上报是否能出门。 */
  setCompanionCapable(capable: boolean): void;
  dragCompanion?(phase: "start" | "move" | "end"): void;
}

const bridge: DesktopBridge = {
  getWindowMode: () => ipcRenderer.invoke("desktop:get-window-mode") as Promise<WindowMode>,
  getPresence: () => ipcRenderer.invoke("desktop:get-presence") as Promise<PresenceSnapshot>,
  openMain: () => ipcRenderer.invoke("desktop:open-main") as Promise<void>,
  enterCompanionMode: () => ipcRenderer.invoke("desktop:enter-companion") as Promise<void>,
  onWindowModeChange: (listener) => {
    const handler = (_event: Electron.IpcRendererEvent, next: WindowMode) => listener(next);
    ipcRenderer.on(MODE_CHANNEL, handler);
    return () => {
      ipcRenderer.removeListener(MODE_CHANNEL, handler);
    };
  },
  onPresenceChange: (listener) => {
    const handler = (_event: Electron.IpcRendererEvent, next: PresenceSnapshot) => listener(next);
    ipcRenderer.on(PRESENCE_CHANNEL, handler);
    return () => {
      ipcRenderer.removeListener(PRESENCE_CHANNEL, handler);
    };
  },
  confirmStageReleased: (releaseId) => {
    ipcRenderer.send("desktop:stage-released", releaseId);
  },
  setCompanionCapable: (capable) => {
    ipcRenderer.send("desktop:set-companion-capable", capable === true);
  },
  dragCompanion: (phase) => {
    ipcRenderer.send("desktop:drag-companion", phase);
  },
};

contextBridge.exposeInMainWorld("xderDesktop", bridge);
