#!/usr/bin/env node
import { spawn, spawnSync } from "node:child_process";
import {
  existsSync,
  mkdirSync,
  mkdtempSync,
  readFileSync,
  readdirSync,
  rmSync,
  statSync,
} from "node:fs";
import { createServer } from "node:http";
import { tmpdir } from "node:os";
import { join, relative, resolve } from "node:path";
import { fileURLToPath } from "node:url";
import { executablePath, runtimeLaunchEnvironment } from "./lib/go-toolchain.mjs";
import { certificateDirectory, lanAddresses } from "./lib/paths.mjs";

const filePath = (relativePath) =>
  fileURLToPath(new URL(relativePath, import.meta.url));
const root = filePath("../");
const serverRoot = filePath("../apps/server");
const vite = filePath("../node_modules/vite/bin/vite.js");
const buildServer = filePath("./build-server.mjs");
const runXderGo = filePath("./run-xder-go.mjs");
const POLL_INTERVAL_MS = 700;

function isFalseFlag(value) {
  return ["0", "false"].includes((value ?? "").trim().toLowerCase());
}

const loopbackOnly = isFalseFlag(process.env.XDER_LAN);
const httpForced =
  isFalseFlag(process.env.XDER_HTTPS) ||
  isFalseFlag(process.env.XDER_VITE_HTTPS);
const baseEnv = { ...process.env, XDER_PORT: "4310" };
// Development keeps the API behind Vite's proxy on HTTP; browsers get HTTPS from Vite.
const apiEnv = { ...baseEnv, XDER_HTTPS: "0" };

const children = new Set();
const expectedExits = new WeakSet();
let stopping = false;
let helper = null;
let backendChild = null;
let activeOutputDirectory = null;
let runDirectory = null;
let sourceTimer = null;
let rebuildTimer = null;
let rebuildRunning = false;
let rebuildPending = false;
let lastSourceSignature = "";
let buildCounter = 0;
let certs = null;

function ensureDevCertificates() {
  const result = spawnSync(
    process.execPath,
    [runXderGo, "cert", "--quiet"],
    {
      cwd: root,
      env: baseEnv,
      encoding: "utf8",
      windowsHide: true,
    },
  );
  if (result.error) throw result.error;
  if (result.status !== 0) {
    throw new Error(
      (result.stderr || result.stdout || `exit ${result.status ?? 1}`).trim(),
    );
  }
  const dir = certificateDirectory(baseEnv);
  const paths = {
    dir,
    caCert: join(dir, "ca.crt"),
    caCer: join(dir, "xder-local-ca.cer"),
    cert: join(dir, "server.crt"),
    key: join(dir, "server.key"),
  };
  for (const file of [paths.caCert, paths.caCer, paths.cert, paths.key]) {
    if (!existsSync(file)) throw new Error(`证书文件缺失：${file}`);
  }
  return paths;
}

