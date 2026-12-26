#!/usr/bin/env node
// xder 文笔插件 · 语料 MCP 服务（stdio / NDJSON JSON-RPC 2.0）
// 数据源：chinese-meme-dict（CC BY 4.0）、CPED（Apache-2.0）
import { createInterface } from 'node:readline';
import { mkdir, readFile, writeFile, rename } from 'node:fs/promises';
import os from 'node:os';
import path from 'node:path';

const SERVER_NAME = 'xder-writing-style';
const SERVER_VERSION = '1.0.0';
const PROTOCOL = '2025-06-18';
const UPDATE_HOURS = Number(process.env.XDER_WRITING_UPDATE_HOURS || 24);
const HOME = process.env.LOCALAPPDATA || process.env.APPDATA || process.env.HOME || os.tmpdir();
const CACHE_DIR = process.env.XDER_WRITING_CACHE || path.join(HOME, 'XDerChatBot', 'writing-style', 'cache');
const MEMES_URLS = [
  'https://gh-proxy.com/https://raw.githubusercontent.com/re-skylar/chinese-meme-dict/main/data/memes.json',
  'https://raw.githubusercontent.com/re-skylar/chinese-meme-dict/main/data/memes.json',
  'https://cdn.jsdelivr.net/gh/re-skylar/chinese-meme-dict@main/data/memes.json',
];
const TONE_URLS = [
  'https://gh-proxy.com/https://raw.githubusercontent.com/scutcyr/CPED/main/data/CPED/valid_split.csv',
  'https://raw.githubusercontent.com/scutcyr/CPED/main/data/CPED/valid_split.csv',
];

let memes = [];
let tone = [];
let meta = { memesAt: 0, toneAt: 0, memesSource: '', toneSource: '', memesError: '', toneError: '' };
let refreshing = null;

function log(event, fields) {
  process.stderr.write(JSON.stringify({ level: 'info', event, fields: fields || {} }) + '\n');
}

async function ensureDir() {
  await mkdir(CACHE_DIR, { recursive: true });
}

async function readJsonSafe(file, fallback) {
  try {
    return JSON.parse(await readFile(file, 'utf8'));
  } catch {
    return fallback;
  }
}

async function writeAtomic(file, text) {
  const tmp = file + '.tmp' + process.pid;
  await writeFile(tmp, text, 'utf8');
  await rename(tmp, file);
}

async function fetchText(urls, timeoutMs) {
  let lastError = '';
  for (const url of urls) {
    const controller = new AbortController();
    const timer = setTimeout(() => controller.abort(), timeoutMs);
    try {
      const res = await fetch(url, { signal: controller.signal });
      clearTimeout(timer);
      if (!res.ok) {
        lastError = url + ' -> HTTP ' + res.status;
        continue;
      }
      return { text: await res.text(), url };
    } catch (error) {
      clearTimeout(timer);
      lastError = url + ' -> ' + (error && error.message ? error.message : String(error));
    }
  }
  throw new Error(lastError || 'all sources failed');
}

function parseCsv(text) {
  const rows = [];
  let row = [];
  let field = '';
  let quoted = false;
  const src = text.charCodeAt(0) === 0xfeff ? text.slice(1) : text;
  for (let i = 0; i < src.length; i++) {
    const ch = src[i];
    if (quoted) {
      if (ch === '"') {
        if (src[i + 1] === '"') { field += '"'; i++; } else { quoted = false; }
      } else {
        field += ch;
      }
      continue;
    }
    if (ch === '"') { quoted = true; continue; }
    if (ch === ',') { row.push(field); field = ''; continue; }
    if (ch === '\n') { row.push(field); rows.push(row); row = []; field = ''; continue; }
    if (ch === '\r') { continue; }
    field += ch;
  }
  if (field.length > 0 || row.length > 0) { row.push(field); rows.push(row); }
  return rows;
}

