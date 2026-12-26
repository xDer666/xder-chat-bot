import { spawn, spawnSync } from "node:child_process";
import { existsSync, mkdirSync } from "node:fs";
import { homedir } from "node:os";
import { isAbsolute, join } from "node:path";

function readDataDir() {
  if (process.env.XDER_DATA_DIR !== undefined) {
    if (!isAbsolute(process.env.XDER_DATA_DIR))
      throw new Error("XDER_DATA_DIR must be an absolute path");
    return process.env.XDER_DATA_DIR;
  }
  if (process.platform === "win32")
    return join(
      process.env.LOCALAPPDATA && isAbsolute(process.env.LOCALAPPDATA)
        ? process.env.LOCALAPPDATA
        : join(homedir(), "AppData", "Local"),
      "XDerChatBot",
    );
  if (process.platform === "darwin")
    return join(homedir(), "Library", "Application Support", "XDerChatBot");
  return join(
    process.env.XDG_DATA_HOME && isAbsolute(process.env.XDG_DATA_HOME)
      ? process.env.XDG_DATA_HOME
      : join(homedir(), ".local", "share"),
    "xder-chat-bot",
  );
}

function findPython() {
  const candidates = [
    process.env.XDER_MEMORY_PYTHON,
    process.platform === "win32" ? "python" : "python3",
    "python",
  ].filter((value) => typeof value === "string" && value.trim());
  for (const candidate of new Set(candidates)) {
    const probe = spawnSync(candidate, ["--version"], { encoding: "utf8" });
    if (!probe.error && probe.status === 0) return candidate;
  }
  return null;
}

const dataDir = readDataDir();
const root = join(dataDir, "memory-service");
const deps = join(root, "site-packages");
const serviceData = join(root, "data");
const backups = join(root, "backups");
const port = process.env.XDER_MEMORY_PORT?.trim() || "4313";
const url = `http://127.0.0.1:${port}`;
const optional = process.argv.includes("--optional");

if (!existsSync(join(deps, "mcp_memory_service"))) {
  if (optional) {
    console.log(
      "[memory-service] 尚未安装，跳过长期记忆；需要时运行 npm run memory:setup。",
    );
    process.exit(0);
  }
  console.error("[memory-service] 尚未安装。请先运行 npm run memory:setup。");
  process.exit(1);
}

try {
  const response = await fetch(`${url}/api/health`, {
    signal: AbortSignal.timeout(800),
  });
  if (response.ok) {
    console.log(`[memory-service] 已在运行：${url}`);
    process.exit(0);
  }
} catch {}

const python = findPython();
if (!python) {
  console.error(
    "[memory-service] 找不到 Python 3.11+。请设置 XDER_MEMORY_PYTHON 指向可执行文件。",
  );
  process.exit(1);
}

mkdirSync(serviceData, { recursive: true });
mkdirSync(backups, { recursive: true });

const launcher = [
  "import os, sys",
  `deps = ${JSON.stringify(deps)}`,
  "sys.path.insert(0, deps)",
  "if os.name == 'nt':",
  "    sys32 = os.path.join(deps, 'pywin32_system32')",
  "    if os.path.isdir(sys32):",
  "        os.add_dll_directory(sys32)",
  "        os.environ['PATH'] = sys32 + os.pathsep + os.environ.get('PATH', '')",
  "        for extra in (os.path.join(deps, 'win32'), os.path.join(deps, 'win32', 'lib'), os.path.join(deps, 'pythonwin')):",
  "            if os.path.isdir(extra) and extra not in sys.path: sys.path.insert(0, extra)",
  "if os.environ.get('MCP_EMBEDDING_MODEL') == 'bge-small-zh-v1.5':",
  "    from pathlib import Path",
  "    model_dir = Path.home() / '.cache' / 'mcp_memory' / 'onnx_models' / 'bge-small-zh-v1.5'",
  "    needed = [model_dir / 'onnx' / 'model.onnx', model_dir / 'onnx' / 'model.onnx_data', model_dir / 'tokenizer.json']",
  "    if not all(p.exists() for p in needed):",
  "        from huggingface_hub import snapshot_download",
  "        model_dir.mkdir(parents=True, exist_ok=True)",
  "        snapshot_download(repo_id='onnx-community/bge-small-zh-v1.5-ONNX', local_dir=str(model_dir), allow_patterns=['onnx/model.onnx', 'onnx/model.onnx_data', 'tokenizer.json', 'tokenizer_config.json', 'config.json'])",
  `sys.argv = ['memory', 'server', '--http', '--http-host', '127.0.0.1', '--http-port', ${JSON.stringify(port)}]`,
  "from mcp_memory_service.cli.main import main",
  "main()",
].join("\n");

const env = {
  ...process.env,
  PYTHONUNBUFFERED: "1",
  PYTHONUTF8: "1",
  PYTHONIOENCODING: "utf-8",
  MCP_MEMORY_BASE_DIR: serviceData,
  MCP_MEMORY_SQLITE_PATH: join(serviceData, "memory.sqlite3"),
  MCP_MEMORY_BACKUPS_PATH: backups,
  MCP_MEMORY_STORAGE_BACKEND: "sqlite_vec",
  MCP_MEMORY_USE_ONNX: "true",
  MCP_EMBEDDING_MODEL:
    process.env.XDER_MEMORY_EMBEDDING_MODEL?.trim() || "bge-small-zh-v1.5",
  MCP_ONNX_MODEL_REPO:
    process.env.XDER_MEMORY_EMBEDDING_REPO?.trim() ||
    "onnx-community/bge-small-zh-v1.5-ONNX",
  HF_ENDPOINT: process.env.XDER_HF_MIRROR?.trim() || "https://hf-mirror.com",
  HF_HUB_DOWNLOAD_TIMEOUT: "300",
  HF_HUB_ETAG_TIMEOUT: "30",
  HF_HUB_DISABLE_TELEMETRY: "1",
  DO_NOT_TRACK: "1",
  MCP_HTTP_ENABLED: "true",
  MCP_HTTP_HOST: "127.0.0.1",
  MCP_HTTP_PORT: port,
  MCP_ALLOW_ANONYMOUS_ACCESS: "true",
  MCP_QUALITY_SYSTEM_ENABLED: "false",
  MCP_HYBRID_SEARCH_ENABLED: "true",
  MCP_CONSOLIDATION_ENABLED: "false",
};

console.log(`[memory-service] 启动 SQLite 后端：${url}`);
console.log(`[memory-service] 数据库：${join(serviceData, "memory.sqlite3")}`);
console.log("[memory-service] 首次启动会下载本地中文 embedding 模型。");

const child = spawn(python, ["-u", "-c", launcher], {
  env,
  stdio: "inherit",
  windowsHide: true,
});
for (const signal of ["SIGINT", "SIGTERM"]) {
  process.once(signal, () => {
    child.kill();
    process.exitCode = 0;
  });
}
child.on("error", (error) => {
  console.error(`[memory-service] 启动失败：${error.message}`);
  process.exitCode = 1;
});
child.on("exit", (code) => {
  process.exitCode = code ?? 1;
});
