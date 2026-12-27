import { app, BrowserWindow, dialog, ipcMain, screen } from "electron";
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
import {
  COMPANION_MIN_SIZE,
  companionBounds,
  defaultForegroundBounds,
  FOREGROUND_MIN_SIZE,
  MORPH_DELAY_MS,
  restoreForegroundBounds,
  type Rect,
  type WindowMode,
} from "./windowState";

const APP_ROOT = join(__dirname, "..", "..", "..");
const ASSET_DIR = join(__dirname, "..", "assets");
/** 开发外壳默认连 Vite（复用 npm run dev 的热更新），生产连宿主自己拉起的 Go 后端。 */
const DEV_ORIGIN = "https://127.0.0.1:4311";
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

let mainWindow: BrowserWindow | null = null;
let trayHandle: TrayHandle | null = null;
let backend: ServerHandle | null = null;
let mode: WindowMode = "foreground";
let foregroundBounds: Rect | null = null;
let foregroundMaximized = false;
let morphTimer: ReturnType<typeof setTimeout> | null = null;
let morphReason: "blur" | "minimize" = "blur";
let autoCompanion = true;
let companionPaused = false;
/** 当前页面是否有立绘可展示，由 Web 侧上报；false 时不做失焦自动变形。 */
let companionCapable = false;
/** 启动后这段时间内的失焦不算数，避开 show() 造成的 focus/blur 抖动。 */
let morphGraceUntil = 0;
/** 变形过程中 restore()/再激活会触发 focus，这段时间内不把它当成「回到聊天」。 */
let suppressFocusRestore = false;
let dragRegionKey: string | null = null;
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
  return { mode, autoCompanion, paused: companionPaused };
}

function publishMode(): void {
  const win = mainWindow;
  if (win && !win.isDestroyed()) {
    win.webContents.send(MODE_CHANNEL, mode);
  }
  trayHandle?.update(trayState());
}

function cancelScheduledCompanion(): void {
  if (!morphTimer) return;
  clearTimeout(morphTimer);
  morphTimer = null;
}

function scheduleCompanion(reason: "blur" | "minimize"): void {
  if (!autoCompanion || companionPaused) return;
  if (!companionCapable) return;
  if (mode !== "foreground") return;
  if (Date.now() < morphGraceUntil) return;
  const win = mainWindow;
  if (!win || win.isDestroyed()) return;
  // 最小化时 isVisible() 已经是 false，但这时正是要变形的场景，不能据此返回；
  // 真正收进托盘（hide）时 isVisible() 为 false 且没有最小化，才跳过。
  if (!win.isVisible() && !win.isMinimized()) return;
  morphReason = reason;
  cancelScheduledCompanion();
  morphTimer = setTimeout(() => {
    morphTimer = null;
    const current = mainWindow;
    if (!current || current.isDestroyed() || mode !== "foreground") return;
    // 这里不再复查 isFocused()/isMinimized()：窗口重新获得焦点或从小化恢复时，
    // focus/restore 事件已经取消了定时器。再查一次会让手动触发和部分平台
    // 的焦点状态卡住变形。
    enterCompanion("auto");
  }, MORPH_DELAY_MS);
}

function enterCompanion(source: "auto" | "tray" | "ipc"): void {
  const win = mainWindow;
  if (!win || win.isDestroyed()) return;
  cancelScheduledCompanion();
  if (mode === "companion") return;

  if (!win.isMinimized()) {
    foregroundBounds = win.getNormalBounds();
    foregroundMaximized = win.isMaximized();
  }
  const wasMinimized = win.isMinimized();
  // restore 会把窗口重新激活并触发 focus；那段 focus 不能被当成「用户回到聊天」，
  // 否则刚变成立绘就立刻弹回前台。
  suppressFocusRestore = true;
  if (wasMinimized) win.restore();
  if (win.isMaximized()) win.unmaximize();

  mode = "companion";
  clearForegroundDragRegion();
  // 立绘形态比前台小，先放开前台的最小尺寸再改 bounds，否则窗口会被抬到下限。
  win.setMinimumSize(COMPANION_MIN_SIZE.width, COMPANION_MIN_SIZE.height);
  win.setResizable(false);
  win.setMaximizable(false);
  win.setFullScreenable(false);

  const workArea = screen.getDisplayMatching(win.getBounds()).workArea;
  win.setBounds(companionBounds(workArea));
  win.setAlwaysOnTop(true, "screen-saver");
  win.showInactive();
  // 从最小化恢复时焦点已经落到窗口上，主动还回去，用户再点才会触发 focus 回前台。
  if (wasMinimized) win.blur();
  setTimeout(() => {
    suppressFocusRestore = false;
  }, 350);
  console.log(`[desktop] → 立绘形态（${source}）`);
  publishMode();
}