async function refreshMemes(force) {
  const ageHours = meta.memesAt ? (Date.now() - meta.memesAt) / 3600000 : Infinity;
  if (!force && ageHours < UPDATE_HOURS && memes.length > 0) return;
  const { text, url } = await fetchText(MEMES_URLS, 60000);
  const parsed = JSON.parse(text);
  const entries = Array.isArray(parsed) ? parsed : (parsed.entries || []);
  const normalized = entries
    .filter((e) => e && typeof e.t === 'string' && e.t.trim())
    .map((e) => ({ t: e.t, m: typeof e.m === 'string' ? e.m : '', o: typeof e.o === 'string' ? e.o : '', tag: Array.isArray(e.tag) ? e.tag : [] }));
  memes = normalized;
  meta.memesAt = Date.now();
  meta.memesSource = url;
  meta.memesError = '';
  await writeAtomic(path.join(CACHE_DIR, 'memes.json'), JSON.stringify(normalized));
  await writeAtomic(path.join(CACHE_DIR, 'meta.json'), JSON.stringify(meta));
  log('corpus.memes_updated', { count: normalized.length, source: url });
}

async function refreshTone(force) {
  const ageHours = meta.toneAt ? (Date.now() - meta.toneAt) / 3600000 : Infinity;
  if (!force && ageHours < UPDATE_HOURS && tone.length > 0) return;
  const { text, url } = await fetchText(TONE_URLS, 90000);
  const rows = parseCsv(text);
  if (rows.length < 2) throw new Error('CPED csv is empty');
  const header = rows[0].map((h) => h.trim());
  const idx = {};
  header.forEach((h, i) => { idx[h] = i; });
  const pick = (r, key) => { const i = idx[key]; return i === undefined ? '' : (r[i] || '').trim(); };
  const out = [];
  for (let i = 1; i < rows.length; i++) {
    const r = rows[i];
    const utter = pick(r, 'Utterance');
    if (!utter || utter.length > 120) continue;
    out.push({ u: utter, e: pick(r, 'Emotion'), s: pick(r, 'Sentiment'), d: pick(r, 'DA'), sc: pick(r, 'Scene'), g: pick(r, 'Gender'), a: pick(r, 'Age') });
  }
  tone = out;
  meta.toneAt = Date.now();
  meta.toneSource = url;
  meta.toneError = '';
  await writeAtomic(path.join(CACHE_DIR, 'tone.json'), JSON.stringify(out));
  await writeAtomic(path.join(CACHE_DIR, 'meta.json'), JSON.stringify(meta));
  log('corpus.tone_updated', { count: out.length, source: url });
}

async function loadCache() {
  await ensureDir();
  memes = await readJsonSafe(path.join(CACHE_DIR, 'memes.json'), []);
  tone = await readJsonSafe(path.join(CACHE_DIR, 'tone.json'), []);
  const saved = await readJsonSafe(path.join(CACHE_DIR, 'meta.json'), null);
  if (saved && typeof saved === 'object') meta = Object.assign(meta, saved);
  log('cache.loaded', { memes: memes.length, tone: tone.length });
}

function refreshAll(force) {
  if (refreshing) return refreshing;
  refreshing = (async () => {
    const errors = [];
    try { await refreshMemes(force); } catch (e) { meta.memesError = e.message; errors.push('memes: ' + e.message); }
    try { await refreshTone(force); } catch (e) { meta.toneError = e.message; errors.push('tone: ' + e.message); }
    await writeAtomic(path.join(CACHE_DIR, 'meta.json'), JSON.stringify(meta)).catch(() => {});
    refreshing = null;
    return errors;
  })();
  return refreshing;
}

function searchMemes(args) {
  const q = (args.query || '').trim();
  const tag = (args.tag || '').trim();
  const limit = Math.min(Math.max(Number(args.limit) || 8, 1), 30);
  const ql = q.toLowerCase();
  const scored = [];
  for (const e of memes) {
    if (tag && !e.tag.some((t) => t.includes(tag))) continue;
    let score = 0;
    if (ql) {
      if (e.t.toLowerCase().includes(ql)) score += 10;
      if (e.tag.some((t) => t.toLowerCase().includes(ql))) score += 6;
      if (e.m.toLowerCase().includes(ql)) score += 3;
      if (e.o.toLowerCase().includes(ql)) score += 1;
      if (score === 0) continue;
    }
    scored.push({ score, e });
  }
  scored.sort((a, b) => b.score - a.score || a.e.t.localeCompare(b.e.t));
  return scored.slice(0, limit).map((x) => x.e);
}

