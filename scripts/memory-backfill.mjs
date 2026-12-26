import { DatabaseSync } from "node:sqlite";
import { existsSync, readFileSync } from "node:fs";
import { homedir } from "node:os";
import { isAbsolute, join } from "node:path";

const chatTag = "xder:chat";
const apply = process.argv.includes("--apply");
const force = process.argv.includes("--force");

function memorySessionTag(sessionId) {
  return `xder:session:${sessionId}`;
}

const chineseDigits = "零一二三四五六七八九";
function chineseNumber(value) {
  if (value < 10) return chineseDigits[value] ?? String(value);
  if (value < 20) return value % 10 ? `十${chineseDigits[value % 10]}` : "十";
  if (value < 100) {
    const rest = value % 10;
    return `${chineseDigits[Math.floor(value / 10)]}十${rest ? chineseDigits[rest] : ""}`;
  }
  return String(value);
}

function speakerLabel(speakerId) {
  const match = /^user-([1-9][0-9]*)$/.exec(speakerId ?? "");
  return match ? `用户${chineseNumber(Number(match[1]))}` : "";
}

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

const dataDir = readDataDir();
const settingsPath = join(dataDir, "memory-settings.json");
let settings = { enabled: false, url: "http://127.0.0.1:4313" };
if (existsSync(settingsPath)) {
  try {
    const raw = JSON.parse(readFileSync(settingsPath, "utf8"));
    if (raw && typeof raw === "object") settings = { ...settings, ...raw };
  } catch {
    throw new Error(`Cannot parse ${settingsPath}`);
  }
}
if (process.env.XDER_MEMORY_URL?.trim())
  settings.url = process.env.XDER_MEMORY_URL.trim();
const base = String(settings.url).replace(/\/+$/, "");

function formatLocalTime(value) {
  const date = new Date(value);
  if (Number.isNaN(date.valueOf())) return value;
  try {
    return date.toLocaleString("zh-CN", { hour12: false });
  } catch {
    return value;
  }
}

function formatTurn(turn) {
  return [
    `对话时间：${formatLocalTime(turn.createdAt)}`,
    `主人：${turn.userText.trim()}`,
    `大肥鱼：${turn.assistantText.trim()}`,
  ].join("\n");
}

function jsonRequest(path, init = {}) {
  return fetch(`${base}${path}`, {
    ...init,
    headers: {
      "Content-Type": "application/json",
      Accept: "application/json",
      ...(init.headers ?? {}),
    },
    signal: AbortSignal.timeout(init.timeoutMs ?? 15_000),
  });
}

function collectTurns() {
  const dbPath = join(dataDir, "chat.sqlite");
  if (!existsSync(dbPath))
    throw new Error(`Chat database not found: ${dbPath}`);
  const db = new DatabaseSync(dbPath, { readOnly: true });
  try {
    const sessions = db.prepare("SELECT id FROM sessions ORDER BY rowid").all();
    const readMessages = db.prepare(
      "SELECT id, role, content, status, created_at AS createdAt, speaker_id AS speakerId FROM messages WHERE session_id = ? ORDER BY position",
    );
    const turns = [];
    for (const session of sessions) {
      let current = null;
      for (const message of readMessages.all(session.id)) {
        if (message.role === "user") {
          if (current) turns.push(current);
          current = {
            sessionId: session.id,
            createdAt: message.createdAt,
            userMessageId: message.id,
            userText: message.speakerId
              ? `[${speakerLabel(message.speakerId)}] ${message.content}`
              : message.content,
            assistants: [],
          };
        } else if (
          current &&
          message.status === "complete" &&
          message.content.trim()
        ) {
          current.assistants.push(message);
        }
      }
      if (current) turns.push(current);
    }
    return turns
      .filter((turn) => turn.assistants.length > 0)
      .map((turn) => ({
        ...turn,
        assistantMessageIds: turn.assistants.map((message) => message.id),
        assistantText: turn.assistants
          .map((message) => message.content.trim())
          .filter(Boolean)
          .join("\n"),
        turnTag: `xder:turn:${turn.assistants[0].id}`,
      }));
  } finally {
    db.close();
  }
}

