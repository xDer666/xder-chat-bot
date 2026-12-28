import { app, BrowserWindow, dialog, ipcMain, screen } from "electron";
import { mkdirSync, readFileSync, writeFileSync } from "node:fs";
import { join } from "node:path";
import {
  isDevelopmentShell,
  resolveServerBinary,
  startServer,
  waitForServer,
  type ServerHandle,
} from "./server";
import { createTray, type TrayHandle, type TrayState } from "./tray";
import { runHotReloadProbe, runWindowSelfTest } from "./selftest";
import type { DesktopPresence, PresenceSnapshot } from "./preload";
import {
  companionBounds,
  FOREGROUND_MIN_SIZE,
  MORPH_DELAY_MS,
  restoreForegroundBounds,
  shouldEnterCompanion,
  type Rect,
  type WindowMode,
} from "./windowState";

const APP_ROOT = join(__dirname, "..", "..", "..");
const ASSET_DIR = join(__dirname, "..", "assets");
/** 开发外壳默认连 Vite（复用 npm run dev 的热更新），生产连宿主自己拉起的 Go 后端。 */
const DEV_ORIGIN = process.env.XDER_VITE_HTTPS === "0"
  ? "http://127.0.0.1:4311"
  : "https://127.0.0.1:4311";
/** 桌面入口直接进聊天页：陪伴应用的主要形态不是 Home。 */
const CHAT_PATH = "/companions/dafeiyu";
const BACKEND_PORT = 4310;
/** 本地 CA 的 CommonName，见 apps/server/internal/localcert/localcert.go。 */
const LOCAL_CA_ISSUER = "XDerChatBot Local CA";
const LOOPBACK_HOSTS = new Set(["127.0.0.1", "localhost", "::1"]);
const TRUSTED_CERT_ERRORS = new Set([
  "net::ERR_CERT_AUTHORITY_INVALID",
  "net::ERR_CERT_COMMON_NAME_INVALID",
]);
/** 无边框窗口顶部的拖拽带高度；太高会挡住页面自己的按钮。 */
const DRAG_BAND_HEIGHT = 10;
const MODE_CHANNEL = "desktop:window-mode-changed";
const PRESENCE_CHANNEL = "desktop:presence-changed";

let mainWindow: BrowserWindow | null = null;
let companionWindow: BrowserWindow | null = null;
let dragOffset: { x: number; y: number } | null = null;
let lastCompanionBounds: ReturnType<typeof companionBounds> | null = null;
/** 主窗几何：落盘记忆，重启后回到上次的位置；陪伴窗只在进程内记忆。 */
let foregroundBounds: Rect | null = null;
let boundsSaveTimer: ReturnType<typeof setTimeout> | null = null;
let trayHandle: TrayHandle | null = null;
let backend: ServerHandle | null = null;
// owner 是唯一可以持有舞台的窗口；交接中只通知它释放，目标窗口仍看到旧位置。
let owner: DesktopPresence = "home";
let handoff: Required<PresenceSnapshot> | null = null;
let releaseSequence = 0;
let releaseTimer: ReturnType<typeof setTimeout> | null = null;
let startupUrl: string | null = null;
let companionReady = false;
let morphTimer: ReturnType<typeof setTimeout> | null = null;
let autoCompanion = true;
let companionPaused = false;
/** 仅主窗实际提供舞台的聊天页可以触发出门。 */
let companionCapable = false;
/** 启动后这段时间内的失焦不算数，避开 show() 造成的 focus/blur 抖动。 */
let morphGraceUntil = 0;
let quitting = false;

function describe(error: unknown): string {
  return error instanceof Error ? error.message : String(error);
}

// --- 证书 ----------------------------------------------------------------

/**
 * Vite 开发态用项目自签 CA 签发 https，Chromium 默认不认。
 * 这里只对回环地址 + 本项目 CA 放行，明确不做全局忽略证书错误。
 */
function trustLocalCertificate(url: string, error: string, issuerName: string): boolean {
  if (process.env.XDER_DESKTOP_TRUST_LOCAL_CA === "0") return false;
  if (!TRUSTED_CERT_ERRORS.has(error)) return false;
  let host = "";
  try {
    host = new URL(url).hostname;
  } catch {
    return false;
  }
  if (!LOOPBACK_HOSTS.has(host)) return false;
  return issuerName.includes(LOCAL_CA_ISSUER);
}

// --- 模式切换 ------------------------------------------------------------

