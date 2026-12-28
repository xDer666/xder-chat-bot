import { existsSync, readFileSync } from "node:fs";
import { get as httpGet } from "node:http";
import { get as httpsGet } from "node:https";
import { join } from "node:path";
import { setTimeout as delay } from "node:timers/promises";
import ts from "typescript";
import { desktopLaunch } from "./desktop-launch.mjs";

// 只在启动期间探测。通过 Vite 的代理确认前端与后端都已就绪，而非只检查端口。
async function waitForDevServer(caCert, signal) {
  const ca = caCert ? readFileSync(caCert) : undefined;
  const get = ca ? httpsGet : httpGet;
  const deadline = Date.now() + 45_000;
  while (Date.now() < deadline) {
    signal.throwIfAborted();
    const ready = await new Promise((resolve) => {
      const req = get({
        hostname: "127.0.0.1",
        port: 4311,
        path: "/api/v1/status",
        ca,
        signal: AbortSignal.any([signal, AbortSignal.timeout(2000)]),
      }, (res) => {
        res.resume();
        resolve(res.statusCode === 200 && res.headers["content-type"]?.includes("application/json"));
      });
      req.on("error", () => resolve(false));
    });
    if (ready) return;
    await delay(250, undefined, { signal });
  }
  throw new Error("等待 Vite 4311 和 Go 4310 就绪超时，请检查上方的服务日志。");
}

/** 由开发主进程统一管理 Electron；普通 npm run dev 不加载 TypeScript 监听器。 */
export function watchDesktop({ root, viteEnv, caCert, spawnManaged, waitForExit, stopChild, stop }) {
  const desktopDir = join(root, "apps", "desktop");
  const { electronBinary, env } = desktopLaunch(desktopDir, viteEnv);
  env.XDER_DESKTOP_WATCH = "1";
  const controller = new AbortController();
  const { signal } = controller;
  let current = null;
  let generation = 0;

  function fail(error) {
    if (signal.aborted) return;
    console.error(`[desktop] ${error.message}`);
    void stop(1);
  }

  async function quitCurrent() {
    const child = current;
    current = null; // 区分有意重启与用户从托盘退出。
    if (!child?.pid || child.exitCode !== null || child.signalCode !== null) return;
    if (child.connected) {
      // 进程可能恰好断开，是否退出以 exit 事件为准。
      child.send("xder:dev-quit", () => {});
      if (await waitForExit(child, 2500)) return;
    }
    await stopChild(child);
    if (child.exitCode === null && child.signalCode === null) {
      throw new Error("旧桌面进程未退出，取消启动新实例。");
    }
  }

  // 首次加载等待服务。连续保存时串行替换；等待期间有更新的成功版本就跳过旧版。
  let queue = waitForDevServer(caCert, signal).catch(fail);
  function restart() {
    const build = ++generation;
    queue = queue.then(async () => {
      if (signal.aborted || build !== generation) return;
      for (const file of ["main.js", "preload.js"]) {
        if (!existsSync(join(desktopDir, "dist", file))) {
          console.error(`[desktop] 缺少 ${file}，保留当前实例，等待下次编译。`);
          return;
        }
      }
      await quitCurrent();
      if (signal.aborted || build !== generation) return;
      const child = spawnManaged(electronBinary, [desktopDir], {
        cwd: root,
        env,
        stdio: ["inherit", "inherit", "inherit", "ipc"],
      });
      current = child;
      child.once("error", fail);
      child.once("exit", (code, exitSignal) => {
        if (child !== current || signal.aborted) return;
        current = null;
        console.log(`[desktop] 桌面已退出（${exitSignal ?? code}），停止联合开发。`);
        void stop(code ?? 1);
      });
      child.once("spawn", () => console.log(`[desktop] 已启动 Electron（pid ${child.pid}）`));
    }).catch(fail);
  }

  const host = ts.createWatchCompilerHost(
    join(desktopDir, "tsconfig.json"),
    { noEmitOnError: true },
    ts.sys,
    ts.createEmitAndSemanticDiagnosticsBuilderProgram,
    (diagnostic) => console.error(ts.formatDiagnostics([diagnostic], {
      getCurrentDirectory: ts.sys.getCurrentDirectory,
      getCanonicalFileName: (name) => name,
      getNewLine: () => ts.sys.newLine,
    }).trimEnd()),
    (_diagnostic, _newLine, _options, errorCount) => {
      // 仅一轮 emit 完成的汇总事件带有 errorCount，不解析本地化日志。
      if (errorCount === 0) restart();
      else if (errorCount > 0) {
        console.warn("[desktop] 编译失败，不启动或替换窗口；保存修复后自动重试。");
      }
    },
  );
  console.log("[desktop] 正在监听桌面工程；前端热更新不会触发桌面重启。");
  const watcher = ts.createWatchProgram(host);
  return async () => {
    controller.abort();
    watcher.close();
    await queue;
    await quitCurrent();
  };
}