function enterForeground(source: string): void {
  const win = mainWindow;
  if (!win || win.isDestroyed()) return;
  cancelScheduledCompanion();
  if (mode === "foreground") {
    win.show();
    win.focus();
    return;
  }

  mode = "foreground";
  win.setAlwaysOnTop(false);
  win.setMinimumSize(FOREGROUND_MIN_SIZE.width, FOREGROUND_MIN_SIZE.height);
  win.setResizable(true);
  win.setMaximizable(true);
  win.setFullScreenable(true);

  const workArea = screen.getDisplayMatching(win.getBounds()).workArea;
  win.setBounds(restoreForegroundBounds(foregroundBounds, workArea));
  win.show();
  win.focus();
  if (foregroundMaximized) win.maximize();
  installForegroundDragRegion();
  console.log(`[desktop] → 前台（${source}）`);
  publishMode();
}

// --- 无边框窗口的拖拽带 ------------------------------------------------

const DRAG_BAND_CSS = [
  "html::before{content:'';position:fixed;top:0;left:0;right:0;",
  `height:${DRAG_BAND_HEIGHT}px;`,
  "-webkit-app-region:drag;z-index:2147483647;background:transparent;}",
].join("");

/** 无边框窗口没有系统标题栏，在前台注入一条窄拖拽带，立绘形态再撤掉。 */
function installForegroundDragRegion(): void {
  const win = mainWindow;
  if (!win || win.isDestroyed() || dragRegionKey) return;
  void win.webContents
    .insertCSS(DRAG_BAND_CSS)
    .then((key) => {
      dragRegionKey = key;
    })
    .catch((error: unknown) => {
      console.warn(`[desktop] 拖拽带注入失败：${describe(error)}`);
    });
}

function clearForegroundDragRegion(): void {
  const win = mainWindow;
  const key = dragRegionKey;
  dragRegionKey = null;
  if (!win || win.isDestroyed() || !key) return;
  void win.webContents.removeInsertedCSS(key).catch(() => {
    // 页面已经卸载时 removeInsertedCSS 会失败，忽略即可。
  });
}

// --- 窗口 ----------------------------------------------------------------

function createMainWindow(): BrowserWindow {
  const workArea = screen.getPrimaryDisplay().workArea;
  const bounds = defaultForegroundBounds(workArea);
  foregroundBounds = bounds;

  const win = new BrowserWindow({
    x: bounds.x,
    y: bounds.y,
    width: bounds.width,
    height: bounds.height,
    show: false,
    // 透明度只能在创建时决定（没有 setTransparent），单窗口要同时支持前台和立绘形态，
    // 所以从创建起就是无边框透明窗口；前台靠页面自己的背景铺满。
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
  win.on("focus", () => {
    console.log("[desktop] 事件：窗口获得焦点");
    cancelScheduledCompanion();
    if (suppressFocusRestore) return;
    if (mode === "companion") enterForeground("focus");
  });
  win.on("restore", () => {
    console.log("[desktop] 事件：窗口恢复");
    cancelScheduledCompanion();
  });
  win.on("close", (event) => {
    if (quitting) return;
    // 常驻应用：关窗口只是收进托盘，不丢会话和草稿。
    event.preventDefault();
    win.hide();
  });
  win.on("closed", () => {
    mainWindow = null;
  });
  win.webContents.on("did-fail-load", (_event, code, description, failedUrl) => {
    console.error(`[desktop] 页面加载失败 ${code} ${description} ${failedUrl}`);
  });

  return win;
}

// --- 启动 ----------------------------------------------------------------

function registerIpc(): void {
  ipcMain.handle("desktop:get-window-mode", () => mode);
  ipcMain.handle("desktop:open-main", () => {
    enterForeground("ipc");
  });
  ipcMain.handle("desktop:enter-companion", () => {
    enterCompanion("ipc");
  });
  ipcMain.on("desktop:set-companion-capable", (_event, capable: unknown) => {
    companionCapable = capable === true;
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
        publishMode();
      },
      setCompanionPaused: (paused) => {
        companionPaused = paused;
        if (paused) cancelScheduledCompanion();
        publishMode();
      },
      quit: () => {
        quitting = true;
        app.quit();
      },
    },
    trayState(),
  );
  registerIpc();
  console.log("[desktop] 托盘已创建");

  const target = await resolveStartupTarget();
  backend = target.server;
  console.log(`[desktop] 加载 ${target.url}`);
  try {
    await mainWindow.loadURL(target.url);
  } catch (error) {
    console.error(`[desktop] 页面加载失败：${describe(error)}`);
  }
  mainWindow.show();
  installForegroundDragRegion();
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
      getMode: () => mode,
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

  app.on("before-quit", () => {
    quitting = true;
    cancelScheduledCompanion();
  });

  app.on("will-quit", () => {
    backend?.dispose();
    backend = null;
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
