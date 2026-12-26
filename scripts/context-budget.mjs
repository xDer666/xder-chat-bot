#!/usr/bin/env node
// 上下文预算器：读取当前 DSH 会话的真实 usage，不按文件 mtime 猜会话。
//
// 用法：
//   node scripts/context-budget.mjs             # 使用 DSH_SESSION_ID
//   node scripts/context-budget.mjs --json      # 机器可读
//   node scripts/context-budget.mjs --session <id>
//   node scripts/context-budget.mjs --cwd <dir>

import fs from "node:fs";
import path from "node:path";
import os from "node:os";
import zlib from "node:zlib";

const argv = process.argv.slice(2);
const flag = (name) => argv.includes(name);
const value = (name) => { const i = argv.indexOf(name); return i >= 0 ? argv[i + 1] : null; };
const asJson = flag("--json");
const cwd = path.resolve(value("--cwd") ?? process.cwd());
const explicitSession = value("--session");
const envSession = process.env.DSH_SESSION_ID ?? "";
const sessionId = explicitSession || envSession;

function workspaceKey(dir) {
  const slashed = path.resolve(dir).replace(/[:\\/]+/g, "-").replace(/-+$/, "");
  return "--" + slashed + "--";
}

function reportPending(session, reason, extra = {}) {
  const report = {
    session: session || null,
    status: "pending",
    reason,
    stopAtTokens: 170000,
    handoffByTokens: 200000,
    ...extra,
  };
  if (asJson) console.log(JSON.stringify(report, null, 1));
  else console.error(reason + (session ? "（session=" + session + "）" : ""));
  process.exit(2);
}

/** DSH 以多个连续 zstd frame 追加 session.v4.jsonl.zstd；不能只解第一个 frame。 */
function decompressConcatenatedZstd(file) {
  const input = fs.readFileSync(file);
  const magic = [0x28, 0xb5, 0x2f, 0xfd];
  const starts = [];
  for (let i = 0; i <= input.length - 4; i += 1) {
    if (magic.every((byte, index) => input[i + index] === byte)) starts.push(i);
  }
  if (starts.length === 0 || starts[0] !== 0) {
    try { return zlib.zstdDecompressSync(input).toString("utf8"); }
    catch (error) { throw new Error("没有找到可解压的 zstd frame：" + error.message); }
  }
  const chunks = [];
  for (let i = 0; i < starts.length; i += 1) {
    const end = starts[i + 1] ?? input.length;
    chunks.push(zlib.zstdDecompressSync(input.subarray(starts[i], end)));
  }
  return Buffer.concat(chunks).toString("utf8");
}

function collectUsage(value, state) {
  if (!value || typeof value !== "object") return;
  if (Array.isArray(value)) {
    for (const item of value) collectUsage(item, state);
    return;
  }
  for (const [key, child] of Object.entries(value)) {
    if (key === "totalTokens" && typeof child === "number" && Number.isFinite(child) && child > 0) {
      state.totals.push(child);
    }
    if (key === "contextWindow" && typeof child === "number" && Number.isFinite(child) && child > 0) {
      state.windows.push(child);
    }
    if (key === "model" && typeof child === "string") state.models.push(child);
    collectUsage(child, state);
  }
}

const root = path.join(os.homedir(), ".dsh", "sessions", workspaceKey(cwd));
if (!fs.existsSync(root)) reportPending(sessionId, "找不到工作区会话目录：" + root);
if (!sessionId) reportPending(null, "没有 DSH_SESSION_ID；请在 DSH 会话中运行，或传入 --session <id>。");
const file = path.join(root, sessionId, "session.v4.jsonl.zstd");
if (!fs.existsSync(file)) reportPending(sessionId, "找不到当前 DSH 会话日志：" + file);

let text;
try { text = decompressConcatenatedZstd(file); }
catch (error) { reportPending(sessionId, "当前会话日志解压失败：" + error.message); }

const state = { totals: [], windows: [], models: [] };
let parsedEvents = 0;
for (const line of text.split("\n").filter(Boolean)) {
  try { collectUsage(JSON.parse(line), state); parsedEvents += 1; }
  catch { /* 只忽略未完成的尾部记录，不用正则从字符串猜 token。 */ }
}
const totals = state.totals;
const windows = state.windows;
if (totals.length === 0 || windows.length === 0) {
  reportPending(sessionId, "当前会话日志尚未记录 usage/contextWindow；不读取其他会话作替代。", { parsedEvents });
}

const used = totals.at(-1);
const windowTokens = windows.at(-1);
const left = windowTokens - used;
const percent = (used / windowTokens) * 100;
const averagePerStep = totals.length > 1 ? Math.round((used - totals[0]) / (totals.length - 1)) : 0;
const stepsLeft = averagePerStep > 0 ? Math.floor(left / averagePerStep) : null;
const STOP_AT = 170000;
const HANDOFF_BY = 200000;
const status = used >= HANDOFF_BY ? "over-budget" : used >= STOP_AT ? "stop-now" : used >= STOP_AT * 0.85 ? "prepare" : "ok";
const report = {
  session: sessionId,
  source: explicitSession ? "--session" : "DSH_SESSION_ID",
  model: state.models.at(-1) ?? "unknown",
  windowTokens,
  usedTokens: used,
  leftTokens: left,
  usedPercent: +percent.toFixed(1),
  samples: totals.length,
  parsedEvents,
  averageGrowthPerStep: averagePerStep,
  estimatedStepsLeft: stepsLeft,
  status,
  stopAtTokens: STOP_AT,
  handoffByTokens: HANDOFF_BY,
  advice: status === "over-budget"
    ? "已越过 200K 交接线：立即写交接并新开会话，不再做任何开发。"
    : status === "stop-now"
      ? "已到 170K：停止新工作，只做交接动作。"
      : status === "prepare"
        ? "接近 170K：不再开长任务，准备交接。"
        : "可以继续推进；下一次仍读取同一个 DSH_SESSION_ID。",
};
if (asJson) {
  console.log(JSON.stringify(report, null, 1));
} else {
  console.log("会话   " + report.session);
  console.log("来源   " + report.source);
  console.log("模型   " + report.model);
  console.log("窗口   " + windowTokens.toLocaleString("en-US") + " tokens");
  console.log("已用   " + used.toLocaleString("en-US") + " (" + report.usedPercent + "%)");
  console.log("剩余   " + left.toLocaleString("en-US") + " tokens");
  console.log("样本   " + totals.length);
  console.log("状态   " + status + " — " + report.advice);
}
process.exit(status === "ok" ? 0 : 1);