function trayState(): TrayState {
  return {
    mode: (handoff?.presence ?? owner) === "away" ? "companion" : "foreground",
    capable: companionCapable,
    autoCompanion,
    paused: companionPaused,
  };
}

function ownerWindow(): BrowserWindow | null {
  return owner === "home" ? mainWindow : companionWindow;
}

function presenceFor(sender: Electron.WebContents): PresenceSnapshot {
  // 刷新页面时也遵守交接顺序，不能通过读取初值提前取得舞台。
  if (handoff && sender === ownerWindow()?.webContents) return handoff;
  return { presence: owner };
}

function showCompanionIfReady(): void {
  const win = companionWindow;
  if (owner === "away" && !handoff && companionReady && win && !win.isDestroyed()) {
    win.showInactive();
  }
}

function clearHandoff(): void {
  if (releaseTimer) clearTimeout(releaseTimer);
  releaseTimer = null;
  handoff = null;
}

function hideCompanion(): void {
  const win = companionWindow;
  if (win && !win.isDestroyed() && win.isVisible()) win.hide();
}

function commitPresence(next: DesktopPresence): void {
  clearHandoff();
  owner = next;
  const win = ownerWindow();
  if (win && !win.isDestroyed()) {
    win.webContents.send(PRESENCE_CHANNEL, { presence: owner } satisfies PresenceSnapshot);
  }
  // 交接确认后才收起陪伴窗：它在确认前仍持有舞台，隐藏会造成后台节流。
  if (next === "home") hideCompanion();
  showCompanionIfReady();
  trayHandle?.update(trayState());
}

function requestPresence(next: DesktopPresence): void {
  if ((handoff?.presence ?? owner) === next) return;
  const current = ownerWindow();
  if (next === owner || !current || current.isDestroyed()) {
    // 反向操作撤销未完成的交接；另一侧尚未获准挂载。
    commitPresence(next);
    return;
  }
  const releaseId = ++releaseSequence;
  handoff = { presence: next, releaseId };
  current.webContents.send(PRESENCE_CHANNEL, handoff);
  // 超时绝不视为已释放。主窗无响应就取消出门；陪伴窗无响应则在销毁后回家。
  releaseTimer = setTimeout(() => {
    if (handoff?.releaseId !== releaseId) return;
    if (owner === "away" && !current.isDestroyed()) {
      current.destroy();
      return;
    }
    // 出门方向超时：主窗没有交出舞台，先回家再收掉这个没人用的陪伴窗。
    commitPresence("home");
    const companion = companionWindow;
    if (companion && companion !== current && !companion.isDestroyed()) companion.destroy();
  }, 8000);
}

function cancelScheduledCompanion(): void {
  if (!morphTimer) return;
  clearTimeout(morphTimer);
  morphTimer = null;
}

function scheduleCompanion(reason: "blur" | "minimize"): void {
  if (!companionCapable || handoff || Date.now() < morphGraceUntil) return;
  const win = mainWindow;
  if (!win || win.isDestroyed()) return;
  // 收到托盘时不触发；最小化时 isVisible() 已经是 false，但正是要变形的场景。
  const visible = win.isVisible() || win.isMinimized();
  const mode: WindowMode = (handoff?.presence ?? owner) === "away" ? "companion" : "foreground";
  if (!shouldEnterCompanion({ mode, autoCompanion, paused: companionPaused, visible })) return;
  cancelScheduledCompanion();
  morphTimer = setTimeout(() => {
    morphTimer = null;
    // focus / restore 会取消计时器；期间切换页面也会撤销出门能力。
    enterCompanion(reason);
  }, MORPH_DELAY_MS);
}

function fitCompanion(
  bounds: ReturnType<typeof companionBounds>,
  area: ReturnType<typeof companionBounds>,
) {
  return {
    ...bounds,
    x: Math.max(area.x, Math.min(bounds.x, area.x + area.width - bounds.width)),
    y: Math.max(area.y, Math.min(bounds.y, area.y + area.height - bounds.height)),
  };
}

/**
 * 拔掉显示器或改分辨率后把两个窗口拉回各自的 workArea。
 * 只夹取位置和尺寸，不改变模式、置顶和焦点。
 */
