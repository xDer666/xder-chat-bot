import { spawnSync } from "node:child_process";
import { existsSync, mkdirSync, writeFileSync } from "node:fs";
import { homedir } from "node:os";
import { isAbsolute, join } from "node:path";

const packageVersion = "14.0.0";
const force = process.argv.includes("--force");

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
    const probe = spawnSync(
      candidate,
      [
        "-c",
        "import sys; raise SystemExit(0 if sys.version_info >= (3, 11) else 1)",
      ],
      { encoding: "utf8" },
    );
    if (!probe.error && probe.status === 0) return candidate;
  }
  return null;
}

const dataDir = readDataDir();
const root = join(dataDir, "memory-service");
const deps = join(root, "site-packages");
const port = process.env.XDER_MEMORY_PORT?.trim() || "4313";
const marker = join(deps, `mcp_memory_service-${packageVersion}.dist-info`);

if (force || !existsSync(marker)) {
  const python = findPython();
  if (!python) {
    console.error(
      "找不到 Python 3.11+。请先安装 Python，或用 XDER_MEMORY_PYTHON 指向 python 可执行文件。",
    );
    process.exit(1);
  }
  mkdirSync(deps, { recursive: true });
  console.log(
    `[memory-setup] 安装 mcp-memory-service==${packageVersion} 到 ${deps}`,
  );
  const installed = spawnSync(
    python,
    [
      "-m",
      "pip",
      "install",
      "--disable-pip-version-check",
      "--upgrade",
      "--target",
      deps,
      `mcp-memory-service[sqlite]==${packageVersion}`,
    ],
    { stdio: "inherit", env: process.env },
  );
  if (installed.error || installed.status !== 0) {
    console.error("[memory-setup] 安装失败。");
    process.exit(installed.status ?? 1);
  }
} else {
  console.log("[memory-setup] 已安装 mcp-memory-service 14.0.0。");
}

if (!existsSync(join(deps, "mcp_memory_service"))) {
  console.error("[memory-setup] 安装不完整：找不到 mcp_memory_service 包。");
  process.exit(1);
}

const settingsPath = join(dataDir, "memory-settings.json");
if (!existsSync(settingsPath)) {
  mkdirSync(dataDir, { recursive: true, mode: 0o700 });
  writeFileSync(
    settingsPath,
    JSON.stringify(
      {
        enabled: true,
        url: `http://127.0.0.1:${port}`,
        maxResults: 5,
        maxChars: 1800,
        timeoutMs: 1500,
      },
      null,
      2,
    ) + "\n",
    { mode: 0o600 },
  );
  console.log(`[memory-setup] 已写入记忆设置：${settingsPath}`);
} else {
  console.log(`[memory-setup] 保留现有记忆设置：${settingsPath}`);
}

console.log(
  "[memory-setup] 下一步：npm run memory:service（dev 启动时会自动尝试启动）",
);
console.log("[memory-setup] 已有历史记录可运行：npm run memory:backfill");