function randomMemes(args) {
  const count = Math.min(Math.max(Number(args.count) || 8, 1), 30);
  const tag = (args.tag || '').trim();
  const pool = tag ? memes.filter((e) => e.tag.some((t) => t.includes(tag))) : memes;
  if (pool.length === 0) return [];
  const out = [];
  const used = new Set();
  const wants = Math.min(count, pool.length);
  let guard = 0;
  while (out.length < wants && guard < wants * 40) {
    guard++;
    const i = Math.floor(Math.random() * pool.length);
    if (used.has(i)) continue;
    used.add(i);
    out.push(pool[i]);
  }
  return out;
}

const EMOTION_ALIASES = {
  angry: 'anger', mad: 'anger', annoyed: 'anger',
  happy: 'happy', glad: 'happy', joy: 'happy',
  sad: 'sad', unhappy: 'sad',
  surprise: 'surprise', surprised: 'surprise', astonished: 'surprise', shocked: 'surprise',
  fear: 'fear', scared: 'fear', afraid: 'fear',
  hate: 'hate', disgust: 'hate',
  neutral: 'neutral', calm: 'neutral',
};

function emotionAlias(value) {
  const v = String(value || '').trim().toLowerCase();
  return EMOTION_ALIASES[v] || v;
}

function toneExamples(args) {
  const count = Math.min(Math.max(Number(args.count) || 8, 1), 30);
  const emotion = (args.emotion || '').trim().toLowerCase();
  const scene = (args.scene || '').trim().toLowerCase();
  const keyword = (args.keyword || '').trim();
  let pool = tone;
  if (emotion) {
    const want = emotionAlias(emotion);
    pool = pool.filter((r) => { const lab = r.e.toLowerCase(); return lab === want || lab.includes(want) || want.includes(lab); });
  }
  if (scene) pool = pool.filter((r) => r.sc.toLowerCase().includes(scene));
  if (keyword) pool = pool.filter((r) => r.u.includes(keyword));
  if (pool.length === 0) return [];
  const out = [];
  const used = new Set();
  let guard = 0;
  while (out.length < Math.min(count, pool.length) && guard < count * 40) {
    guard++;
    const i = Math.floor(Math.random() * pool.length);
    if (used.has(i)) continue;
    used.add(i);
    out.push(pool[i]);
  }
  return out;
}

function formatMemes(list) {
  if (list.length === 0) return '没有找到匹配的热梗。可以换个关键词，或者调用 random_memes 随机看一批。';
  return list.map((e, i) => (i + 1) + '. ' + e.t + (e.tag.length ? '（' + e.tag.join('/') + '）' : '') + '\n   释义：' + (e.m || '无') + (e.o && e.o !== '不详' ? '\n   出处：' + e.o : '')).join('\n');
}

function formatTone(list) {
  if (list.length === 0) return '没有匹配的语气样本。可以去掉筛选条件再试。';
  return list.map((r, i) => (i + 1) + '. 「' + r.u + '」' + (r.e ? '  [' + r.e + '/' + r.s + ']' : '')).join('\n');
}

const TOOLS = [
  {
    name: 'search_meme',
    description: '在中文网络热梗库里检索（10808 条，含释义、出处、情绪标签）。想知道某个梗是什么意思、或者想找一个能表达特定情绪/场景的梗时用它。',
    inputSchema: { type: 'object', properties: { query: { type: 'string', description: '关键词，比如 破防、emo、栓Q' }, tag: { type: 'string', description: '情绪或场景标签过滤，比如 震惊、睡觉、开心' }, limit: { type: 'integer', minimum: 1, maximum: 30 } }, additionalProperties: false },
  },
  {
    name: 'random_memes',
    description: '随机抽一批热梗，用来扩展可用词汇，或看看现在流行什么。',
    inputSchema: { type: 'object', properties: { count: { type: 'integer', minimum: 1, maximum: 30 }, tag: { type: 'string', description: '可选的情绪/场景标签' } }, additionalProperties: false },
  },
  {
    name: 'tone_examples',
    description: '取真实中文对话语料里的原话样本，用来感受真人怎么说话、怎么回嘴、怎么带情绪。写回复前参考，不要照抄。',
    inputSchema: { type: 'object', properties: { count: { type: 'integer', minimum: 1, maximum: 30 }, emotion: { type: 'string', description: '情绪英文标签，如 happy/angry/sad/astonished/depress' }, scene: { type: 'string', description: '场景英文标签，如 car/family/work/restaurant' }, keyword: { type: 'string', description: '句子中包含的中文关键词' } }, additionalProperties: false },
  },
  {
    name: 'corpus_status',
    description: '查看语料库状态：条目数、上次更新时间、数据源和错误。',
    inputSchema: { type: 'object', properties: {}, additionalProperties: false },
  },
  {
    name: 'refresh_corpus',
    description: '立即从 GitHub 重新拉取热梗库和真实对话语料。平时会自动更新，只有想马上拿最新数据时才需要调用。',
    inputSchema: { type: 'object', properties: { force: { type: 'boolean' } }, additionalProperties: false },
  },
];

