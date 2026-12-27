import type { BrowserWindow } from "electron";
import { setTimeout as delay } from "node:timers/promises";

/**
 * 开发自测：环境里有一个长期占前台的窗口，抢不到真实焦点，所以直接调用
 * blur 分支的防抖逻辑，验证「防抖 → 立绘形态 → 回前台」整条链路，
 * 同时读渲染进程状态确认透明、立绘切换和 preload 接口是否真的生效。
 * 由 XDER_DESKTOP_SELFTEST=1 触发，只在开发外壳里使用。
 */
export interface SelfTestHooks {
  enterForeground(source: string): void;
  scheduleCompanion(reason: "blur" | "minimize"): void;
  getMode(): string;
  isCompanionCapable(): boolean;
}

async function rendererState(win: BrowserWindow): Promise<string> {
  const script = `(() => {
    const ws = document.querySelector("[data-layout]");
    return JSON.stringify({
      bridge: typeof window.xderDesktop,
      route: location.pathname,
      desktopMode: document.documentElement.dataset.desktopMode ?? "",
      workspaceMode: ws ? ws.getAttribute("data-desktop-mode") ?? "" : "no-workspace",
      workspaceBg: ws ? getComputedStyle(ws).backgroundColor : "",
      bodyBg: getComputedStyle(document.body).backgroundColor,
      htmlBg: getComputedStyle(document.documentElement).backgroundColor,
      canvases: document.querySelectorAll("canvas").length,
    });
  })()`;
  try {
    return await win.webContents.executeJavaScript(script, true);
  } catch (error) {
    return `renderer-error: ${error instanceof Error ? error.message : String(error)}`;
  }
}

export async function runWindowSelfTest(win: BrowserWindow, hooks: SelfTestHooks): Promise<void> {
  const report = async (label: string) => {
    const bounds = win.getBounds();
    console.log(
      `[selftest] ${label} mode=${hooks.getMode()} capable=${hooks.isCompanionCapable()} bounds=${bounds.width}x${bounds.height}@${bounds.x},${bounds.y}`,
    );
    console.log(`[selftest] ${label} renderer=${await rendererState(win)}`);
  };

  await delay(2600);
  await report("start");

  // win.blur() 是编程调用，不产生 blur 事件，所以改用 minimize()：
  // 它触发真实的 minimize 事件，走和用户点最小化完全相同的链路。
  win.focus();
  await delay(400);
  console.log(`[selftest] focus-attempt isFocused=${win.isFocused()}`);
  win.minimize();
  await delay(1600);
  await report("after-minimize");

  if (hooks.getMode() === "foreground") {
    console.log("[selftest] minimize 链路未生效，改为直接触发防抖逻辑");
    hooks.scheduleCompanion("minimize");
    await delay(1200);
    await report("after-forced-blur");
  }

  hooks.enterForeground("selftest");
  await delay(800);
  await report("after-foreground");
}