function startCertificateHelper(certificates) {
  const cer = readFileSync(certificates.caCer);
  const crt = readFileSync(certificates.caCert);
  const phoneHost = hosts.find((host) => host !== "127.0.0.1") ?? "127.0.0.1";
  const page = readFileSync(filePath("./cert-install.html"), "utf8").replaceAll(
    "__WEB_URL__",
    `https://${phoneHost}:4311`,
  );
  const helperServer = createServer((request, response) => {
    const pathname = new URL(
      request.url ?? "/",
      "http://cert.invalid",
    ).pathname;
    if (request.method !== "GET" && request.method !== "HEAD") {
      response.writeHead(405, { Allow: "GET, HEAD" });
      response.end();
      return;
    }
    if (pathname === "/" || pathname === "/index.html") {
      response.writeHead(200, {
        "Content-Type": "text/html; charset=utf-8",
        "Cache-Control": "no-store",
      });
      response.end(request.method === "HEAD" ? undefined : page);
      return;
    }
    if (pathname === "/xder-local-ca.cer" || pathname === "/xder-local-ca.crt") {
      const isDer = pathname.endsWith(".cer");
      const body = isDer ? cer : crt;
      response.writeHead(200, {
        "Content-Type": isDer
          ? "application/x-x509-ca-cert"
          : "application/x-pem-file",
        "Content-Disposition":
          `attachment; filename="xder-local-ca${isDer ? ".cer" : ".crt"}"`,
        "Content-Length": body.length,
        "Cache-Control": "no-store",
      });
      response.end(request.method === "HEAD" ? undefined : body);
      return;
    }
    response.writeHead(404, { "Content-Type": "text/plain; charset=utf-8" });
    response.end("Not found");
  });
  helperServer.on("error", (error) => {
    console.warn(
      `[dev] 证书安装引导页启动失败（${error.code ?? error.message}）；不影响 HTTPS 本身。`,
    );
  });
  helperServer.listen(4312, loopbackOnly ? "127.0.0.1" : "0.0.0.0", () => {
    for (const host of hosts) {
      console.log(`[dev] 证书安装引导页: http://${host}:4312/`);
    }
  });
  return helperServer;
}

function cleanupRunDirectory() {
  if (!runDirectory) return;
  const directory = runDirectory;
  runDirectory = null;
  try {
    rmSync(directory, {
      recursive: true,
      force: true,
      maxRetries: 3,
      retryDelay: 100,
    });
  } catch (error) {
    if (!stopping) {
      console.warn(
        `[dev] 清理临时构建目录失败：${directory}（${error instanceof Error ? error.message : String(error)}）`,
      );
    }
  }
}

function removeTemporaryBuild(directory) {
  try {
    rmSync(directory, {
      recursive: true,
      force: true,
      maxRetries: 2,
      retryDelay: 100,
    });
  } catch {
    // Best-effort cleanup; the whole run directory is removed on exit.
  }
}

function nextBuildDirectory() {
  buildCounter += 1;
  return join(runDirectory, `build-${buildCounter}`);
}

function runInitialBuild(directory) {
  console.log("[dev] 首次构建 Go 后端（xder-server）…");
  const result = spawnSync(
    process.execPath,
    [buildServer, "--output", directory, "--only", "xder-server"],
    { cwd: root, env: baseEnv, stdio: "inherit", windowsHide: true },
  );
  if (result.error) {
    console.error(`[dev] 无法运行 Go 构建 helper：${result.error.message}`);
    return false;
  }
  if (result.status !== 0) {
    console.error("[dev] Go 后端初始构建失败，未启动开发服务。");
    return false;
  }
  return true;
}

function hasExited(child) {
  return child.exitCode !== null || child.signalCode !== null;
}

function killTreeSync(child, signal) {
  if (!child.pid || hasExited(child)) return;
  if (process.platform === "win32") {
    const result = spawnSync(
      "taskkill",
      ["/pid", String(child.pid), "/T", "/F"],
      { stdio: "ignore", windowsHide: true },
    );
    if (result.error || result.status !== 0) {
      try {
        child.kill();
      } catch {
        // The child may have exited between the check and taskkill.
      }
    }
    return;
  }
  try {
    process.kill(-child.pid, signal);
  } catch {
    try {
      child.kill(signal);
    } catch {
      // The child may have exited between the check and process.kill.
    }
  }
}

function waitForExit(child, timeoutMs) {
  if (hasExited(child)) return Promise.resolve(true);
  return new Promise((resolveExit) => {
    let settled = false;
    const finish = (value) => {
      if (settled) return;
      settled = true;
      clearTimeout(timer);
      child.off("exit", onExit);
      resolveExit(value);
    };
    const onExit = () => finish(true);
    const timer = setTimeout(() => finish(false), timeoutMs);
    child.once("exit", onExit);
  });
}

