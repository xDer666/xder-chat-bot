import { createRequire } from "node:module";
import { join } from "node:path";

/** 单独启动和联合开发都从桌面 workspace 解析 Electron，兼容依赖未提升的安装。 */
export function desktopLaunch(desktopDir, baseEnv, production = false) {
  const requireFromDesktop = createRequire(join(desktopDir, "package.json"));
  let electronBinary;
  try {
    electronBinary = requireFromDesktop("electron");
  } catch {
    throw new Error("没有找到 electron。先在仓库根运行 npm install（会下载 Electron 运行时）。");
  }
  const env = { ...baseEnv };
  // 继承该变量会让 electron.exe 退化为普通 Node 进程。
  delete env.ELECTRON_RUN_AS_NODE;
  if (!production) {
    env.XDER_DESKTOP_DEV = "1";
    if (!env.XDER_DESKTOP_URL) delete env.XDER_DESKTOP_URL;
  }
  return { electronBinary, env };
}