function refitWindowsToDisplays(): void {
  const companion = companionWindow;
  if (companion && !companion.isDestroyed()) {
    const current = companion.getBounds();
    const next = fitCompanion(current, screen.getDisplayMatching(current).workArea);
    lastCompanionBounds = next;
    if (next.x !== current.x || next.y !== current.y) {
      companion.setPosition(next.x, next.y, false);
    }
  }
  const main = mainWindow;
  if (!main || main.isDestroyed()) return;
  const bounds = main.getBounds();
  const area = screen.getDisplayMatching(bounds).workArea;
  const width = Math.min(bounds.width, area.width);
  const height = Math.min(bounds.height, area.height);
  const x = Math.max(area.x, Math.min(bounds.x, area.x + area.width - width));
  const y = Math.max(area.y, Math.min(bounds.y, area.y + area.height - height));
  if (x === bounds.x && y === bounds.y && width === bounds.width && height === bounds.height) return;
  main.setBounds({ x, y, width, height });
  // 夹取后的几何同步进记忆，下次启动不再回到屏幕外。
  if (!main.isMaximized() && !main.isMinimized()) foregroundBounds = { x, y, width, height };
}

function createCompanionWindow(): BrowserWindow | null {
  const url = startupUrl;
  const main = mainWindow;
  if (!url || !main || main.isDestroyed()) return null;
  dragOffset = null;
  const display = screen.getDisplayMatching(
    lastCompanionBounds ?? (main.isMinimized() ? main.getNormalBounds() : main.getBounds()),
  );
  const initial = companionBounds(display.workArea);
  const bounds = lastCompanionBounds
    ? fitCompanion({ ...initial, x: lastCompanionBounds.x, y: lastCompanionBounds.y }, display.workArea)
    : initial;
  if (companionWindow && !companionWindow.isDestroyed()) {
    companionWindow.setBounds(bounds);
    return companionWindow;
  }
  const win = new BrowserWindow({
    x: bounds.x,
    y: bounds.y,
    width: bounds.width,
    height: bounds.height,
    show: false,
    frame: false,
    transparent: true,
    hasShadow: false,
    backgroundColor: "#00000000",
    resizable: false,
    minimizable: false,
    maximizable: false,
    fullscreenable: false,
    skipTaskbar: true,
    alwaysOnTop: true,
    title: "XDerChatBot · 桌面陪伴",
    icon: join(ASSET_DIR, "tray.png"),
    webPreferences: {
      preload: join(__dirname, "preload.js"),
      contextIsolation: true,
      nodeIntegration: false,
      sandbox: true,
      spellcheck: false,
    },
  });
  companionWindow = win;
  companionReady = false;
  win.on("closed", () => {
    if (companionWindow !== win) return;
    dragOffset = null;
    companionWindow = null;
    companionReady = false;
    if (!quitting && (owner === "away" || handoff)) {
      // 已关闭的窗口无法确认释放，也不能再访问其 webContents。
      commitPresence("home");
      enterForeground("companion-closed");
    }
  });
  win.webContents.on("did-finish-load", () => {
    companionReady = true;
    win.webContents.send(MODE_CHANNEL, "companion" satisfies WindowMode);
    showCompanionIfReady();
  });
  win.webContents.on("render-process-gone", () => {
    if (!win.isDestroyed()) win.destroy();
  });
  win.webContents.on("did-fail-load", (_event, code, description, _url, isMainFrame) => {
    if (!isMainFrame || code === -3) return; // ERR_ABORTED：导航被替换
    console.error(`[desktop] 陪伴窗加载失败 ${code} ${description}`);
    if (!win.isDestroyed()) win.destroy();
  });
  win.setAlwaysOnTop(true, "screen-saver");
  void win.loadURL(url).catch((error: unknown) => {
    if (win.isDestroyed()) return;
    console.error(`[desktop] 陪伴窗加载失败：${describe(error)}`);
    win.destroy();
  });
  return win;
}

function enterCompanion(source: "blur" | "minimize" | "tray" | "ipc"): void {
  cancelScheduledCompanion();
  if (quitting || !companionCapable || (handoff?.presence ?? owner) === "away") return;
  try {
    if (!createCompanionWindow()) return;
  } catch (error) {
    console.error(`[desktop] 无法打开陪伴窗：${describe(error)}`);
    if (owner === "home" && companionWindow && !companionWindow.isDestroyed()) {
      companionWindow.destroy();
    }
    return;
  }
  requestPresence("away");
  console.log(`[desktop] → 桌面陪伴（${source}）`);
}