async function stopChild(child, graceMs = 3000) {
  if (!child) return;
  if (hasExited(child)) {
    children.delete(child);
    return;
  }
  killTreeSync(child, "SIGTERM");
  if (await waitForExit(child, process.platform === "win32" ? 2000 : graceMs)) {
    children.delete(child);
    return;
  }
  killTreeSync(child, "SIGKILL");
  if (await waitForExit(child, 2000)) children.delete(child);
}

function spawnManaged(command, args, options) {
  const child = spawn(command, args, {
    ...options,
    detached: process.platform !== "win32",
  });
  children.add(child);
  return child;
}

/**
 * 小世界是独立项目（E:/Codes/dafeiyu-room，默认 5200）。这里只起我们的 https 反代，
 * 让聊天页能把 http 的世界服务安全嵌进来；代理起不来只影响那一个入口，
 * 不该拖垮整个开发服务。
 */
function startWorldProxy(env) {
  const child = spawnManaged(process.execPath, [filePath("./world-proxy.mjs")], {
    cwd: filePath(".."),
    env,
    stdio: "inherit",
  });
  child.once("error", (error) => {
    children.delete(child);
    console.warn(`[dev] 小世界代理未启动：${error.message}`);
  });
  child.once("exit", (code, signal) => {
    children.delete(child);
    if (stopping) return;
    console.warn(`[dev] 小世界代理已退出（${signal ?? `exit ${code ?? 1}`}），聊天里的「小世界」会显示未启动`);
  });
  return child;
}

/** 内置小世界（apps/world）本身；起不来只影响「小世界」入口。 */
function startWorldServer(env) {
  const child = spawnManaged(process.execPath, [filePath("./world-server.mjs")], {
    cwd: filePath(".."),
    env,
    stdio: "inherit",
  });
  child.once("error", (error) => {
    children.delete(child);
    console.warn(`[dev] 小世界服务未启动：${error.message}`);
  });
  child.once("exit", (code, signal) => {
    children.delete(child);
    if (stopping) return;
    console.warn(`[dev] 小世界服务已退出（${signal ?? `exit ${code ?? 1}`}）`);
  });
  return child;
}

async function stop(code) {
  if (stopping) return;
  stopping = true;
  process.exitCode = code ?? 0;
  if (sourceTimer) {
    clearInterval(sourceTimer);
    sourceTimer = null;
  }
  if (rebuildTimer) {
    clearTimeout(rebuildTimer);
    rebuildTimer = null;
  }
  if (helper) {
    helper.close();
    helper = null;
  }
  const running = [...children];
  await Promise.allSettled(
    running.map((child) => stopChild(child, 3000)),
  );
  cleanupRunDirectory();
  process.exit(process.exitCode ?? 0);
}

function onProcessExit() {
  if (sourceTimer) clearInterval(sourceTimer);
  if (rebuildTimer) clearTimeout(rebuildTimer);
  for (const child of children) killTreeSync(child, "SIGKILL");
  cleanupRunDirectory();
}

function startBackend(outputDirectory) {
  const binary = executablePath("xder-server", outputDirectory);
  const child = spawnManaged(binary, [], {
    cwd: root,
    env: runtimeLaunchEnvironment(outputDirectory, apiEnv),
    stdio: "inherit",
  });
  backendChild = child;
  if (child.pid) console.log(`[dev] Go 后端已启动（pid ${child.pid}）`);
  child.once("error", (error) => {
    children.delete(child);
    if (backendChild === child) backendChild = null;
    if (!stopping) console.error(`[dev] Go 后端启动失败：${error.message}`);
  });
  child.once("exit", (code, signal) => {
    children.delete(child);
    if (backendChild === child) backendChild = null;
    if (!stopping && !expectedExits.has(child)) {
      console.warn(
        `[dev] Go 后端已退出（${signal ?? `exit ${code ?? 1}`}）；等待代码变更后自动重建。`,
      );
    }
  });
}

