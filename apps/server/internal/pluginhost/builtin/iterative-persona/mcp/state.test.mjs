import assert from "node:assert/strict";
import fs from "node:fs/promises";
import os from "node:os";
import path from "node:path";
import test from "node:test";
import { ACTION_APPEND, ACTION_CLEAR, ACTION_REPLACE, MAX_PERSONA_RUNES, applyPersonaEdit, loadState, normalizePersonaText, saveState, statePath } from "./state.mjs";
import { createRuntime } from "./tools.mjs";
import { renderPrompt } from "./prompt.mjs";

test("normalizes and applies replace/append/clear", () => {
  const nl = String.fromCharCode(10), cr = String.fromCharCode(13);
  assert.equal(normalizePersonaText("  我是鱼。" + cr + nl + "我相信好奇心。  "), "我是鱼。" + nl + "我相信好奇心。");
  const nel = String.fromCharCode(0x85); assert.equal(normalizePersonaText(nel + "我是鱼。" + nel), "我是鱼。");
  const first = applyPersonaEdit("", ACTION_REPLACE, "我是鱼。"), second = applyPersonaEdit(first, ACTION_APPEND, "我喜欢夜聊。");
  assert.equal(second, "我是鱼。" + nl + nl + "我喜欢夜聊。"); assert.equal(applyPersonaEdit(second, ACTION_CLEAR, ""), "");
  assert.equal(applyPersonaEdit(nel, ACTION_APPEND, "追加内容"), "追加内容");
  assert.throws(() => normalizePersonaText(" "), /不能为空/); assert.throws(() => normalizePersonaText("a" + String.fromCharCode(0) + "b"), /控制字符/); assert.throws(() => normalizePersonaText("长".repeat(MAX_PERSONA_RUNES + 1)), /未被截断/); assert.throws(() => applyPersonaEdit("x", ACTION_CLEAR, "不能悄悄忽略"), /clear/);
});

test("persists exact JSON and rejects corrupt state", async () => {
  const root = await fs.mkdtemp(path.join(os.tmpdir(), "iterative-persona-")), file = statePath(root);
  const state = { version: 1, persona: { content: "你好", updatedAt: "2026-01-01T00:00:00.000Z", version: 1 }, totalEdits: 1, recent: [{ at: "2026-01-01T00:00:00.000Z", action: "replace", chars: 2, version: 1 }] };
  await saveState(file, state); assert.equal(await fs.readFile(file, "utf8"), JSON.stringify(state, null, 2) + String.fromCharCode(10)); assert.deepEqual(await loadState(file), state);
  await fs.writeFile(file, JSON.stringify({ version: 1, persona: { content: null, updatedAt: null, version: null }, totalEdits: null, recent: [null, { at: null, action: null, chars: null, version: null }] }));
  assert.deepEqual(await loadState(file), { version: 1, persona: {}, recent: [{ at: "", action: "", chars: 0, version: 0 }, { at: "", action: "", chars: 0, version: 0 }] });
  await fs.writeFile(file, JSON.stringify({ version: 2 })); await assert.rejects(loadState(file), /unsupported state version/); await fs.rm(root, { recursive: true, force: true });
});

test("runtime returns prompt, diagnostics and edit receipt", async () => {
  const root = await fs.mkdtemp(path.join(os.tmpdir(), "iterative-persona-")); const runtime = await createRuntime({ characterDir: root, characterId: "char-test", enabled: true, allowSelfEdit: true }).init();
  assert.deepEqual(runtime.listTools().map((item) => item.name), ["edit_persona", "render_prompt", "persona_diagnostics"]);
  const receipt = JSON.parse(await runtime.call("edit_persona", { action: "replace", content: "我喜欢诚实。" })); assert.equal(receipt.changed, true); assert.equal(receipt.version, 1);
  const second = JSON.parse(await runtime.call("edit_persona", { action: "append", content: "我也喜欢夜聊。" })); assert.equal(second.changed, true); assert.equal(second.version, 2); assert.equal(JSON.parse(await fs.readFile(statePath(root), "utf8")).persona.version, 2);
  const prompt = await runtime.call("render_prompt", {}); assert.match(prompt, /当前版本 v2/); assert.match(prompt, /我喜欢诚实。/); assert.match(prompt, /我也喜欢夜聊。/);
  const diagnostics = JSON.parse(await runtime.call("persona_diagnostics", {})); assert.equal(diagnostics.characterId, "char-test"); assert.deepEqual(diagnostics.tools, ["iterative_persona_edit", "iterative_persona_aliases"]);
  runtime.allowSelfEdit = false; assert.equal(runtime.listTools().some((item) => item.name === "edit_persona"), false); assert.match(renderPrompt({ enabled: true, allowSelfEdit: false, persona: runtime.state.persona }), /只读/); await fs.rm(root, { recursive: true, force: true });
});
