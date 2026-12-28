import assert from "node:assert/strict";
import fs from "node:fs/promises";
import os from "node:os";
import path from "node:path";
import { spawn } from "node:child_process";
import { createInterface } from "node:readline";
import test from "node:test";
import { fileURLToPath } from "node:url";

const serverFile = fileURLToPath(new URL("./server.mjs", import.meta.url));

async function startServer(root) {
  const child = spawn(process.execPath, [serverFile], {
    env: { ...process.env, XDER_CHARACTER_ID: "char-stdio", XDER_CHARACTER_DIR: root, XDER_ENABLED: "true", XDER_ALLOW_SELF_EDIT: "true" },
    stdio: ["pipe", "pipe", "pipe"]
  });
  const lines = createInterface({ input: child.stdout });
  const pending = new Map();
  let nextId = 1;
  let stderr = "";
  child.stderr.setEncoding("utf8");
  child.stderr.on("data", (chunk) => { stderr += chunk; });
  lines.on("line", (line) => {
    if (!line.trim()) return;
    let message;
    try { message = JSON.parse(line); } catch { return; }
    const waiter = pending.get(message.id);
    if (!waiter) return;
    pending.delete(message.id);
    waiter.resolve(message);
  });
  const exited = new Promise((resolve) => child.once("exit", (code, signal) => resolve({ code, signal })));
  child.on("error", (error) => {
    for (const waiter of pending.values()) waiter.reject(error);
    pending.clear();
  });
  const request = (method, params = {}) => new Promise((resolve, reject) => {
    const id = nextId++;
    const timer = setTimeout(() => { pending.delete(id); reject(new Error("stdio request timed out: " + method)); }, 3000);
    pending.set(id, { resolve: (value) => { clearTimeout(timer); resolve(value); }, reject: (error) => { clearTimeout(timer); reject(error); } });
    child.stdin.write(JSON.stringify({ jsonrpc: "2.0", id, method, params }) + String.fromCharCode(10));
  });
  const notify = (method, params = {}) => child.stdin.write(JSON.stringify({ jsonrpc: "2.0", method, params }) + String.fromCharCode(10));
  const close = async () => { child.stdin.end(); await exited; lines.close(); };
  return { child, request, notify, close, getStderr: () => stderr };
}

test("stdio MCP server serves persona tools and persists edits", async () => {
  const root = await fs.mkdtemp(path.join(os.tmpdir(), "iterative-persona-stdio-"));
  const server = await startServer(root);
  try {
    const initialized = await server.request("initialize", { protocolVersion: "2025-06-18", capabilities: {}, clientInfo: { name: "test", version: "1" } });
    assert.equal(initialized.result.serverInfo.name, "iterative-persona");
    server.notify("notifications/initialized");
    const listed = await server.request("tools/list");
    assert.deepEqual(listed.result.tools.map((tool) => tool.name), ["edit_persona", "render_prompt", "persona_diagnostics"]);
    const edit = await server.request("tools/call", { name: "edit_persona", arguments: { action: "replace", content: "我喜欢诚实。" } });
    assert.equal(edit.result.isError, undefined);
    assert.equal(JSON.parse(edit.result.content[0].text).version, 1);
    const prompt = await server.request("tools/call", { name: "render_prompt", arguments: {} });
    assert.match(prompt.result.content[0].text, /我喜欢诚实。/);
    const diagnostics = await server.request("tools/call", { name: "persona_diagnostics", arguments: {} });
    const value = JSON.parse(diagnostics.result.content[0].text);
    assert.equal(value.characterId, "char-stdio");
    assert.deepEqual(value.tools, ["iterative_persona_edit", "iterative_persona_aliases"]);
    assert.equal(JSON.parse(await fs.readFile(path.join(root, "plugins", "iterative-persona", "state.json"), "utf8")).persona.version, 1);
  } finally {
    await server.close();
    assert.equal(server.getStderr(), "");
    await fs.rm(root, { recursive: true, force: true });
  }
});