function startVite(viteEnv) {
  const child = spawnManaged(process.execPath, [vite], {
    cwd: filePath("../apps/web"),
    env: viteEnv,
    stdio: "inherit",
  });
  child.once("error", (error) => {
    children.delete(child);
    console.error(`[dev] Vite 启动失败：${error.message}`);
    void stop(1);
  });
  child.once("exit", (code, signal) => {
    children.delete(child);
    if (stopping) return;
    console.error(
      `[dev] Vite 已退出（${signal ?? `exit ${code ?? 1}`}）`,
    );
    void stop(code ?? 1);
  });
  return child;
}

function startMemoryIfEnabled() {
  if (isFalseFlag(process.env.XDER_MEMORY_AUTOSTART)) return;
  const memory = spawnManaged(
    process.execPath,
    [filePath("./memory-service.mjs"), "--optional"],
    { cwd: root, env: baseEnv, stdio: "inherit" },
  );
  memory.once("exit", (code) => {
    children.delete(memory);
    if (!stopping && code !== 0) {
      console.warn(
        `[dev] 记忆服务未运行（exit ${code ?? 1}）；聊天会继续，不带长期记忆。`,
      );
    }
  });
  memory.once("error", (error) => {
    children.delete(memory);
    if (!stopping) console.warn(`[dev] 记忆服务启动失败：${error.message}`);
  });
}

function collectSourceState() {
  const state = new Map();
  const watchedNames = new Set(["go.mod", "go.sum"]);
  const walk = (directory) => {
    let entries;
    try {
      entries = readdirSync(directory, { withFileTypes: true });
    } catch {
      return;
    }
    for (const entry of entries) {
      if (
        entry.name === "bin" ||
        entry.name === "node_modules" ||
        entry.name === ".git"
      ) {
        continue;
      }
      const fullPath = join(directory, entry.name);
      if (entry.isDirectory()) {
        walk(fullPath);
        continue;
      }
      if (!entry.isFile()) continue;
      if (
        !entry.name.endsWith(".go") &&
        !entry.name.endsWith(".sql") &&
        !watchedNames.has(entry.name)
      ) {
        continue;
      }
      try {
        const info = statSync(fullPath);
        state.set(relative(serverRoot, fullPath), `${info.mtimeMs}:${info.size}`);
      } catch {
        // A file may be replaced while it is being scanned; the next poll sees it.
      }
    }
  };
  walk(serverRoot);
  return state;
}

function sourceSignature() {
  return [...collectSourceState().entries()]
    .sort(([left], [right]) => left.localeCompare(right))
    .map(([name, marker]) => `${name}=${marker}`)
    .join("|");
}

function scheduleRebuild() {
  if (stopping || rebuildTimer) return;
  rebuildTimer = setTimeout(() => {
    rebuildTimer = null;
    void rebuildAndRestart();
  }, 120);
}

function pollSources() {
  if (stopping) return;
  const next = sourceSignature();
  if (next === lastSourceSignature) return;
  lastSourceSignature = next;
  scheduleRebuild();
}

function buildServerOnce(outputDirectory) {
  return new Promise((resolveBuild) => {
    const child = spawnManaged(
      process.execPath,
      [buildServer, "--output", outputDirectory, "--only", "xder-server"],
      { cwd: root, env: baseEnv, stdio: "inherit" },
    );
    let settled = false;
    const finish = (ok) => {
      if (settled) return;
      settled = true;
      children.delete(child);
      resolveBuild(ok);
    };
    child.once("error", (error) => {
      console.error(`[dev] 无法运行 Go 构建 helper：${error.message}`);
      finish(false);
    });
    child.once("exit", (code, signal) => {
      finish(code === 0 && signal === null);
    });
  });
}

async function swapBackend(outputDirectory) {
  const previous = backendChild;
  if (previous) {
    expectedExits.add(previous);
    await stopChild(previous, 3000);
    if (backendChild === previous) backendChild = null;
  }
  if (stopping) return;
  const previousDirectory = activeOutputDirectory;
  activeOutputDirectory = outputDirectory;
  startBackend(outputDirectory);
  console.log("[dev] Go 后端已重建并重启。");
  if (previousDirectory && previousDirectory !== outputDirectory) {
    removeTemporaryBuild(previousDirectory);
  }
}

