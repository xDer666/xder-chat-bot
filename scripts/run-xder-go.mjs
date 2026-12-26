#!/usr/bin/env node
import { spawn, spawnSync } from "node:child_process";
import { existsSync } from "node:fs";
import { join } from "node:path";
import {
  binDirectory,
  cgoEnvironment,
  executablePath,
  nativeRuntimeDirectory,
  nativeRuntimePlan,
  repoRoot,
  runtimeLaunchEnvironment,
  serverDirectory,
} from "./lib/go-toolchain.mjs";

const usage = [
  "用法: node scripts/run-xder-go.mjs <命令> [参数...]",
  "  start [参数...]      启动已构建的 xder-server（不会自动构建或回退 go run）",
  "  cert [参数...]       运行 xder-cert；优先 bin，否则 go -C apps/server run ./cmd/xder-cert",
  "  diagnostics [参数...] 运行 xder-diagnostics；优先 bin，否则 go run",
  "  test [测试参数...]    CGO_ENABLED=1 go -C apps/server test ./...",
].join("\n");

function stripSeparator(args) {
  return args[0] === "--" ? args.slice(1) : args;
}

function run(command, args, env = process.env) {
  const result = spawnSync(command, args, {
    cwd: repoRoot,
    env,
    stdio: "inherit",
    windowsHide: true,
  });
  if (result.error) {
    console.error(
      `[xder-go] 无法执行 ${command}：${result.error.message}。请检查 PATH 与安装。`,
    );
    return 1;
  }
  return result.status ?? 1;
}

function startServer(args) {
  const binary = executablePath("xder-server");
  if (!existsSync(binary)) {
    console.error(`[start] 未找到已构建的 Go 后端可执行文件：${binary}`);
    console.error("[start] 请先运行 npm run build，再运行 npm start。");
    return Promise.resolve(1);
  }
  try {
    const plan = nativeRuntimePlan();
    const missing = plan.files.filter(
      (file) => !existsSync(join(binDirectory, file)),
    );
    if (missing.length > 0) {
      console.error(
        `[start] 缺少 sherpa-onnx 运行库：${missing.join(", ")}（应位于 ${binDirectory}）`,
      );
      console.error("[start] 请重新运行 npm run build 复制运行库后再启动。");
      return Promise.resolve(1);
    }
  } catch {
    // Unsupported platforms are left to the Go binary and linker.
  }
  return new Promise((resolveStart) => {
    const child = spawn(binary, args, {
      cwd: repoRoot,
      env: runtimeLaunchEnvironment(binDirectory),
      stdio: "inherit",
    });
    let settled = false;
    const forwarders = [];
    const finish = (code) => {
      if (settled) return;
      settled = true;
      for (const [signal, forward] of forwarders) {
        process.off(signal, forward);
      }
      resolveStart(code);
    };
    const forwardSignal = (signal) => () => {
      try {
        child.kill(signal);
      } catch {
        // The Go process may have exited already.
      }
    };
    for (const signal of ["SIGINT", "SIGTERM"]) {
      const forward = forwardSignal(signal);
      forwarders.push([signal, forward]);
      process.once(signal, forward);
    }
    child.once("error", (error) => {
      console.error(`[start] 无法启动 Go 后端：${error.message}`);
      finish(1);
    });
    child.once("exit", (code, signal) => {
      finish(code ?? (signal ? 1 : 0));
    });
  });
}

function runBuiltOrGo(target, args) {
  const binary = executablePath(target);
  if (existsSync(binary)) {
    return run(binary, args, runtimeLaunchEnvironment(binDirectory));
  }
  return run(
    "go",
    ["-C", serverDirectory, "run", `./cmd/${target}`, ...args],
    cgoEnvironment(),
  );
}

function runGoTests(args) {
  let env = cgoEnvironment();
  try {
    // Test binaries are built outside the module cache. On Windows the loader
    // searches PATH, not the cgo library search path baked into build flags.
    env = runtimeLaunchEnvironment(nativeRuntimeDirectory(env), env);
  } catch (error) {
    console.error(
      `[xder-go] 无法定位 Go 测试所需的 sherpa-onnx 运行库：${error instanceof Error ? error.message : String(error)}`,
    );
    return 1;
  }
  return run(
    "go",
    ["-C", serverDirectory, "test", "./...", ...args],
    env,
  );
}

const [command = "help", ...rest] = process.argv.slice(2);
const args = stripSeparator(rest);
let exitCode = 0;
switch (command) {
  case "start":
  case "server":
    exitCode = await startServer(args);
    break;
  case "cert":
    exitCode = runBuiltOrGo("xder-cert", args);
    break;
  case "diagnostics":
    exitCode = runBuiltOrGo("xder-diagnostics", args);
    break;
  case "test":
    exitCode = runGoTests(args);
    break;
  case "help":
  case "--help":
  case "-h":
    console.log(usage);
    break;
  default:
    console.error(`[xder-go] 未知命令：${command}`);
    console.error(usage);
    exitCode = 1;
}
process.exitCode = exitCode;
