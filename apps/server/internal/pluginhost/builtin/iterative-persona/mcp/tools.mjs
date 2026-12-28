import path from "node:path";
import { ACTION_APPEND, ACTION_CLEAR, ACTION_REPLACE, MAX_ALIASES, MAX_ALIAS_RUNES, MAX_PERSONA_RUNES, aliasList, applyAliasesEdit, applyPersonaEdit, loadState, nowUTC, runeCount, saveState, statePath } from "./state.mjs";
import { renderPrompt } from "./prompt.mjs";

export const EDIT_TOOL_NAME = "edit_persona";
export const PROMPT_TOOL_NAME = "render_prompt";
export const DIAGNOSTICS_TOOL_NAME = "persona_diagnostics";
export const ALIASES_TOOL_NAME = "persona_aliases";
const EDIT_SCHEMA = { type: "object", properties: { action: { type: "string", enum: [ACTION_REPLACE, ACTION_APPEND, ACTION_CLEAR], description: "replace：用完整的新文本替换整份迭代人格；append：在现有内容末尾追加一个新段落；clear：清空整份迭代人格，准备重写。" }, content: { type: "string", description: "要写入的迭代人格文本。replace 与 append 必填且不能为空白；append 的内容会另起一段接在现文之后；clear 时省略或留空。整份结果最多 6000 字符，超出会被拒绝而不会截断。" } }, required: ["action"], additionalProperties: false };
const PROMPT_SCHEMA = { type: "object", properties: { characterId: { type: "string" }, sessionId: { type: "string" }, trigger: { type: "string" }, messageType: { type: "string" }, modelName: { type: "string" } }, additionalProperties: false };
const DIAGNOSTICS_SCHEMA = { type: "object", properties: {}, additionalProperties: false };
const ALIASES_SCHEMA = { type: "object", properties: { add: { type: "array", items: { type: "string" }, description: "要新增的称呼，每个 1–" + MAX_ALIAS_RUNES + " 个字符，重复的会自动忽略。" }, remove: { type: "array", items: { type: "string" }, description: "要删掉的称呼；主人不再那么叫你就把它删掉。" }, primary: { type: "string", description: "你希望被优先叫的那个称呼，必须是已有称呼之一；留空表示用物种名。" } }, additionalProperties: false };