function enterForeground(source: string): void {
  const win = mainWindow;
  if (quitting || !win || win.isDestroyed()) return;
  cancelScheduledCompanion();
  requestPresence("home");
  const companion = companionWindow;
  // 交接中先别隐藏：舞台还在陪伴窗上，隐藏会让它的释放确认被后台节流。
  if (companion && !companion.isDestroyed() && (handoff?.presence ?? owner) === "home") {
    companion.hide();
  }
  console.log(`[desktop] → 回到聊天（${source}）`);
  if (win.isMinimized()) win.restore();
  win.show();
  win.focus();
}

// --- 无边框窗口的拖拽带 ------------------------------------------------

const DRAG_BAND_CSS = [
  "html::before{content:'';position:fixed;top:0;left:0;right:0;",
  `height:${DRAG_BAND_HEIGHT}px;`,
  "-webkit-app-region:drag;z-index:2147483647;background:transparent;}",
].join("");

/** 只有无边框主聊天窗需要拖拽带；出门不会改变主窗几何或样式。 */
function installForegroundDragRegion(win: BrowserWindow): void {
  void win.webContents.insertCSS(DRAG_BAND_CSS).catch((error: unknown) => {
    console.warn(`[desktop] 拖拽带注入失败：${describe(error)}`);
  });
}

function setCompanionCapable(capable: boolean): void {
  if (companionCapable === capable) return;
  companionCapable = capable;
  if (!capable) cancelScheduledCompanion();
  trayHandle?.update(trayState());
}

// --- 主窗几何记忆 --------------------------------------------------------

/** 落在 userData 下，和陪伴窗的进程内位置分开，避免两种口径互相覆盖。 */
function windowStatePath(): string {
  return join(app.getPath("userData"), "window-state.json");
}

function readForegroundBounds(): Rect | null {
  try {
    const raw = JSON.parse(readFileSync(windowStatePath(), "utf8")) as Partial<Rect> | null;
    if (
      raw &&
      typeof raw.x === "number" &&
      typeof raw.y === "number" &&
      typeof raw.width === "number" &&
      typeof raw.height === "number"
    ) {
      return { x: raw.x, y: raw.y, width: raw.width, height: raw.height };
    }
  } catch {
    // 首次启动、文件损坏或没有写权限时退回默认尺寸。
  }
  return null;
}

function saveForegroundBounds(): void {
  const bounds = foregroundBounds;
  if (!bounds) return;
  try {
    mkdirSync(app.getPath("userData"), { recursive: true });
    writeFileSync(windowStatePath(), JSON.stringify(bounds));
  } catch (error) {
    console.warn(`[desktop] 主窗位置保存失败：${describe(error)}`);
  }
}

/** 拖动时攒到停手再落盘，避免每帧写文件；最大化/最小化不覆盖记忆值。 */
function rememberForegroundBounds(win: BrowserWindow): void {
  if (win.isDestroyed() || win.isMaximized() || win.isMinimized() || win.isFullScreen()) return;
  foregroundBounds = win.getBounds();
  if (boundsSaveTimer) clearTimeout(boundsSaveTimer);
  boundsSaveTimer = setTimeout(() => {
    boundsSaveTimer = null;
    saveForegroundBounds();
  }, 400);
}

// --- 窗口 ----------------------------------------------------------------

