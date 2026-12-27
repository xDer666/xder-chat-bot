import { spawn, type ChildProcess } from "node:child_process";
import { existsSync } from "node:fs";
import { join } from "node:path";

/**
 * 生产形态由桌面宿主自己拉起 Go 后端（xder-server），并负责退出时收尾；
 * 开发形态复用 npm run dev（Vite 4311 + Go 4310），宿主只当外壳，不重复起后端。
 */

export interface ServerHandle {
  readonly baseUrl: string;
  /** 同步结束子进程；Windows 需要整棵进程树一起收掉。 */
  dispose(): void;
}

export interface ServerOptions {
  readonly binaryPath: string;
  readonly port: number;
  readonly dataDir?: string;
}

/** 开发外壳模式：由 root 脚本以 XDER_DESKTOP_DEV=1 启动。 */
export function isDevelopmentShell(): boolean {
  return process.env.XDER_DESKTOP_DEV === "1";
}

/** 按优先级找 xder-server：环境变量覆盖 → 仓库构建产物 → 随包 bin。 */
export function resolveServerBinary(appRoot: string): string | null {
  const override = process.env.XDER_SERVER_BIN?.trim();
  if (override && existsSync(override)) return override;
  const name = process.platform === "win32" ? "xder-server.exe" : "xder-server";
  const candidates = [
    join(appRoot, "apps", "server", "bin", name),
    join(appRoot, "bin", name),
    join(process.resourcesPath ?? "", "bin", name),
  ];
  for (const candidate of candidates) {
    if (candidate.length > 0 && existsSync(candidate)) return candidate;
  }
  return null;
}

export function startServer(options: ServerOptions): ServerHandle {
  const env: NodeJS.ProcessEnv = {
    ...process.env,
    XDER_PORT: String(options.port),
    XDER_HTTPS: "0",
  };
  if (options.dataDir) env.XDER_DATA_DIR = options.dataDir;

  const child: ChildProcess = spawn(options.binaryPath, [], {
    env,
    stdio: "inherit",
    windowsHide: true,
  });

  child.once("error", (error) => {
    console.error(`[desktop] xder-server 启动失败：${error.message}`);
  });

  return {
    baseUrl: `http://127.0.0.1:${options.port}`,
    dispose: () => {
      if (child.pid === undefined || child.exitCode !== null) return;
      if (process.platform === "win32") {
        spawn("taskkill", ["/pid", String(child.pid), "/T", "/F"], {
          stdio: "ignore",
          windowsHide: true,
        });
        return;
      }
      try {
        child.kill("SIGTERM");
      } catch {
        // 子进程可能已经退出。
      }
    },
  };
}

/** 轮询 /api/v1/status，等后端真正可服务再加载页面。 */
export async function waitForServer(
  baseUrl: string,
  options: { readonly timeoutMs?: number; readonly intervalMs?: number } = {},
): Promise<void> {
  const timeoutMs = options.timeoutMs ?? 30_000;
  const intervalMs = options.intervalMs ?? 250;
  const deadline = Date.now() + timeoutMs;
  const url = `${baseUrl}/api/v1/status`;
  while (Date.now() < deadline) {
    try {
      const response = await fetch(url, { signal: AbortSignal.timeout(2_000) });
      if (response.ok) return;
    } catch {
      // 后端还没起来，继续等。
    }
    await new Promise((resolve) => setTimeout(resolve, intervalMs));
  }
  throw new Error(`Go 后端在 ${timeoutMs}ms 内没有就绪：${url}`);
}
