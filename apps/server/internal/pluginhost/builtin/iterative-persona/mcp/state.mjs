import fs from "node:fs/promises";
import path from "node:path";
export const STATE_VERSION = 1;
export const MAX_PERSONA_RUNES = 6000;
// 称呼是可变、可多个的：物种名由宿主提供且固定，这里只保存她自己登记的称呼。
// 唤醒词会同时匹配物种名和这些称呼，所以它们必须是结构化列表而不是散在正文里。
export const MAX_ALIASES = 10;
export const MAX_ALIAS_RUNES = 12;
export const MAX_RECENT_EDITS = 40;
export const TIMESTAMP_LAYOUT = "YYYY-MM-DDTHH:mm:ss.SSSZ";
export const ACTION_REPLACE = "replace";
export const ACTION_APPEND = "append";
export const ACTION_CLEAR = "clear";
export function runeCount(text) { return Array.from(text).length; }
export function nowUTC() { return new Date().toISOString(); }
export function statePath(characterDir) { return path.join(characterDir, "plugins", "iterative-persona", "state.json"); }
export function newState() { return { version: STATE_VERSION, persona: {}, totalEdits: 0, recent: [] }; }
function record(v) { return v !== null && typeof v === "object" && !Array.isArray(v); }
function integer(v, name) { if (v !== undefined && v !== null && (!Number.isInteger(v) || v < 0)) throw new Error(name + " must be a non-negative integer"); }
function validateState(input) {
  if (!record(input)) throw new Error("parse state: state must be an object");
  if (input.version !== STATE_VERSION) throw new Error("unsupported state version " + String(input.version));
  const p = input.persona == null ? {} : input.persona;
  if (!record(p)) throw new Error("parse state: persona must be an object");
  if (p.content !== undefined && p.content !== null && typeof p.content !== "string") throw new Error("persona.content must be a string");
  if (p.updatedAt !== undefined && p.updatedAt !== null && typeof p.updatedAt !== "string") throw new Error("persona.updatedAt must be a string");
  integer(p.version, "persona.version");
  const content = p.content || "";
  if (runeCount(content) > MAX_PERSONA_RUNES) throw new Error("stored persona exceeds " + MAX_PERSONA_RUNES + " characters");
  integer(input.totalEdits, "totalEdits");
  if (input.recent !== undefined && input.recent !== null && !Array.isArray(input.recent)) throw new Error("recent must be an array");
  const recent = input.recent || [];
  for (let i = 0; i < recent.length; i++) {
    const item = recent[i];
    if (item === null) continue;
    if (!record(item)) throw new Error("recent[" + i + "] must be an object");
    if (item.at !== undefined && item.at !== null && typeof item.at !== "string") throw new Error("recent[" + i + "].at must be a string");
    if (item.action !== undefined && item.action !== null && typeof item.action !== "string") throw new Error("recent[" + i + "].action must be a string");
    integer(item.chars, "recent[" + i + "].chars"); integer(item.version, "recent[" + i + "].version");
  }
  const aliases = aliasList(p.aliases === undefined || p.aliases === null ? [] : p.aliases);
  const primary = typeof p.primary === "string" && aliases.includes(trimSpace(p.primary)) ? trimSpace(p.primary) : "";
  return { version: STATE_VERSION, persona: { ...(content ? { content } : {}), ...(aliases.length ? { aliases } : {}), ...(primary ? { primary } : {}), ...(p.updatedAt !== undefined && p.updatedAt !== null ? { updatedAt: p.updatedAt } : {}), ...(p.version ? { version: p.version } : {}) }, ...(input.totalEdits ? { totalEdits: input.totalEdits } : {}), ...(recent.length ? { recent: recent.map((x) => ({ at: x?.at ?? "", action: x?.action ?? "", chars: x?.chars ?? 0, version: x?.version ?? 0 })) } : {}) };
}
function goSpace(code) {
  return code === 0x09 || code === 0x0a || code === 0x0b || code === 0x0c || code === 0x0d || code === 0x20 || code === 0x85 || code === 0xa0 || code === 0x1680 || (code >= 0x2000 && code <= 0x200a) || code === 0x2028 || code === 0x2029 || code === 0x202f || code === 0x205f || code === 0x3000;
}
function trimSpace(text) {
  const chars = Array.from(text);
  let start = 0, end = chars.length;
  while (start < end && goSpace(chars[start].codePointAt(0))) start++;
  while (end > start && goSpace(chars[end - 1].codePointAt(0))) end--;
  return chars.slice(start, end).join("");
}
export async function loadState(filePath) {
  let raw;
  try { raw = await fs.readFile(filePath, "utf8"); } catch (error) { if (error?.code === "ENOENT") return newState(); throw error; }
  let parsed; try { parsed = JSON.parse(raw); } catch (error) { throw new Error("parse state: " + error.message); }
  return validateState(parsed);
}
export async function writeAtomic(filePath, data) {
  const directory = path.dirname(filePath), temporary = filePath + ".tmp";
  await fs.mkdir(directory, { recursive: true, mode: 0o700 });
  try { await fs.unlink(temporary); } catch (error) { if (error?.code !== "ENOENT") throw error; }
  let handle;
  try { handle = await fs.open(temporary, "wx", 0o600); await handle.writeFile(data); await handle.sync(); await handle.close(); handle = undefined; await fs.rename(temporary, filePath); }
  catch (error) { if (handle) { try { await handle.close(); } catch {} } try { await fs.unlink(temporary); } catch {} throw error; }
}
function serializableState(state) { const p = state.persona || {}, aliases = aliasList(p.aliases || []), out = { version: STATE_VERSION, persona: { ...(p.content ? { content: p.content } : {}), ...(aliases.length ? { aliases } : {}), ...(p.primary && aliases.includes(p.primary) ? { primary: p.primary } : {}), ...(p.updatedAt ? { updatedAt: p.updatedAt } : {}), ...(p.version ? { version: p.version } : {}) } }; if (state.totalEdits) out.totalEdits = state.totalEdits; if (Array.isArray(state.recent) && state.recent.length) out.recent = state.recent; return out; }
export async function saveState(filePath, state) { await writeAtomic(filePath, JSON.stringify(serializableState(state), null, 2) + String.fromCharCode(10)); }
export function normalizePersonaText(raw) {
  if (typeof raw !== "string") throw new Error("迭代人格内容必须是字符串");
  const nl = String.fromCharCode(10), cr = String.fromCharCode(13), text = trimSpace(raw.replaceAll(cr + nl, nl).replaceAll(cr, nl));
  if (text === "") throw new Error("迭代人格内容不能为空；如确实想清空，请使用 clear");
  for (const character of text) { const code = character.codePointAt(0); if (character !== nl && character !== String.fromCharCode(9) && ((code <= 0x1f) || (code >= 0x7f && code <= 0x9f))) throw new Error("迭代人格不能包含控制字符"); }
  const chars = runeCount(text); if (chars > MAX_PERSONA_RUNES) throw new Error("迭代人格最多 " + MAX_PERSONA_RUNES + " 个字符，当前 " + chars + "；请自己压缩或分段重写，内容未被截断"); return text;
}
// aliasList normalises a list of forms of address: trims, drops blanks and
// duplicates, and rejects entries that are too long or too many.
export function aliasList(value) {
  if (!Array.isArray(value)) throw new Error("称呼列表必须是数组");
  const out = [];
  for (const raw of value) {
    if (typeof raw !== "string") throw new Error("称呼只能包含文字");
    const text = trimSpace(raw);
    if (text === "") continue;
    if (runeCount(text) > MAX_ALIAS_RUNES) throw new Error("称呼“" + text + "”超过 " + MAX_ALIAS_RUNES + " 个字符");
    if (!out.includes(text)) out.push(text);
  }
  if (out.length > MAX_ALIASES) throw new Error("称呼最多 " + MAX_ALIASES + " 个，当前 " + out.length + " 个");
  return out;
}

