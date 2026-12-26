import { spawnSync } from "node:child_process";
import { chmodSync, copyFileSync, existsSync, mkdirSync, readFileSync } from "node:fs";
import { delimiter, join } from "node:path";
import { fileURLToPath } from "node:url";

export const repoRoot = fileURLToPath(new URL("../../", import.meta.url));
export const serverDirectory = join(repoRoot, "apps", "server");
export const binDirectory = join(serverDirectory, "bin");
export const goTargets = ["xder-server", "xder-cert", "xder-diagnostics"];

export function executablePath(target, directory = binDirectory) {
  return join(
    directory,
    process.platform === "win32" ? `${target}.exe` : target,
  );
}

export function cgoEnvironment(env = process.env) {
  return { ...env, CGO_ENABLED: "1" };
}

// The Linux/macOS bindings already carry an rpath into the Go module cache.
// Add the executable directory so the libraries copied beside the binary are
// found even after a direct launch and a cleaned module cache.
export function goBuildEnvironment(env = process.env) {
  const result = cgoEnvironment(env);
  let rpathFlag = null;
  if (process.platform === "linux") rpathFlag = "-Wl,-rpath,$ORIGIN";
  else if (process.platform === "darwin")
    rpathFlag = "-Wl,-rpath,@loader_path";
  if (rpathFlag) {
    const existing = result.CGO_LDFLAGS?.trim() ?? "";
    if (!existing.includes(rpathFlag)) {
      result.CGO_LDFLAGS = existing ? `${existing} ${rpathFlag}` : rpathFlag;
    }
  }
  return result;
}

// Mirrors the LDFLAGS of github.com/k2-fsa/sherpa-onnx-go v1.13.8: the C API
// and onnxruntime libraries are linked directly; the C++ API is not copied.
export function nativeRuntimePlan() {
  const { platform, arch } = process;
  if (platform === "win32") {
    const directories = {
      x64: "x86_64-pc-windows-gnu",
      ia32: "i686-pc-windows-gnu",
      arm64: "aarch64-pc-windows-gnu",
    };
    const directory = directories[arch];
    if (!directory) throw new Error(`不支持的 Windows 架构：${arch}`);
    return {
      module: "github.com/k2-fsa/sherpa-onnx-go-windows",
      directory,
      files: ["sherpa-onnx-c-api.dll", "onnxruntime.dll"],
    };
  }
  if (platform === "linux") {
    const directories = {
      x64: "x86_64-unknown-linux-gnu",
      arm64: "aarch64-unknown-linux-gnu",
      arm: "arm-unknown-linux-gnueabihf",
    };
    const directory = directories[arch];
    if (!directory) throw new Error(`不支持的 Linux 架构：${arch}`);
    return {
      module: "github.com/k2-fsa/sherpa-onnx-go-linux",
      directory,
      files: ["libsherpa-onnx-c-api.so", "libonnxruntime.so"],
    };
  }
  if (platform === "darwin") {
    const directories = {
      x64: "x86_64-apple-darwin",
      arm64: "aarch64-apple-darwin",
    };
    const directory = directories[arch];
    if (!directory) throw new Error(`不支持的 macOS 架构：${arch}`);
    return {
      module: "github.com/k2-fsa/sherpa-onnx-go-macos",
      directory,
      files: ["libsherpa-onnx-c-api.dylib", "libonnxruntime.dylib"],
    };
  }
  throw new Error(`当前平台没有配置 sherpa-onnx 原生库：${platform}/${arch}`);
}

function listModuleDirectory(moduleName, env) {
  const result = spawnSync(
    "go",
    ["-C", serverDirectory, "list", "-m", "-f", "{{.Dir}}", moduleName],
    { encoding: "utf8", env, windowsHide: true },
  );
  if (result.error) {
    throw new Error(`无法运行 go list -m：${result.error.message}`);
  }
  const directory =
    result.stdout?.trim().split(/\r?\n/).at(-1)?.trim() ?? "";
  return { directory, status: result.status, stderr: result.stderr ?? "" };
}

function moduleDirectory(moduleName, env) {
  let result = listModuleDirectory(moduleName, env);
  if (result.status === 0 && result.directory) return result.directory;
  // A clean module cache may know the module version without having extracted
  // its source yet. Only then fetch it explicitly and ask Go again.
  spawnSync(
    "go",
    ["-C", serverDirectory, "mod", "download", moduleName],
    { env, stdio: "ignore", windowsHide: true },
  );
  result = listModuleDirectory(moduleName, env);
  if (result.status !== 0 || !result.directory) {
    throw new Error(
      `无法定位 Go 模块 ${moduleName}：${result.stderr.trim()}`,
    );
  }
  return result.directory;
}

export function nativeRuntimeDirectory(env = process.env) {
  const plan = nativeRuntimePlan();
  const modulePath = moduleDirectory(plan.module, cgoEnvironment(env));
  return join(modulePath, "lib", plan.directory);
}

export function copyNativeRuntimeLibraries(outputDirectory, env = process.env) {
  const plan = nativeRuntimePlan();
  const libraryDirectory = nativeRuntimeDirectory(env);
  for (const file of plan.files) {
    const source = join(libraryDirectory, file);
    if (!existsSync(source)) {
      throw new Error(
        `找不到 sherpa-onnx 运行库 ${source}；请确认 Go 模块缓存完整（可运行 go mod download）。`,
      );
    }
  }
  mkdirSync(outputDirectory, { recursive: true });
  const copied = [];
  for (const file of plan.files) {
    const source = join(libraryDirectory, file);
    const destination = join(outputDirectory, file);
    // A running dev server may hold these DLLs. Replacing identical files is
    // unnecessary and fails with EPERM on Windows, so only copy when bytes differ.
    let identical = false;
    if (existsSync(destination)) {
      try {
        identical = readFileSync(source).equals(readFileSync(destination));
      } catch {
        identical = false;
      }
    }
    if (!identical) copyFileSync(source, destination);
    if (process.platform !== "win32") chmodSync(destination, 0o755);
    copied.push(destination);
  }
  return copied;
}

function prependPath(existing, directory) {
  return existing ? `${directory}${delimiter}${existing}` : directory;
}

// The Windows loader searches the executable directory first. On Linux and
// macOS, also point the loader at the directory holding the copied libraries
// so `npm start`, Playwright and dev restarts load the same runtime.
export function runtimeLaunchEnvironment(directory, env = process.env) {
  const result = { ...env };
  if (process.platform === "win32") {
    const key =
      Object.keys(result).find((name) => name.toLowerCase() === "path") ??
      "Path";
    result[key] = prependPath(result[key], directory);
  } else if (process.platform === "darwin") {
    result.DYLD_LIBRARY_PATH = prependPath(
      result.DYLD_LIBRARY_PATH,
      directory,
    );
  } else {
    result.LD_LIBRARY_PATH = prependPath(result.LD_LIBRARY_PATH, directory);
  }
  return result;
}
