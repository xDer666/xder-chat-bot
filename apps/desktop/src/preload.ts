import { contextBridge, ipcRenderer } from "electron";
import type { WindowMode } from "./windowState";

/**
 * sandbox: true 的 preload 只能拿到 electron / events / timers / url，
 * 所以这里只做 ipcRenderer 的最小封装，不引入任何 Node 能力。
 * import type 会在编译期被擦除，不会产生运行时 require；
 * 通道名必须与 main.ts 中的字面量保持一致（preload 不能 import 运行时模块）。
 */
const MODE_CHANNEL = "desktop:window-mode-changed";

export interface DesktopBridge {
  getWindowMode(): Promise<WindowMode>;
  openMain(): Promise<void>;
  enterCompanionMode(): Promise<void>;
  onWindowModeChange(listener: (mode: WindowMode) => void): () => void;
  /** 当前页面是否有立绘可展示；false 时主进程不做失焦自动变形。 */
  setCompanionCapable(capable: boolean): void;
}

const bridge: DesktopBridge = {
  getWindowMode: () => ipcRenderer.invoke("desktop:get-window-mode") as Promise<WindowMode>,
  openMain: () => ipcRenderer.invoke("desktop:open-main") as Promise<void>,
  enterCompanionMode: () => ipcRenderer.invoke("desktop:enter-companion") as Promise<void>,
  onWindowModeChange: (listener) => {
    const handler = (_event: Electron.IpcRendererEvent, next: WindowMode) => listener(next);
    ipcRenderer.on(MODE_CHANNEL, handler);
    return () => {
      ipcRenderer.removeListener(MODE_CHANNEL, handler);
    };
  },
  setCompanionCapable: (capable) => {
    ipcRenderer.send("desktop:set-companion-capable", capable === true);
  },
};

contextBridge.exposeInMainWorld("xderDesktop", bridge);