async function callTool(name, args) {
  const a = args && typeof args === 'object' ? args : {};
  if (name === 'corpus_status') {
    const lines = [
      '热梗库：' + memes.length + ' 条' + (meta.memesAt ? '，更新于 ' + new Date(meta.memesAt).toLocaleString('zh-CN') : '，尚未下载'),
      '对话语料：' + tone.length + ' 条' + (meta.toneAt ? '，更新于 ' + new Date(meta.toneAt).toLocaleString('zh-CN') : '，尚未下载'),
      '自动更新：每 ' + UPDATE_HOURS + ' 小时检查一次',
    ];
    if (meta.memesError) lines.push('热梗库错误：' + meta.memesError);
    if (meta.toneError) lines.push('对话语料错误：' + meta.toneError);
    return lines.join('\n');
  }
  if (name === 'refresh_corpus') {
    const errors = await refreshAll(true);
    const lines = ['已刷新：热梗库 ' + memes.length + ' 条，对话语料 ' + tone.length + ' 条。'];
    if (errors.length) lines.push('部分失败：' + errors.join('；'));
    return lines.join('\n');
  }
  if (memes.length === 0 || tone.length === 0) {
    const errors = await refreshAll(false);
    if (memes.length === 0 && tone.length === 0) {
      return '语料还没准备好：' + (errors.join('；') || '没有缓存');
    }
  }
  if (name === 'search_meme') return formatMemes(searchMemes(a));
  if (name === 'random_memes') return formatMemes(randomMemes(a));
  if (name === 'tone_examples') return formatTone(toneExamples(a));
  throw new Error('unknown tool: ' + name);
}

function respond(id, result) {
  process.stdout.write(JSON.stringify({ jsonrpc: '2.0', id, result }) + '\n');
}

function respondError(id, code, message) {
  process.stdout.write(JSON.stringify({ jsonrpc: '2.0', id, error: { code, message } }) + '\n');
}

async function handle(msg) {
  const id = msg.id;
  const method = msg.method;
  const params = msg.params || {};
  if (method === 'initialize') {
    respond(id, { protocolVersion: PROTOCOL, capabilities: { tools: {} }, serverInfo: { name: SERVER_NAME, version: SERVER_VERSION } });
    return;
  }
  if (method === 'notifications/initialized') return;
  if (method === 'ping') { respond(id, {}); return; }
  if (method === 'tools/list') { respond(id, { tools: TOOLS }); return; }
  if (method === 'tools/call') {
    try {
      const text = await callTool(params.name, params.arguments);
      respond(id, { content: [{ type: 'text', text }] });
    } catch (error) {
      respond(id, { content: [{ type: 'text', text: '调用失败：' + (error && error.message ? error.message : String(error)) }], isError: true });
    }
    return;
  }
  if (id !== undefined && id !== null) respondError(id, -32601, 'method not found: ' + method);
}

async function main() {
  await loadCache();
  refreshAll(false).catch(() => {});
  const rl = createInterface({ input: process.stdin, crlfDelay: Infinity });
  rl.on('line', (line) => {
    const trimmed = line.trim();
    if (!trimmed) return;
    let msg;
    try { msg = JSON.parse(trimmed); } catch { return; }
    handle(msg).catch((error) => {
      log('handler.failed', { error: String(error && error.message ? error.message : error) });
    });
  });
  rl.on('close', () => { process.exit(0); });
}

main().catch((error) => {
  log('server.crashed', { error: String(error && error.message ? error.message : error) });
  process.exit(1);
});