async function existingScopedTurns() {
  const scoped = new Set();
  let page = 1;
  for (;;) {
    const response = await jsonRequest(
      `/api/memories?page=${page}&page_size=100&tag=${encodeURIComponent(chatTag)}`,
    );
    if (!response.ok)
      throw new Error(`Cannot list existing memories: HTTP ${response.status}`);
    const data = await response.json();
    const memories = Array.isArray(data.memories) ? data.memories : [];
    for (const memory of memories) {
      const sessionId = memory.metadata?.session_id;
      if (
        typeof sessionId !== "string" ||
        !Array.isArray(memory.tags) ||
        !memory.tags.includes(memorySessionTag(sessionId))
      )
        continue;
      for (const tag of memory.tags ?? []) {
        if (typeof tag === "string" && tag.startsWith("xder:turn:"))
          scoped.add(`${sessionId}|${tag}`);
      }
    }
    if (!data.has_more) break;
    page += 1;
  }
  return scoped;
}

async function main() {
  if (!apply) {
    console.log("当前为预演模式（不写入）。加 --apply 才会写入记忆服务。");
  }
  const healthResponse = await jsonRequest("/api/health/model");
  if (!healthResponse.ok)
    throw new Error(
      `Memory service unavailable: HTTP ${healthResponse.status}`,
    );
  const modelInfo = await healthResponse.json();
  if (String(modelInfo.embedding_model ?? "").includes("hash_fallback")) {
    throw new Error(
      "Memory service is using hash fallback embeddings; refusing to backfill. Fix the embedding model first.",
    );
  }
  console.log(
    `[memory-backfill] 服务 ${base}，embedding=${modelInfo.embedding_model}，dim=${modelInfo.embedding_dimension}`,
  );
  const turns = collectTurns();
  const existing = force ? new Set() : await existingScopedTurns();
  const pending = turns.filter(
    (turn) => !existing.has(`${turn.sessionId}|${turn.turnTag}`),
  );
  console.log(
    `[memory-backfill] 历史完整对话 ${turns.length} 轮，已入库 ${turns.length - pending.length} 轮，待处理 ${pending.length} 轮。`,
  );
  if (!apply) {
    console.log("[memory-backfill] 预演完成，未写入任何记忆。");
    return;
  }
  let imported = 0;
  let failed = 0;
  for (const [index, turn] of pending.entries()) {
    try {
      const response = await jsonRequest("/api/memories", {
        method: "POST",
        timeoutMs: 30_000,
        body: JSON.stringify({
          content: formatTurn(turn),
          tags: [
            memorySessionTag(turn.sessionId),
            chatTag,
            "xder:backfill",
            turn.turnTag,
          ],
          memory_type: "observation",
          metadata: {
            source: "xder-chat-bot-backfill",
            session_id: turn.sessionId,
            user_message_id: turn.userMessageId,
            assistant_message_ids: turn.assistantMessageIds,
            created_at: turn.createdAt,
          },
          conversation_id: `xder-session:${turn.sessionId}`,
        }),
      });
      const result = await response.json().catch(() => ({}));
      if (!response.ok || result.success !== true) {
        failed += 1;
        console.error(
          `[memory-backfill] 第 ${index + 1}/${pending.length} 轮失败：HTTP ${response.status} ${String(result.message ?? "").slice(0, 160)}`,
        );
      } else {
        imported += 1;
        if (imported % 10 === 0 || imported === pending.length) {
          console.log(`[memory-backfill] 已写入 ${imported}/${pending.length}`);
        }
      }
    } catch (error) {
      failed += 1;
      console.error(
        `[memory-backfill] 第 ${index + 1}/${pending.length} 轮异常：${error instanceof Error ? error.message : String(error)}`,
      );
    }
  }
  console.log(
    `[memory-backfill] 完成：新写入 ${imported} 轮，失败 ${failed} 轮。失败的原话仍保留在聊天库，可重新运行本脚本补写。`,
  );
  if (failed > 0) process.exitCode = 1;
}

main().catch((error) => {
  console.error(
    `[memory-backfill] ${error instanceof Error ? error.message : String(error)}`,
  );
  process.exitCode = 1;
});