function createMainWindow(): BrowserWindow {
  // 记忆值可能来自另一块显示器：先按它找到对应屏幕，再夹进那块 workArea。
  const saved = readForegroundBounds();
  const display = saved ? screen.getDisplayMatching(saved) : screen.getPrimaryDisplay();
  const bounds = restoreForegroundBounds(saved, display.workArea);
  foregroundBounds = bounds;

  const win = new BrowserWindow({
    x: bounds.x,
    y: bounds.y,
    width: bounds.width,
    height: bounds.height,
    show: false,
    // 主窗保留原有无边框外观，出门时不再缩放、置顶或隐藏主窗。
    transparent: true,
    frame: false,
    hasShadow: false,
    backgroundColor: "#00000000",
    resizable: true,
    minimizable: true,
    maximizable: true,
    fullscreenable: true,
    minWidth: FOREGROUND_MIN_SIZE.width,
    minHeight: FOREGROUND_MIN_SIZE.height,
    title: "XDerChatBot",
    icon: join(ASSET_DIR, "tray.png"),
    webPreferences: {
      preload: join(__dirname, "preload.js"),
      contextIsolation: true,
      nodeIntegration: false,
      sandbox: true,
      spellcheck: false,
    },
  });

  win.on("blur", () => {
    console.log("[desktop] 事件：窗口失焦");
    scheduleCompanion("blur");
  });
  win.on("minimize", () => {
    console.log("[desktop] 事件：窗口最小化");
    scheduleCompanion("minimize");
  });
  win.on("moved", () => rememberForegroundBounds(win));
  win.on("resized", () => rememberForegroundBounds(win));
  win.on("focus", () => {
    console.log("[desktop] 事件：窗口获得焦点");
    cancelScheduledCompanion();
    // 在主窗继续聊天不等于召回桌面上的角色。
  });
  win.on("restore", () => {
    console.log("[desktop] 事件：窗口恢复");
    cancelScheduledCompanion();
  });
  win.on("close", (event) => {
    if (quitting) return;
    // 常驻应用：关窗口只是收进托盘，不丢会话和草稿。
    event.preventDefault();
    cancelScheduledCompanion();
    win.hide();
  });
  win.on("closed", () => {
    mainWindow = null;
    companionCapable = false;
  });
  win.webContents.on("did-finish-load", () => {
    win.webContents.send(MODE_CHANNEL, "foreground" satisfies WindowMode);
    installForegroundDragRegion(win);
  });
  win.webContents.on("did-fail-load", (_event, code, description, failedUrl) => {
    console.error(`[desktop] 页面加载失败 ${code} ${description} ${failedUrl}`);
  });

  return win;
}

// --- 启动 ----------------------------------------------------------------

function registerIpc(): void {
  // 只接收拖动阶段，不接受渲染端指定窗口或坐标；跨屏时使用系统 DIP。
  ipcMain.on("desktop:drag-companion", (event, phase: unknown) => {
    const win = companionWindow;
    if (!win || win.isDestroyed() || event.sender !== win.webContents) return;
    if (phase === "end" || handoff || owner !== "away" || quitting) {
      dragOffset = null;
      return;
    }
    const cursor = screen.getCursorScreenPoint();
    const bounds = win.getBounds();
    if (phase === "start") {
      dragOffset = { x: cursor.x - bounds.x, y: cursor.y - bounds.y };
      return;
    }
    if (phase !== "move" || !dragOffset) return;
    const next = fitCompanion(
      { ...bounds, x: cursor.x - dragOffset.x, y: cursor.y - dragOffset.y },
      screen.getDisplayNearestPoint(cursor).workArea,
    );
    if (bounds.x === next.x && bounds.y === next.y) return;
    win.setPosition(next.x, next.y, false);
    lastCompanionBounds = next;
  });
  ipcMain.handle("desktop:get-window-mode", (event) => {
    return event.sender === companionWindow?.webContents ? "companion" : "foreground";
  });
  ipcMain.handle("desktop:get-presence", (event) => presenceFor(event.sender));
  ipcMain.on("desktop:stage-released", (event, releaseId: unknown) => {
    if (!handoff || handoff.releaseId !== releaseId || quitting) return;
    if (event.sender !== ownerWindow()?.webContents) return;
    commitPresence(handoff.presence);
  });
  ipcMain.handle("desktop:open-main", (event) => {
    if (event.sender === mainWindow?.webContents || event.sender === companionWindow?.webContents) {
      enterForeground("ipc");
    }
  });
  ipcMain.handle("desktop:enter-companion", (event) => {
    if (event.sender === mainWindow?.webContents) enterCompanion("ipc");
  });
  ipcMain.on("desktop:set-companion-capable", (event, capable: unknown) => {
    if (event.sender === mainWindow?.webContents) setCompanionCapable(capable === true);
  });
}

async function resolveStartupTarget(): Promise<{ url: string; server: ServerHandle | null }> {
  const explicit = process.env.XDER_DESKTOP_URL?.trim();
  if (explicit) return { url: explicit, server: null };
  if (isDevelopmentShell()) return { url: `${DEV_ORIGIN}${CHAT_PATH}`, server: null };

  const binary = resolveServerBinary(APP_ROOT);
  if (!binary) {
    throw new Error(
      "找不到 xder-server。先运行 npm run build 生成 apps/server/bin，" +
        "或用 XDER_SERVER_BIN 指定路径；开发时请用 npm run desktop 复用 npm run dev。",
    );
  }
  const server = startServer({ binaryPath: binary, port: BACKEND_PORT });
  await waitForServer(server.baseUrl);
  return { url: `${server.baseUrl}${CHAT_PATH}`, server };
}

