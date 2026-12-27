import { spawn } from "node:child_process";
import { fileURLToPath } from "node:url";

/*
 * 生产式启动（npm start）：一个小世界 + 一层 https 反代 + Go 后端。
 * 世界或代理起不来只让「小世界」入口不可用，聊天本身照常。
 */
const here = fileURLToPath(new URL(".", import.meta.url));
const children = new Set();
let stopping = false;

function start(label, script) {
  const child = spawn(process.execPath, [here + script], { stdio: "inherit" });
  children.add(child);
  child.once("exit", (code, signal) => {
    children.delete(child);
    if (!stopping) process.stderr.write(`[start] ${label} 已退出（${signal ?? `exit ${code ?? 1}`}）\n`);
  });
  child.once("error", (error) => {
    children.delete(child);
    process.stderr.write(`[start] ${label} 启动失败：${error.message}\n`);
  });
  return child;
}

function stop(code) {
  if (stopping) return;
  stopping = true;
  for (const child of children) child.kill();
  process.exit(code);
}

process.once("SIGINT", () => stop(0));
process.once("SIGTERM", () => stop(0));
if (process.platform === "win32") process.once("SIGBREAK", () => stop(0));

start("小世界", "world-server.mjs");
start("小世界代理", "world-proxy.mjs");
const backend = start("Go 后端", "run-xder-go.mjs");
backend.removeAllListeners("exit");
backend.once("exit", (code) => stop(code ?? 1));
