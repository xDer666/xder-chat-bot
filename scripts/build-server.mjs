#!/usr/bin/env node
import { spawnSync } from "node:child_process";
import { mkdirSync } from "node:fs";
import { basename, resolve } from "node:path";
import { fileURLToPath } from "node:url";
import {
  binDirectory,
  copyNativeRuntimeLibraries,
  executablePath,
  goBuildEnvironment,
  goTargets,
  serverDirectory,
} from "./lib/go-toolchain.mjs";

function usage() {
  console.log(
    [
      "用法: node scripts/build-server.mjs [--output <目录>] [--only <目标>]",
      "默认构建全部目标到 apps/server/bin：xder-server、xder-cert、xder-diagnostics。",
      "--only 可重复或使用逗号分隔；xder-server 以 CGO_ENABLED=1 构建并复制平台运行库。",
    ].join("\n"),
  );
}

function parseArguments(argv) {
  let outputDirectory = binDirectory;
  let selected = null;
  for (let index = 0; index < argv.length; index += 1) {
    const argument = argv[index];
    if (argument === "--help" || argument === "-h") {
      usage();
      process.exit(0);
    }
    if (argument === "--output" || argument === "--out") {
      const value = argv[index + 1];
      if (!value) throw new Error(`${argument} 需要一个目录`);
      outputDirectory = resolve(process.cwd(), value);
      index += 1;
      continue;
    }
    if (argument === "--only") {
      const value = argv[index + 1];
      const names = value?.split(",").filter(Boolean) ?? [];
      if (names.length === 0) throw new Error("--only 需要一个或多个构建目标");
      selected ??= new Set();
      for (const name of names) {
        if (!goTargets.includes(name)) throw new Error(`未知构建目标：${name}`);
        selected.add(name);
      }
      index += 1;
      continue;
    }
    throw new Error(`未知参数：${argument}`);
  }
  return { outputDirectory, selected };
}

function looksLikeCompilerFailure(output) {
  return /cgo: C compiler .*not found|C compiler .* not found|exec: "(?:gcc|cc|clang)": executable file not found|cannot execute ['"]?cc1|gcc(?:\.exe)?: (?:command )?not found/i.test(
    output,
  );
}

function printCompilerHint() {
  console.error("");
  console.error(
    "[build] 未能用 cgo 编译 xder-server：没有找到可用的 C 编译器（gcc/clang）。",
  );
  console.error(
    "[build] Windows：安装 MinGW-w64（例如 `choco install mingw -y`，或 MSYS2 的 mingw-w64-x86_64-gcc），把包含 gcc.exe 的 bin 目录加入 PATH，然后打开新终端重试。",
  );
  console.error(
    "[build] Linux：安装 gcc（Debian/Ubuntu：`sudo apt-get install -y build-essential`；Fedora：`sudo dnf install gcc`）。",
  );
  console.error(
    "[build] xder-server 的 sherpa-onnx-go 语音绑定依赖 cgo；构建 helper 已强制 CGO_ENABLED=1。",
  );
}

function buildTarget(target, outputDirectory, env) {
  const output = executablePath(target, outputDirectory);
  console.log(`[build] ${target} -> ${output}`);
  const result = spawnSync(
    "go",
    ["-C", serverDirectory, "build", "-o", output, `./cmd/${target}`],
    {
      cwd: serverDirectory,
      env,
      encoding: "utf8",
      stdio: ["ignore", "pipe", "pipe"],
      windowsHide: true,
    },
  );
  if (result.stdout) process.stdout.write(result.stdout);
  if (result.stderr) process.stderr.write(result.stderr);
  if (result.error) {
    console.error(`[build] 无法运行 go：${result.error.message}`);
    console.error(
      "[build] 请安装 Go 1.26 或更高版本（见 apps/server/go.mod），并确认 go 在 PATH 中。",
    );
    return false;
  }
  if (result.status !== 0) {
    if (target === "xder-server") {
      const outputText = `${result.stdout ?? ""}${result.stderr ?? ""}`;
      if (looksLikeCompilerFailure(outputText)) printCompilerHint();
    }
    return false;
  }
  return true;
}

function main() {
  let options;
  try {
    options = parseArguments(process.argv.slice(2));
  } catch (error) {
    console.error(`[build] ${error.message}`);
    usage();
    return 1;
  }
  const targets = goTargets.filter(
    (target) => !options.selected || options.selected.has(target),
  );
  if (targets.length === 0) {
    console.error("[build] 未选择任何构建目标。");
    return 1;
  }
  const env = goBuildEnvironment(process.env);
  mkdirSync(options.outputDirectory, { recursive: true });
  for (const target of targets) {
    if (!buildTarget(target, options.outputDirectory, env)) return 1;
    if (target === "xder-server") {
      try {
        const copied = copyNativeRuntimeLibraries(
          options.outputDirectory,
          env,
        );
        console.log(
          `[build] 已复制 sherpa-onnx 运行库到 ${options.outputDirectory}：${copied.map((file) => basename(file)).join(", ")}`,
        );
      } catch (error) {
        console.error(
          `[build] 复制 sherpa-onnx 运行库失败：${error instanceof Error ? error.message : String(error)}`,
        );
        return 1;
      }
    }
  }
  return 0;
}

if (process.argv[1] && resolve(process.argv[1]) === fileURLToPath(import.meta.url)) {
  process.exitCode = main();
}