async function start(): Promise<void> {
  app.setAppUserModelId("com.xder.chatbot");

  mainWindow = createMainWindow();
  trayHandle = createTray(
    join(ASSET_DIR, "tray.png"),
    {
      openMain: () => enterForeground("tray"),
      enterCompanion: () => enterCompanion("tray"),
      setAutoCompanion: (enabled) => {
        autoCompanion = enabled;
        if (enabled) companionPaused = false;
        cancelScheduledCompanion();
        trayHandle?.update(trayState());
      },
      setCompanionPaused: (paused) => {
        companionPaused = paused;
        if (paused) cancelScheduledCompanion();
        trayHandle?.update(trayState());
      },
      quit: () => {
        quitting = true;
        app.quit();
      },
    },
    trayState(),
  );
  registerIpc();
  // display 相关 API 只有 app ready 之后才可用。
  screen.on("display-removed", refitWindowsToDisplays);
  screen.on("display-metrics-changed", refitWindowsToDisplays);
  console.log("[desktop] 托盘已创建");

  const target = await resolveStartupTarget();
  backend = target.server;
  startupUrl = target.url;
  console.log(`[desktop] 加载 ${target.url}`);
  try {
    await mainWindow.loadURL(target.url);
  } catch (error) {
    console.error(`[desktop] 页面加载失败：${describe(error)}`);
  }
  mainWindow.show();
  morphGraceUntil = Date.now() + 1500;

  if (process.env.XDER_DESKTOP_PROBE === "1" && mainWindow) {
    const win = mainWindow;
    void runHotReloadProbe(win)
      .catch((error: unknown) => {
        console.error(`[probe] 失败：${describe(error)}`);
      })
      .finally(() => {
        quitting = true;
        app.quit();
      });
  }

  if (process.env.XDER_DESKTOP_SELFTEST === "1" && mainWindow) {
    const win = mainWindow;
    void runWindowSelfTest(win, {
      enterForeground,
      scheduleCompanion,
      getMode: () => trayState().mode,
      isCompanionCapable: () => companionCapable,
    })
      .catch((error: unknown) => {
        console.error(`[selftest] 失败：${describe(error)}`);
      })
      .finally(() => {
        quitting = true;
        app.quit();
      });
  }
}

// --- 应用生命周期 --------------------------------------------------------

function registerAppHandlers(): void {
  app.on("certificate-error", (event, _webContents, url, error, certificate, callback) => {
    if (trustLocalCertificate(url, error, certificate.issuerName)) {
      event.preventDefault();
      callback(true);
      return;
    }
    console.warn(`[desktop] 拒绝证书 ${error} ${url}`);
    callback(false);
  });

  // 联合开发的父进程先请求正常退出，等单实例锁释放后再启动新版。
  if (isDevelopmentShell() && process.env.XDER_DESKTOP_WATCH === "1" && process.send) {
    const quitDev = () => {
      if (!quitting) app.quit();
    };
    process.on("message", (message: unknown) => {
      if (message === "xder:dev-quit") quitDev();
    });
    process.once("disconnect", quitDev);
  }

  app.on("before-quit", () => {
    quitting = true;
    cancelScheduledCompanion();
    clearHandoff();
    // 还没落盘的窗口位置在退出前补一次。
    if (boundsSaveTimer) {
      clearTimeout(boundsSaveTimer);
      boundsSaveTimer = null;
    }
    saveForegroundBounds();
  });

  app.on("will-quit", () => {
    backend?.dispose();
    backend = null;
    if (companionWindow && !companionWindow.isDestroyed()) companionWindow.destroy();
    companionWindow = null;
    trayHandle?.destroy();
    trayHandle = null;
  });

  // 常驻应用：窗口关到托盘后不因没有窗口而退出。
  app.on("window-all-closed", () => {});

  app.on("activate", () => {
    if (!mainWindow || mainWindow.isDestroyed()) return;
    enterForeground("activate");
  });

  app.on("second-instance", () => {
    if (!mainWindow || mainWindow.isDestroyed()) return;
    enterForeground("second-instance");
  });
}

if (!app.requestSingleInstanceLock()) {
  app.quit();
} else {
  registerAppHandlers();
  void app
    .whenReady()
    .then(start)
    .catch((error: unknown) => {
      console.error(`[desktop] 启动失败：${describe(error)}`);
      dialog.showErrorBox("XDerChatBot 桌面宿主启动失败", describe(error));
      quitting = true;
      app.quit();
    });
}