async function rebuildAndRestart() {
  if (stopping) return;
  if (rebuildRunning) {
    rebuildPending = true;
    return;
  }
  rebuildRunning = true;
  try {
    do {
      rebuildPending = false;
      const before = sourceSignature();
      lastSourceSignature = before;
      const outputDirectory = nextBuildDirectory();
      console.log("[dev] 检测到 Go 后端变更，重新构建…");
      const built = await buildServerOnce(outputDirectory);
      if (stopping) {
        removeTemporaryBuild(outputDirectory);
        return;
      }
      const after = sourceSignature();
      if (after !== before) {
        lastSourceSignature = after;
        rebuildPending = true;
      }
      if (!built) {
        removeTemporaryBuild(outputDirectory);
        if (!rebuildPending) {
          console.warn(
            "[dev] Go 后端重建失败；上一次成功启动的后端保持不变（若仍在运行）。修复后保存会再次尝试。",
          );
          break;
        }
        continue;
      }
      if (rebuildPending) {
        removeTemporaryBuild(outputDirectory);
        continue;
      }
      await swapBackend(outputDirectory);
    } while (rebuildPending && !stopping);
  } finally {
    rebuildRunning = false;
  }
}

// --- startup -------------------------------------------------------------
if (!httpForced) {
  try {
    certs = ensureDevCertificates();
  } catch (error) {
    console.warn(
      `[dev] HTTPS 证书准备失败，本次使用 HTTP：${error instanceof Error ? error.message : String(error)}`,
    );
    console.warn("[dev] 可修复后运行 npm run cert:setup 重新生成。");
  }
}

const hosts = loopbackOnly ? ["127.0.0.1"] : ["127.0.0.1", ...lanAddresses()];
const viteEnv = certs
  ? { ...baseEnv, XDER_VITE_HTTPS: "1", XDER_TLS_DIR: certs.dir }
  : { ...baseEnv, XDER_VITE_HTTPS: "0" };
const tempParent = process.env.XDER_DEV_BUILD_DIR?.trim()
  ? resolve(process.env.XDER_DEV_BUILD_DIR)
  : tmpdir();
mkdirSync(tempParent, { recursive: true });
runDirectory = mkdtempSync(join(tempParent, "xder-dev-"));
const initialOutputDirectory = nextBuildDirectory();
if (!runInitialBuild(initialOutputDirectory)) {
  cleanupRunDirectory();
  process.exit(1);
}
activeOutputDirectory = initialOutputDirectory;
// Capture the baseline after the initial build, then start polling once all
// services are up; edits made during that short window are still noticed.
lastSourceSignature = sourceSignature();

process.once("SIGINT", () => void stop(0));
process.once("SIGTERM", () => void stop(0));
if (process.platform === "win32") process.once("SIGBREAK", () => void stop(0));
process.once("exit", onProcessExit);

if (certs) {
  console.log(`[dev] HTTPS 已启用 · 证书目录 ${certs.dir}`);
  for (const host of hosts) console.log(`[dev] 打开: https://${host}:4311`);
  if (loopbackOnly) {
    console.log("[dev] 局域网访问已关闭（XDER_LAN=0），证书安装页仅本机可访问。");
  } else {
    console.log(
      "[dev] 手机首次使用：先打开上面的证书安装引导页，信任根证书后再访问 https 地址。",
    );
  }
  helper = startCertificateHelper(certs);
} else {
  for (const host of hosts) console.log(`[dev] 打开: http://${host}:4311`);
}

startBackend(initialOutputDirectory);
startVite(viteEnv);
startWorldServer(viteEnv);
startWorldProxy(viteEnv);
startMemoryIfEnabled();
sourceTimer = setInterval(pollSources, POLL_INTERVAL_MS);
