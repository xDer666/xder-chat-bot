#!/usr/bin/env node
import { spawn, spawnSync } from "node:child_process";
import { existsSync } from "node:fs";
import { createRequire } from "node:module";
import { join } from "node:path";
import { fileURLToPath } from "node:url";

/*
 * 桌面宿主启动器。
 * 默认是开发外壳：复用 npm run dev 已经跑起来的 Vite 4311 与 Go 4310，
 * 宿主只负责窗口、托盘和形态切换。--prod 时由 Electron 自己拉起 xder-server。
 */
const root = fileURLToPath(new URL("../", import.meta.url));
const desktopDir = join(root, "apps", "desktop");
const production = process.argv.includes("--prod");

const requireFromDesktop = createRequire(join(desktopDir, "package.json"));
let electronBinary;
try {
  electronBinary = requireFromDesktop("electron");
} catch {
  console.error(
    "[desktop] 没有找到 electron。先在仓库根运行 npm install（会下载 Electron 运行时）。",
  );
  process.exit(1);
}

// 先做一次增量编译，保证 dist/main.js 与源码一致。
const tsc = join(root, "node_modules", "typescript", "bin", "tsc");
if (existsSync(tsc)) {
  const build = spawnSync(process.execPath, [tsc, "-p", desktopDir], {
    cwd: root,
    stdio: "inherit",
    windowsHide: true,
  });
  if (build.status !== 0) {
    console.error("[desktop] TypeScript 编译失败，未启动。");
    process.exit(build.status ?? 1);
  }
} else {
  console.warn("[desktop] 找不到 typescript，跳过编译，直接使用现有 dist/。");
}

if (!existsSync(join(desktopDir, "dist", "main.js"))) {
  console.error("[desktop] dist/main.js 不存在，先运行 npm run build --workspace @xder/desktop。");
  process.exit(1);
}

const env = { ...process.env };
// 环境里预置了 ELECTRON_RUN_AS_NODE=1（供其他工具使用）。带着它启动 electron.exe
// 会退化成纯 Node，require("electron") 拿不到 app / BrowserWindow，必须清掉。
delete env.ELECTRON_RUN_AS_NODE;
if (!production) {
  env.XDER_DESKTOP_DEV = "1";
  // 不替用户填 XDER_DESKTOP_URL：留空时主进程会自己补上聊天页路径。
  if (!process.env.XDER_DESKTOP_URL) delete env.XDER_DESKTOP_URL;
}

console.log(`[desktop] ${production ? "生产" : "开发外壳"}模式：${desktopDir}`);
if (!production) {
  console.log("[desktop] 复用 npm run dev 的 Vite 4311 与 Go 4310；请先确认它已在运行。");
}

const child = spawn(electronBinary, [desktopDir], {
  cwd: root,
  env,
  stdio: "inherit",
});
child.once("error", (error) => {
  console.error(`[desktop] 启动失败：${error.message}`);
  process.exit(1);
});
child.once("exit", (code, signal) => {
  process.exit(code ?? (signal ? 1 : 0));
});
