#!/usr/bin/env node
import { createInterface } from "node:readline";
import { createRuntime } from "./tools.mjs";
const PROTOCOL = "2025-06-18", SERVER_NAME = "iterative-persona", SERVER_VERSION = "1.0.0", NL = String.fromCharCode(10);
function envBool(name, fallback) { const raw = process.env[name]; if (raw == null || raw.trim() === "") return fallback; return !["false", "0", "no", "off"].includes(raw.trim().toLowerCase()); }
function respond(id, result) { process.stdout.write(JSON.stringify({ jsonrpc: "2.0", id, result }) + NL); }
function respondError(id, code, message) { process.stdout.write(JSON.stringify({ jsonrpc: "2.0", id, error: { code, message } }) + NL); }
function toolResult(text, isError = false) { return { content: [{ type: "text", text }], ...(isError ? { isError: true } : {}) }; }
let runtime;
try { runtime = await createRuntime({ characterId: process.env.XDER_CHARACTER_ID?.trim() || undefined, characterDir: process.env.XDER_CHARACTER_DIR, enabled: envBool("XDER_ENABLED", true), allowSelfEdit: envBool("XDER_ALLOW_SELF_EDIT", true), logLevel: process.env.XDER_LOG_LEVEL?.trim() || "info" }).init(); }
catch (error) { process.stderr.write("iterative-persona startup failed: " + (error?.message || String(error)) + NL); process.exitCode = 1; }
async function handle(message) {
  const id = message.id, method = message.method, params = message.params || {};
  if (method === "initialize") { respond(id, { protocolVersion: PROTOCOL, capabilities: { tools: {} }, serverInfo: { name: SERVER_NAME, version: SERVER_VERSION } }); return; }
  if (method === "notifications/initialized") return;
  if (method === "ping") { respond(id, {}); return; }
  if (method === "tools/list") { respond(id, { tools: runtime.listTools() }); return; }
  if (method === "tools/call") { try { respond(id, toolResult(await runtime.call(params.name, params.arguments))); } catch (error) { respond(id, toolResult("调用失败：" + (error?.message || String(error)), true)); } return; }
  if (id !== undefined && id !== null) respondError(id, -32601, "method not found: " + method);
}
if (runtime) {
  const lines = createInterface({ input: process.stdin, crlfDelay: Infinity });
  for await (const line of lines) {
    const trimmed = line.trim(); if (!trimmed) continue;
    let message; try { message = JSON.parse(trimmed); } catch { continue; }
    if (!message || typeof message !== "object" || typeof message.method !== "string") continue;
    try { await handle(message); } catch { if (message.id !== undefined && message.id !== null) respondError(message.id, -32603, "internal error"); }
  }
}
