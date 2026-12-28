#!/usr/bin/env node

import { spawnSync } from "node:child_process";
import { createRequire } from "node:module";
import { cpSync, existsSync, mkdirSync, readFileSync, renameSync, writeFileSync } from "node:fs";
import { dirname, join } from "node:path";
import { fileURLToPath } from "node:url";

const root = fileURLToPath(new URL("../", import.meta.url));
const packageJson = JSON.parse(readFileSync(join(root, "package.json"), "utf8"));
const outputName = "XDerChatBot-win-x64";
const releaseDir = join(root, "release");
const outputDir = join(releaseDir, outputName);
const zipPath = join(releaseDir, `${outputName}.zip`);
const tempRoot = join(root, "..", "_tmp", `${new Date().toISOString().slice(0, 10).replaceAll("-", "")}-windows-package-${process.pid}`);
const tempApp = join(tempRoot, "resources", "app");
const desktopDir = join(root, "apps", "desktop");
const webDist = join(root, "apps", "web", "dist");
const serverBin = join(root, "apps", "server", "bin");
const requireFromRoot = createRequire(import.meta.url);

function run(command, args, options = {}) {
  const result = spawnSync(command, args, { cwd: root, stdio: "inherit", windowsHide: true, ...options });
  if (result.error) throw new Error(`${command} 启动失败：${result.error.message}`);
  if (result.status !== 0) throw new Error(`${command} 退出码 ${result.status ?? 1}`);
}

function copyDirectory(source, destination) {
  if (!existsSync(source)) throw new Error(`缺少打包输入目录：${source}`);
  mkdirSync(destination, { recursive: true });
  cpSync(source, destination, { recursive: true, force: true });
}

function copyFile(source, destination) {
  if (!existsSync(source)) throw new Error(`缺少打包输入文件：${source}`);
  mkdirSync(dirname(destination), { recursive: true });
  cpSync(source, destination, { force: true });
}

function assertNewOutputs() {
  if (existsSync(outputDir)) throw new Error(`拒绝覆盖已有发布目录：${outputDir}`);
  if (existsSync(zipPath)) throw new Error(`拒绝覆盖已有发布压缩包：${zipPath}`);
}

function main() {
  if (process.platform !== "win32" || process.arch !== "x64") {
    throw new Error(`仅支持 Windows x64 打包，当前为 ${process.platform}/${process.arch}`);
  }
  assertNewOutputs();
  console.log("[package] 构建共享契约...");
  run(process.execPath, [join(root, "node_modules", "typescript", "bin", "tsc"), "-b", "packages/contracts"]);
  console.log("[package] 构建 Web Vite...");
  run(process.env.ComSpec ?? "cmd.exe", ["/d", "/s", "/c", "npm run build --workspace @xder/web"]);
  console.log("[package] 构建桌面主进程...");
  run(process.env.ComSpec ?? "cmd.exe", ["/d", "/s", "/c", "npm run build --workspace @xder/desktop"]);
  console.log("[package] 构建 Windows Go 后端与本地语音运行库...");
  run(process.execPath, [join(root, "scripts", "build-server.mjs"), "--only", "xder-server", "--output", "apps/server/bin"]);

  mkdirSync(tempApp, { recursive: true });
  const electronPackage = requireFromRoot.resolve("electron/package.json");
  const electronDist = join(dirname(electronPackage), "dist");
  console.log(`[package] 复制 Electron 运行时：${electronDist}`);
  copyDirectory(electronDist, tempRoot);
  const electronExe = join(tempRoot, "electron.exe");
  const appExe = join(tempRoot, "XDerChatBot.exe");
  if (!existsSync(electronExe)) throw new Error(`Electron 运行时缺少 electron.exe：${electronExe}`);
  renameSync(electronExe, appExe);

  writeFileSync(join(tempApp, "package.json"), JSON.stringify({ name: packageJson.name, version: packageJson.version, private: true, main: "apps/desktop/dist/main.js" }, null, 2) + "\n", "utf8");
  copyFile(join(desktopDir, "package.json"), join(tempApp, "apps", "desktop", "package.json"));
  copyDirectory(join(desktopDir, "dist"), join(tempApp, "apps", "desktop", "dist"));
  copyDirectory(join(desktopDir, "assets"), join(tempApp, "apps", "desktop", "assets"));
  copyDirectory(webDist, join(tempApp, "apps", "web", "dist"));
  for (const file of ["xder-server.exe", "sherpa-onnx-c-api.dll", "onnxruntime.dll"]) {
    copyFile(join(serverBin, file), join(tempApp, "apps", "server", "bin", file));
  }

  mkdirSync(releaseDir, { recursive: true });
  renameSync(tempRoot, outputDir);
  console.log(`[package] 写入目录：${outputDir}`);
  const escapePowerShellPath = (value) => value.replaceAll("'", "''");
  run("powershell.exe", ["-NoProfile", "-NonInteractive", "-Command", `$ErrorActionPreference = 'Stop'; Compress-Archive -LiteralPath '${escapePowerShellPath(outputDir)}' -DestinationPath '${escapePowerShellPath(zipPath)}' -CompressionLevel Optimal`]);
  const exeSize = readFileSync(join(outputDir, "XDerChatBot.exe")).byteLength;
  const zipSize = readFileSync(zipPath).byteLength;
  console.log(`[package] 完成：${join(outputDir, "XDerChatBot.exe")} (${exeSize} bytes)`);
  console.log(`[package] 完成：${zipPath} (${zipSize} bytes)`);
}

try {
  main();
} catch (error) {
  console.error(`[package] 失败：${error instanceof Error ? error.message : String(error)}`);
  process.exitCode = 1;
}