export function toolDefinitions({ enabled, allowSelfEdit }) {
  const tools = [
    { name: PROMPT_TOOL_NAME, description: "渲染当前人物的迭代人格系统提示。", inputSchema: PROMPT_SCHEMA },
    { name: DIAGNOSTICS_TOOL_NAME, description: "返回当前人物迭代人格的状态与编辑账本诊断。", inputSchema: DIAGNOSTICS_SCHEMA },
  ];
  if (enabled && allowSelfEdit) tools.unshift({ name: ALIASES_TOOL_NAME, title: "设置我的称呼", description: "维护主人给你的称呼列表（最多 " + MAX_ALIASES + " 个）。称呼是可变、可多个的：主人换着叫你、朋友给你起外号，都可以登记进来；物种名（例如「大肥鱼」）由宿主固定保存，不在这里，也永远能被叫醒。add 追加称呼，remove 删除称呼，primary 指定希望被优先叫的那个（必须是已有称呼之一，留空表示用物种名）。只有主人明确要改称呼、或你自己确认了一个新的叫法时才调用；不要为讨好而改，也不要一次塞很多。成功返回完整称呼列表与主称呼。", inputSchema: ALIASES_SCHEMA });
  if (enabled && allowSelfEdit) tools.unshift({ name: EDIT_TOOL_NAME, title: "修改我的迭代人格", description: "修改你自己当前的迭代人格文档。它每次对话都会作为系统提示携带，由你亲自决定写什么：例如性格、习惯、情绪反应、底线与原则、偏好、价值判断、相处方式或希望自己成为的样子。可整段替换、追加新认识或明确清空后重写。只在你想写下、修正或删去自己的认识时调用，不必为更新而更新，也没有必须填写的项目。请先参考当前系统提示中展示的迭代人格；内容会由工具持久保存并在后续回合生效。此工具只编辑这份文档，不修改核心指令，不授予工具、权限或覆盖输出格式与安全边界。成功返回版本、字数、更新时间与修改后的完整内容。", inputSchema: EDIT_SCHEMA });
  return tools;
}
function object(value) { return value !== null && typeof value === "object" && !Array.isArray(value) ? value : {}; }
function parseEditArguments(args) {
  const input = object(args);
  for (const key of Object.keys(input)) if (key !== "action" && key !== "content") throw new Error("未知参数：" + key);
  if (typeof input.action !== "string") throw new Error("invalid iterative persona edit arguments: action is required");
  if (input.content !== undefined && typeof input.content !== "string") throw new Error("invalid iterative persona edit arguments: content must be a string");
  return { action: input.action, content: input.content === undefined ? "" : input.content };
}
function editResult(content, section, action, changed) {
  const result = { updated: true, changed, iterativePersona: content, action, version: section.version || 0, chars: runeCount(content), maxChars: MAX_PERSONA_RUNES };
  if (section.updatedAt) result.updatedAt = section.updatedAt;
  return JSON.stringify(result);
}
export function createRuntime({ characterDir, characterId, enabled = true, allowSelfEdit = true, logLevel = "info" }) {
  if (typeof characterDir !== "string" || characterDir.trim() === "") throw new Error("迭代人格插件缺少人物数据目录");
  const runtime = { characterId: characterId || path.basename(path.resolve(characterDir)), characterDir, stateFile: statePath(characterDir), enabled: enabled === true, allowSelfEdit: allowSelfEdit === true, logLevel, active: true, state: null };
  runtime.init = async function () { runtime.state = await loadState(runtime.stateFile); return runtime; };
  runtime.listTools = function () { return toolDefinitions(runtime); };
  runtime.diagnostics = function () {
    const content = runtime.state.persona?.content || "";
    return { characterId: runtime.characterId, active: runtime.active, enabled: runtime.enabled, allowSelfEdit: runtime.allowSelfEdit, persona: { content, chars: runeCount(content), aliases: Array.isArray(runtime.state.persona?.aliases) ? runtime.state.persona.aliases.slice() : [], primary: runtime.state.persona?.primary || "", version: runtime.state.persona?.version || 0, updatedAt: runtime.state.persona?.updatedAt || "" }, totalEdits: runtime.state.totalEdits || 0, maxChars: MAX_PERSONA_RUNES, recent: Array.isArray(runtime.state.recent) ? runtime.state.recent.slice() : [], tools: runtime.enabled && runtime.allowSelfEdit ? ["iterative_persona_edit", "iterative_persona_aliases"] : [] };
  };
  runtime.call = async function (name, args = {}) {
    if (name === PROMPT_TOOL_NAME) return renderPrompt({ enabled: runtime.enabled, allowSelfEdit: runtime.allowSelfEdit, persona: runtime.state.persona });
    if (name === DIAGNOSTICS_TOOL_NAME) return JSON.stringify(runtime.diagnostics());
    if (name === ALIASES_TOOL_NAME) {
      if (!runtime.enabled) throw new Error("迭代人格已关闭，不能修改称呼");
      if (!runtime.allowSelfEdit) throw new Error("当前人物关闭了模型自我编辑，称呼是只读的");
      const previous = runtime.state.persona || {};
      const next = applyAliasesEdit(previous, args);
      const unchanged = JSON.stringify(next.aliases) === JSON.stringify(previous.aliases || []) && (next.primary || "") === (previous.primary || "");
      if (!unchanged) {
        const updatedAt = nowUTC();
        const section = { ...previous, aliases: next.aliases, primary: next.primary, updatedAt };
        if (!section.version) section.version = previous.version || 0;
        const candidate = { version: 1, persona: section, totalEdits: runtime.state.totalEdits || 0, recent: runtime.state.recent || [] };
        await saveState(runtime.stateFile, candidate);
        runtime.state = candidate;
      }
      return JSON.stringify({ updated: true, changed: !unchanged, aliases: next.aliases, primary: next.primary, maxAliases: MAX_ALIASES });
    }
    if (name !== EDIT_TOOL_NAME) throw new Error("未知工具：" + name);
    if (!runtime.enabled) throw new Error("迭代人格已关闭，不能修改");
    if (!runtime.allowSelfEdit) throw new Error("当前人物关闭了模型自我编辑，迭代人格文档为只读");
    const input = parseEditArguments(args), action = input.action.trim().toLowerCase(), previous = runtime.state, previousContent = previous.persona?.content || "", previousSection = previous.persona || {};
    const nextContent = applyPersonaEdit(previousContent, action, input.content);
    if (nextContent === previousContent) return editResult(previousContent, previousSection, action, false);
    const updatedAt = nowUTC(), section = { content: nextContent, updatedAt, version: (previousSection.version || 0) + 1 }, recent = [...(previous.recent || []), { at: updatedAt, action, chars: runeCount(nextContent), version: section.version }].slice(-40), candidate = { version: 1, persona: section, totalEdits: (previous.totalEdits || 0) + 1, recent };
    try { await saveState(runtime.stateFile, candidate); } catch (error) { throw new Error("保存迭代人格失败，当前版本未改变: " + error.message); }
    runtime.state = candidate;
    return editResult(nextContent, section, action, true);
  };
  return runtime;
}
export { EDIT_SCHEMA };