// applyAliasesEdit adds, removes or promotes forms of address. primary must be
// one of the stored aliases; an empty primary means the species name is used.
export function applyAliasesEdit(section, args) {
  const input = args && typeof args === "object" ? args : {};
  const current = section && typeof section === "object" ? section : {};
  let next = Array.isArray(current.aliases) ? current.aliases.slice() : [];
  if (input.add !== undefined) for (const item of aliasList(input.add)) if (!next.includes(item)) next.push(item);
  if (input.remove !== undefined) { const removing = aliasList(input.remove); next = next.filter((item) => !removing.includes(item)); }
  if (next.length > MAX_ALIASES) throw new Error("称呼最多 " + MAX_ALIASES + " 个，调整后是 " + next.length + " 个，请先删掉一些");
  let primary = typeof input.primary === "string" ? trimSpace(input.primary) : (current.primary || "");
  if (primary !== "" && !next.includes(primary)) throw new Error("primary 必须是已经登记的称呼之一：" + (next.join("、") || "（当前没有称呼）"));
  if (!next.includes(primary)) primary = "";
  return { aliases: next, primary };
}

export function applyPersonaEdit(current, action, raw) {
  const a = typeof action === "string" ? action.trim().toLowerCase() : "";
  if (a === ACTION_CLEAR) { if (typeof raw !== "string" || trimSpace(raw) !== "") throw new Error("clear 不需要 content；若要写入新内容请使用 replace 或 append"); return ""; }
  if (a === ACTION_REPLACE) return normalizePersonaText(raw);
  if (a === ACTION_APPEND) { const addition = normalizePersonaText(raw), nl = String.fromCharCode(10), candidate = trimSpace(current) === "" ? addition : current + nl + nl + addition, chars = runeCount(candidate); if (chars > MAX_PERSONA_RUNES) throw new Error("追加后迭代人格将有 " + chars + " 个字符，超过上限 " + MAX_PERSONA_RUNES + "；请改用 replace 合并或精简，内容未被截断"); return candidate; }
  throw new Error("action 只能是 replace、append 或 clear");
}
