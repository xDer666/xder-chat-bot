import { CharacterModelError } from "./errors.js";
import { assertCubismCore, resolveRuntime } from "./runtime.js";
import { destroyModelOnce } from "./safeDestroy.js";
import type {
  CharacterModelDescriptor,
  CharacterModelExpressionRef,
  CharacterModelIdleMotionRef,
  CharacterModelLicense,
  CharacterModelUsage,
  Live2DModelLike,
  Live2DRuntime,
} from "./types.js";

/* ------------------------------- 公共类型 ------------------------------- */

/** 可直接渲染给用户的署名信息。 */
export interface LoadedAttribution {
  /** 是否必须在界面上展示署名（不可再分发的模型恒为 true）。 */
  required: boolean;
  author: string;
  source: string;
  url?: string;
  note?: string;
  /** 归一化后的授权文案。 */
  licenseText: string;
  redistributable: boolean;
  /** 拼好的一行署名，例如「模型：大肥鱼 · 原画/拆分：神宫凉子 · Live2D 建模：霓虹猫_NeonNeko」。 */
  text: string;
}

/** 表情可用性（下标来自 model3.json 中的顺序）。 */
export interface LoadedExpressionRef {
  name: string;
  index: number;
  file: string;
  /** 文件是否真实存在；false 时不要调用 setExpression。 */
  available: boolean;
}

/** 动作组概览。 */
export interface LoadedMotionGroupRef {
  name: string;
  count: number;
}

/** loadCharacterModel 的返回值：模型实例 + 元信息 + 幂等清理。 */
export interface LoadedCharacterModel {
  readonly descriptor: CharacterModelDescriptor;
  readonly model: Live2DModelLike;
  /** 解析后的模型目录（URL）。 */
  readonly baseUrl: string;
  /** 解析后的 model3.json 地址。 */
  readonly manifestUrl: string;
  readonly attribution: LoadedAttribution;
  /** 待机组名；undefined 表示模型没有任何动作（舞台会退化为程序化待机）。 */
  readonly idleGroup: string | undefined;
  readonly expressions: LoadedExpressionRef[];
  readonly motionGroups: LoadedMotionGroupRef[];
  /** 兜底静态图（相对 rootPath 解析后的 URL）。 */
  readonly fallbackImageUrl: string | undefined;
  /** 加载阶段的可恢复问题（缺表情文件、目录不可列举等）。 */
  readonly warnings: string[];
  readonly disposed: boolean;
  /** 幂等销毁模型与纹理；舞台接管后再调用也安全。 */
  dispose(): void;
}

export interface LoadCharacterModelOptions {
  /** 使用场景，默认 "local"。published 时不可再分发的模型会被拒绝。 */
  usage?: CharacterModelUsage;
  /** 直接指定运行时（UMD 全局之外的场景）。 */
  runtime?: Live2DRuntime;
  /** 描述文件的地址，用于解析相对 rootPath。 */
  descriptorUrl?: string;
  /** 强制指定模型目录的访问基址（demo / 本地静态服务）。 */
  baseUrlOverride?: string;
  /** 把本机绝对路径映射成网页可访问 URL；桌面壳或本地服务注入。 */
  pathToUrl?: (absolutePath: string) => string;
  /** 替换 fetch（测试或自定义鉴权）。 */
  fetchImpl?: typeof fetch;
  /** 透传给 pixi-live2d-display 的额外选项。 */
  modelOptions?: Record<string, unknown>;
  /** 跳过资产探测（已知资源可用时的提速开关）。 */
  skipProbe?: boolean;
}

export interface NormalizedDescriptor {
  descriptor: CharacterModelDescriptor;
  warnings: string[];
}

/* ------------------------------- 路径工具 ------------------------------- */

const URL_SCHEME = /^[a-z][a-z0-9+.-]*:\/\//i;
const HTML_LIKE = /text\/html|application\/xhtml/i;

function isRecord(value: unknown): value is Record<string, unknown> {
  return typeof value === "object" && value !== null && !Array.isArray(value);
}

function isAbsoluteUrl(value: string): boolean {
  return URL_SCHEME.test(value);
}

function isWindowsAbsolutePath(value: string): boolean {
  return /^[a-z]:[\\/]/i.test(value) || value.startsWith("\\\\");
}

function isPosixAbsolutePath(value: string): boolean {
  return value.startsWith("/");
}

function readEnv(name: string): string | undefined {
  const env = (globalThis as { process?: { env?: Record<string, string | undefined> } }).process?.env;
  return env?.[name];
}

/** 展开 %LOCALAPPDATA% 这类环境变量与 ~ 前缀（浏览器里没有环境变量，原样保留）。 */
export function expandLocalPath(value: string): string {
  let out = value.trim();
  out = out.replace(/%([A-Za-z_][A-Za-z0-9_]*)%/g, (match, name: string) => readEnv(name) ?? match);
  if (out === "~" || out.startsWith("~/") || out.startsWith("~\\")) {
    const home = readEnv("HOME") ?? readEnv("USERPROFILE");
    if (home) out = home + out.slice(1);
  }
  return out;
}

function ensureTrailingSlash(value: string): string {
  return value.endsWith("/") ? value : `${value}/`;
}

function toFileUrl(path: string): string {
  const normalized = path.replace(/\\/g, "/");
  const prefixed = normalized.startsWith("/") ? normalized : `/${normalized}`;
  return `file://${prefixed}`;
}

function isFileProtocolPage(): boolean {
  return typeof globalThis.location !== "undefined" && globalThis.location.protocol === "file:";
}

/**
 * 是否运行在 Node（而非浏览器 / 渲染进程）。
 * 判定用途：浏览器里 "/models/x/" 是站内 URL，Node 里才是 POSIX 本机路径。
 */
function isNodeRuntime(): boolean {
  const proc = (globalThis as { process?: { versions?: { node?: string } } }).process;
  return typeof proc?.versions?.node === "string" && typeof globalThis.location === "undefined";
}

/** 把一个相对路径拼到基址上，兼容 URL 基址与「站内相对基址」（如 /models/x/）。 */
export function resolveAssetUrl(baseUrl: string, relative: string): string {
  const raw = relative.trim();
  if (!raw) return ensureTrailingSlash(baseUrl);
  if (isAbsoluteUrl(raw)) return raw;
  const rel = raw.replace(/\\/g, "/").replace(/^\.\//, "");
  try {
    return new URL(rel, ensureTrailingSlash(baseUrl)).href;
  } catch {
    // baseUrl 是站内相对路径（如 /models/x/），用当前页面地址兜底。
  }
  const pageHref = typeof globalThis.location !== "undefined" ? globalThis.location.href : undefined;
  if (pageHref) {
    try {
      return new URL(rel, new URL(ensureTrailingSlash(baseUrl), pageHref)).href;
    } catch {
      // 继续走字符串拼装
    }
  }
  return ensureTrailingSlash(baseUrl) + rel;
}

/**
 * 决定模型目录的访问基址。
 * 优先级：baseUrlOverride > descriptor.serveUrl > descriptor.rootPath。
 * rootPath 是本机绝对路径时，必须由 pathToUrl 或 file:// 页面把它变成 URL——
 * 浏览器本身没有权限直接读磁盘，这一点不能靠猜测绕过。
 */
export function resolveModelBaseUrl(
  descriptor: CharacterModelDescriptor,
  options: Pick<LoadCharacterModelOptions, "baseUrlOverride" | "descriptorUrl" | "pathToUrl"> = {},
): string {
  const rootPath = descriptor.rootPath?.trim() ?? "";
  if (!rootPath) {
    throw new CharacterModelError("E_ROOT_PATH_MISSING", `模型「${descriptor.id}」的 rootPath 为空。`);
  }

  // 两个 URL 字段（覆盖值 / serveUrl）语义就是「网页可达地址」，不做本机路径解释；
  // 只有 rootPath 才可能指向本机目录。
  const candidates: { value: string; fromUrlField: boolean }[] = [];
  if (options.baseUrlOverride?.trim()) candidates.push({ value: options.baseUrlOverride, fromUrlField: true });
  if (descriptor.serveUrl?.trim()) candidates.push({ value: descriptor.serveUrl, fromUrlField: true });
  candidates.push({ value: rootPath, fromUrlField: false });

  const blocked: string[] = [];
  for (const { value: candidate, fromUrlField } of candidates) {
    const expanded = expandLocalPath(candidate);
    if (!expanded) continue;
    if (isAbsoluteUrl(expanded)) return ensureTrailingSlash(expanded);
    if (isWindowsAbsolutePath(expanded)) {
      if (options.pathToUrl) return ensureTrailingSlash(options.pathToUrl(expanded));
      if (isFileProtocolPage()) return ensureTrailingSlash(toFileUrl(expanded));
      blocked.push(expanded);
      continue;
    }
    if (isPosixAbsolutePath(expanded)) {
      const treatAsLocalPath = !fromUrlField && (isNodeRuntime() || Boolean(options.pathToUrl));
      if (!treatAsLocalPath) {
        // 站内绝对 URL：直接交给 fetch / new URL 解析（浏览器里的常态）
        return ensureTrailingSlash(expanded);
      }
      if (options.pathToUrl) return ensureTrailingSlash(options.pathToUrl(expanded));
      blocked.push(expanded);
      continue;
    }
    // 相对路径：按描述文件所在位置解析。
    if (expanded.includes("%")) {
      throw new CharacterModelError(
        "E_ROOT_PATH_MISSING",
        `模型「${descriptor.id}」的 rootPath 里有无法展开的环境变量：${candidate}`,
        { hint: "浏览器里没有环境变量，请写完整绝对路径，或用 loadCharacterModel 的 pathToUrl 自行映射。", detail: { rootPath: candidate } },
      );
    }
    const base = options.descriptorUrl;
    if (base) {
      try {
        return ensureTrailingSlash(new URL(expanded, base).href);
      } catch {
        // descriptorUrl 不是绝对地址，退回站内相对解析
      }
    }
    return ensureTrailingSlash(expanded);
  }

  const blockedHint = blocked.length
    ? `rootPath 是本机路径（${blocked.join("、")}），浏览器读不到磁盘。`
    : "没有可用的模型目录地址。";
  throw new CharacterModelError(
    "E_ROOT_PATH_NOT_SERVABLE",
    `无法把模型「${descriptor.name}」的目录变成可访问地址。${blockedHint}`,
    { detail: { rootPath, serveUrl: descriptor.serveUrl } },
  );
}

/* ------------------------------ 描述文件校验 ------------------------------ */

function requireString(record: Record<string, unknown>, key: string, where: string): string {
  const value = record[key];
  if (typeof value !== "string" || value.trim().length === 0) {
    throw new CharacterModelError("E_DESCRIPTOR_INVALID", `${where}.${key} 必须是非空字符串。`, {
      detail: { field: `${where}.${key}`, received: typeof value },
    });
  }
  return value.trim();
}

function optionalString(record: Record<string, unknown>, key: string, where: string): string | undefined {
  const value = record[key];
  if (value === undefined || value === null) return undefined;
  if (typeof value !== "string") {
    throw new CharacterModelError("E_DESCRIPTOR_INVALID", `${where}.${key} 必须是字符串。`, { detail: { field: `${where}.${key}` } });
  }
  return value.trim() || undefined;
}

function parseLicense(raw: unknown): CharacterModelLicense {
  if (typeof raw === "string" && raw.trim()) return raw.trim();
  if (isRecord(raw)) {
    const spdx = optionalString(raw, "spdx", "license");
    const text = optionalString(raw, "text", "license");
    const url = optionalString(raw, "url", "license");
    if (spdx || text) return { spdx, text, url };
  }
  throw new CharacterModelError(
    "E_LICENSE_MISSING",
    "descriptor 缺少 license：请填 SPDX 标识（如 \"CC0-1.0\"）或自定义授权文本。",
    { detail: { field: "license" } },
  );
}

/** 把 license 归一化成人能读的一行文本。 */
export function formatLicense(license: CharacterModelLicense): string {
  if (typeof license === "string") return license;
  const parts: string[] = [];
  if (license.spdx) parts.push(license.spdx);
  if (license.text) parts.push(license.text);
  if (license.url) parts.push(license.url);
  return parts.join(" · ");
}

function parseIdleMotion(raw: unknown): CharacterModelIdleMotionRef | undefined {
  if (raw === undefined || raw === null) return undefined;
  if (typeof raw === "string") return raw.trim() || undefined;
  if (isRecord(raw)) {
    const group = requireString(raw, "group", "idleMotion");
    const index = raw["index"];
    if (index === undefined || index === null) return { group };
    if (typeof index !== "number" || !Number.isInteger(index) || index < 0) {
      throw new CharacterModelError("E_DESCRIPTOR_INVALID", "idleMotion.index 必须是非负整数。", { detail: { field: "idleMotion.index" } });
    }
    return { group, index };
  }
  throw new CharacterModelError("E_DESCRIPTOR_INVALID", "idleMotion 必须是动作组名或 { group, index } 对象。", {
    detail: { field: "idleMotion" },
  });
}

function parseExpressions(raw: unknown): CharacterModelExpressionRef[] | undefined {
  if (raw === undefined || raw === null) return undefined;
  if (!Array.isArray(raw)) {
    throw new CharacterModelError("E_DESCRIPTOR_INVALID", "expressions 必须是数组。", { detail: { field: "expressions" } });
  }
  return raw.map((item, index) => {
    if (typeof item === "string" && item.trim()) return { name: item.trim() };
    if (isRecord(item)) return { name: requireString(item, "name", `expressions[${index}]`), file: optionalString(item, "file", `expressions[${index}]`) };
    throw new CharacterModelError("E_DESCRIPTOR_INVALID", `expressions[${index}] 必须是字符串或 { name } 对象。`, {
      detail: { field: `expressions[${index}]` },
    });
  });
}

/** descriptor 里声明的待机组名。 */
export function idleGroupFromDescriptor(descriptor: CharacterModelDescriptor): string | undefined {
  const idle = descriptor.idleMotion;
  if (!idle) return undefined;
  return typeof idle === "string" ? idle : idle.group;
}

/**
 * 校验描述文件并做授权判定。
 * - redistributable=false + usage=published → 直接拒绝（E_LICENSE_NOT_REDISTRIBUTABLE）
 * - redistributable=false → 允许本机加载，但要求 attribution 完整并标记必须署名
 */
export function normalizeDescriptor(input: unknown, usage: CharacterModelUsage = "local"): NormalizedDescriptor {
  if (!isRecord(input)) {
    throw new CharacterModelError("E_DESCRIPTOR_INVALID", "descriptor 必须是 JSON 对象。", { detail: { received: typeof input } });
  }

  const id = requireString(input, "id", "descriptor");
  const name = requireString(input, "name", "descriptor");
  const rootPath = requireString(input, "rootPath", "descriptor");
  const manifest = requireString(input, "manifest", "descriptor");

  const attributionRaw = input["attribution"];
  if (!isRecord(attributionRaw)) {
    throw new CharacterModelError("E_ATTRIBUTION_MISSING", `模型「${id}」缺少 attribution（作者 / 来源）。`, {
      detail: { field: "attribution" },
    });
  }
  const author = requireString(attributionRaw, "author", "attribution");
  const source = requireString(attributionRaw, "source", "attribution");
  const attributionUrl = optionalString(attributionRaw, "url", "attribution");
  const attributionNote = optionalString(attributionRaw, "note", "attribution");

  const license = parseLicense(input["license"]);

  const redistributableRaw = input["redistributable"];
  if (typeof redistributableRaw !== "boolean") {
    throw new CharacterModelError(
      "E_DESCRIPTOR_INVALID",
      "descriptor 必须显式声明 redistributable: true | false（这决定模型能不能随产品分发）。",
      { detail: { field: "redistributable" } },
    );
  }

  const warnings: string[] = [];

  if (!redistributableRaw) {
    if (!attributionUrl) {
      throw new CharacterModelError(
        "E_ATTRIBUTION_MISSING",
        `模型「${name}」不可再分发，必须提供 attribution.url（原作者发布页）才能在本机加载。`,
        { detail: { field: "attribution.url", modelId: id } },
      );
    }
    if (usage === "published") {
      throw new CharacterModelError(
        "E_LICENSE_NOT_REDISTRIBUTABLE",
        `模型「${name}」声明 redistributable=false（作者禁止再分发），不能用于随产品分发 / 对外托管的场景。`,
        { detail: { modelId: id, usage, license: formatLicense(license), attributionUrl } },
      );
    }
    warnings.push(`「${name}」不可再分发：仅允许本机加载，界面必须显示来源署名（${author} · ${source}）。`);
  }

  if (!manifest.toLowerCase().endsWith(".model3.json")) {
    warnings.push(`manifest 通常应以 .model3.json 结尾，当前是「${manifest}」，请确认这是 Cubism 4 模型清单。`);
  }

  const descriptor: CharacterModelDescriptor = {
    id,
    name,
    attribution: { author, source, url: attributionUrl, note: attributionNote },
    license,
    redistributable: redistributableRaw,
    rootPath,
    manifest,
    serveUrl: optionalString(input, "serveUrl", "descriptor"),
    idleMotion: parseIdleMotion(input["idleMotion"]),
    expressions: parseExpressions(input["expressions"]),
    fallbackImage: optionalString(input, "fallbackImage", "descriptor"),
    schemaVersion: input["schemaVersion"] === 1 ? 1 : undefined,
    notes: optionalString(input, "notes", "descriptor"),
  };

  return { descriptor, warnings };
}

/** 发布前的硬校验：任何要随产品分发的模型都必须过这一关。 */
export function assertModelCanBePublished(descriptor: CharacterModelDescriptor): void {
  if (descriptor.redistributable) return;
  throw new CharacterModelError(
    "E_LICENSE_NOT_REDISTRIBUTABLE",
    `模型「${descriptor.name}」不允许再分发，不能进入发布产物。`,
    { detail: { modelId: descriptor.id, license: formatLicense(descriptor.license) } },
  );
}

/* ------------------------------ 资产探测 ------------------------------ */

interface ProbeResult {
  ok: boolean;
  status: number;
  contentType: string | undefined;
  error: unknown;
}

function isHtmlLike(contentType: string | undefined): boolean {
  return typeof contentType === "string" && HTML_LIKE.test(contentType);
}

/** HEAD 探测（必要时退回 GET）；不下载完整内容。 */
async function probe(fetchImpl: typeof fetch, url: string): Promise<ProbeResult> {
  try {
    const head = await fetchImpl(url, { method: "HEAD", cache: "no-cache" });
    if (head.ok) return { ok: true, status: head.status, contentType: head.headers.get("content-type") ?? undefined, error: undefined };
    if (head.status !== 405 && head.status !== 501) {
      return { ok: false, status: head.status, contentType: head.headers.get("content-type") ?? undefined, error: undefined };
    }
  } catch (error) {
    // 有些服务端直接拒绝 HEAD，下面用 GET 再确认一次
    try {
      const get = await fetchImpl(url, { method: "GET", cache: "no-cache" });
      return { ok: get.ok, status: get.status, contentType: get.headers.get("content-type") ?? undefined, error: undefined };
    } catch (inner) {
      return { ok: false, status: 0, contentType: undefined, error: inner ?? error };
    }
  }
  try {
    const get = await fetchImpl(url, { method: "GET", cache: "no-cache" });
    return { ok: get.ok, status: get.status, contentType: get.headers.get("content-type") ?? undefined, error: undefined };
  } catch (error) {
    return { ok: false, status: 0, contentType: undefined, error };
  }
}

function shortName(url: string): string {
  const parts = url.split("/");
  return decodeURIComponent(parts[parts.length - 1] ?? url);
}

/* ------------------------------ 清单解析 ------------------------------ */

interface ManifestMotionGroup {
  name: string;
  files: string[];
}

export interface ParsedManifest {
  moc: string;
  textures: string[];
  physics: string | undefined;
  displayInfo: string | undefined;
  expressions: { name: string; file: string }[];
  motionGroups: ManifestMotionGroup[];
}

/** 解析并校验 model3.json 的必要结构。 */
export function parseManifest(json: unknown): ParsedManifest {
  if (!isRecord(json)) {
    throw new CharacterModelError("E_MANIFEST_INVALID", "model3.json 的顶层必须是对象。", { detail: { field: "<root>" } });
  }
  const fileReferences = json["FileReferences"];
  if (!isRecord(fileReferences)) {
    throw new CharacterModelError("E_MANIFEST_INVALID", "model3.json 缺少 FileReferences，可能不是 Cubism 4 模型清单。", {
      detail: { field: "FileReferences" },
    });
  }

  const mocRaw = fileReferences["Moc"];
  if (typeof mocRaw !== "string" || !mocRaw.trim()) {
    throw new CharacterModelError("E_MANIFEST_INVALID", "model3.json 的 FileReferences.Moc 缺失，无法定位 moc3 文件。", {
      detail: { field: "FileReferences.Moc" },
    });
  }

  const texturesRaw = fileReferences["Textures"];
  if (!Array.isArray(texturesRaw) || texturesRaw.length === 0) {
    throw new CharacterModelError("E_MANIFEST_INVALID", "model3.json 的 FileReferences.Textures 为空，模型没有贴图。", {
      detail: { field: "FileReferences.Textures" },
    });
  }
  const textures = texturesRaw.filter((item): item is string => typeof item === "string" && item.trim().length > 0);
  if (textures.length === 0) {
    throw new CharacterModelError("E_MANIFEST_INVALID", "model3.json 的 FileReferences.Textures 里没有有效路径。", {
      detail: { field: "FileReferences.Textures" },
    });
  }

  const expressions: { name: string; file: string }[] = [];
  const expressionsRaw = fileReferences["Expressions"];
  if (Array.isArray(expressionsRaw)) {
    for (const item of expressionsRaw) {
      if (!isRecord(item)) continue;
      const file = typeof item["File"] === "string" ? item["File"].trim() : "";
      if (!file) continue;
      const name = typeof item["Name"] === "string" && item["Name"].trim() ? item["Name"].trim() : file;
      expressions.push({ name, file });
    }
  }

  const motionGroups: ManifestMotionGroup[] = [];
  const motionsRaw = fileReferences["Motions"];
  if (isRecord(motionsRaw)) {
    for (const [group, entries] of Object.entries(motionsRaw)) {
      if (!Array.isArray(entries)) continue;
      const files = entries
        .map((entry) => (isRecord(entry) && typeof entry["File"] === "string" ? entry["File"].trim() : ""))
        .filter((file) => file.length > 0);
      if (files.length > 0) motionGroups.push({ name: group, files });
    }
  }

  const physics = typeof fileReferences["Physics"] === "string" ? fileReferences["Physics"].trim() : undefined;
  const displayInfo = typeof fileReferences["DisplayInfo"] === "string" ? fileReferences["DisplayInfo"].trim() : undefined;

  return { moc: mocRaw.trim(), textures, physics, displayInfo, expressions, motionGroups };
}

async function loadManifest(
  fetchImpl: typeof fetch,
  manifestUrl: string,
  descriptor: CharacterModelDescriptor,
): Promise<ParsedManifest> {
  let response: Response;
  try {
    response = await fetchImpl(manifestUrl, { cache: "no-cache" });
  } catch (error) {
    throw new CharacterModelError("E_MODEL_ROOT_MISSING", `读取模型清单时网络出错：${manifestUrl}`, {
      cause: error,
      detail: { manifestUrl, rootPath: descriptor.rootPath, serveUrl: descriptor.serveUrl },
    });
  }

  if (!response.ok || isHtmlLike(response.headers.get("content-type") ?? undefined)) {
    throw new CharacterModelError(
      "E_MANIFEST_MISSING",
      `找不到模型清单（HTTP ${response.status}）：${manifestUrl}`,
      {
        hint:
          "确认 manifest 字段与实际文件名一致（含空格 / 中文 / 大小写）；若服务端返回 HTML（SPA fallback），说明该路径没有被当成静态文件。",
        detail: { manifestUrl, rootPath: descriptor.rootPath, serveUrl: descriptor.serveUrl, status: response.status },
      },
    );
  }

  const text = await response.text();
  let json: unknown;
  try {
    json = JSON.parse(text);
  } catch (error) {
    throw new CharacterModelError("E_MANIFEST_INVALID", `model3.json 不是合法 JSON：${manifestUrl}`, {
      cause: error,
      detail: { manifestUrl, bodyPreview: text.slice(0, 120) },
    });
  }

  return parseManifest(json);
}

/* ------------------------------ 待机组识别 ------------------------------ */

export function detectIdleGroup(model: Live2DModelLike, descriptor: CharacterModelDescriptor): string | undefined {
  const definitions = model.internalModel?.motionManager?.definitions ?? {};
  const names = Object.keys(definitions);
  const match = (candidate: string): string | undefined =>
    names.find((name) => name.toLowerCase() === candidate.toLowerCase());

  // descriptor 显式写了，就尊重它（即使清单里没有，也留给舞台去报警）
  const preferred = idleGroupFromDescriptor(descriptor);
  if (preferred) return match(preferred) ?? preferred;

  // 否则只在清单里真实存在时返回，避免对没有动作的模型瞎猜
  const managerIdle = model.internalModel?.motionManager?.groups?.idle;
  if (managerIdle) {
    const found = match(managerIdle);
    if (found) return found;
  }
  return match("idle");
}

function buildAttribution(descriptor: CharacterModelDescriptor): LoadedAttribution {
  const licenseText = formatLicense(descriptor.license);
  const parts = [`模型：${descriptor.name}`, `作者：${descriptor.attribution.author}`, `来源：${descriptor.attribution.source}`];
  if (licenseText) parts.push(`授权：${licenseText}`);
  if (descriptor.attribution.url) parts.push(descriptor.attribution.url);
  return {
    required: !descriptor.redistributable,
    author: descriptor.attribution.author,
    source: descriptor.attribution.source,
    url: descriptor.attribution.url,
    note: descriptor.attribution.note,
    licenseText,
    redistributable: descriptor.redistributable,
    text: parts.join(" · "),
  };
}

/* ------------------------------ 主流程 ------------------------------ */

/**
 * 加载一个角色形象模型。
 *
 * 顺序：校验描述与授权 → 解析目录地址 → 探测目录 → 读清单 → 探测 moc3 / 贴图 →
 * 探测可选资源（打印告警）→ 检查 Cubism Core 与运行时 → 交给 pixi-live2d-display 加载。
 */
export async function loadCharacterModel(
  input: unknown,
  options: LoadCharacterModelOptions = {},
): Promise<LoadedCharacterModel> {
  const fetchImpl =
    options.fetchImpl ?? (typeof globalThis.fetch === "function" ? globalThis.fetch.bind(globalThis) : undefined);
  if (!fetchImpl) {
    throw new CharacterModelError("E_MODEL_LOAD_FAILED", "当前环境没有 fetch，无法读取模型文件。", {
      hint: "浏览器与 Node 18+ 都自带 fetch；其他环境请通过 fetchImpl 传入。",
    });
  }

  const usage = options.usage ?? "local";
  const { descriptor, warnings } = normalizeDescriptor(input, usage);
  const baseUrl = resolveModelBaseUrl(descriptor, options);
  const manifestUrl = resolveAssetUrl(baseUrl, descriptor.manifest);

  // 1) 目录探测：拦住网络不可达 / 403 这类问题；目录不可列举不算失败（很多静态服务不提供 index）。
  const folderProbe = await probe(fetchImpl, baseUrl);
  if (!folderProbe.ok) {
    if (folderProbe.status === 0) {
      throw new CharacterModelError("E_MODEL_ROOT_MISSING", `无法访问模型目录「${baseUrl}」：网络错误或被跨域策略拦截。`, {
        detail: { baseUrl, rootPath: descriptor.rootPath, modelId: descriptor.id },
      });
    }
    if (folderProbe.status === 401 || folderProbe.status === 403) {
      throw new CharacterModelError("E_MODEL_ROOT_MISSING", `模型目录「${baseUrl}」禁止访问（HTTP ${folderProbe.status}）。`, {
        detail: { baseUrl, status: folderProbe.status, modelId: descriptor.id },
      });
    }
    if (folderProbe.status !== 404 && folderProbe.status !== 410) {
      warnings.push(`模型目录探测返回 HTTP ${folderProbe.status}，已改用清单探测：${baseUrl}`);
    }
  }

  // 2) 清单
  const manifest = await loadManifest(fetchImpl, manifestUrl, descriptor);

  // 3) 必需资产：moc3 与贴图
  const mocUrl = resolveAssetUrl(baseUrl, manifest.moc);
  const textureUrls = manifest.textures.map((texture) => resolveAssetUrl(baseUrl, texture));
  const physicsUrl = manifest.physics ? resolveAssetUrl(baseUrl, manifest.physics) : undefined;
  const fallbackImageUrl = descriptor.fallbackImage ? resolveAssetUrl(baseUrl, descriptor.fallbackImage) : undefined;

  if (!options.skipProbe) {
    const mocProbe = await probe(fetchImpl, mocUrl);
    if (!mocProbe.ok || isHtmlLike(mocProbe.contentType)) {
      throw new CharacterModelError(
        "E_MOC3_MISSING",
        `模型文件缺失或不可读：${shortName(mocUrl)}（HTTP ${mocProbe.status || "-"}）`,
        {
          hint:
            "FileReferences.Moc 指向的文件必须真实存在；若服务端返回 HTML 说明静态路由没命中。模型目录里不要漏拷 .moc3。",
          detail: { mocUrl, status: mocProbe.status, contentType: mocProbe.contentType },
        },
      );
    }

    const textureProbes = await Promise.all(textureUrls.map((url) => probe(fetchImpl, url)));
    const missingTextures = textureUrls.filter((_, index) => {
      const result = textureProbes[index];
      return !result || !result.ok || isHtmlLike(result.contentType);
    });
    if (missingTextures.length > 0) {
      throw new CharacterModelError(
        "E_TEXTURE_MISSING",
        `贴图缺失 ${missingTextures.length}/${textureUrls.length}：${missingTextures.map(shortName).join("、")}`,
        { hint: "FileReferences.Textures 列出的 PNG 必须全部存在；注意子目录名大小写与中文名。", detail: { missing: missingTextures, textureUrls } },
      );
    }
  }

  // 4) 表情可用性（缺失只告警：模型本身还能加载）
  const expressionProbes = options.skipProbe
    ? []
    : await Promise.all(manifest.expressions.map((expression) => probe(fetchImpl, resolveAssetUrl(baseUrl, expression.file))));
  const allExpressions: LoadedExpressionRef[] = manifest.expressions.map((expression, index) => {
    const result = expressionProbes[index];
    const available = options.skipProbe ? true : Boolean(result?.ok) && !isHtmlLike(result?.contentType);
    if (!available) warnings.push(`表情「${expression.name}」的文件 ${expression.file} 不存在，已标记为不可用。`);
    return { name: expression.name, index, file: expression.file, available };
  });

  // descriptor.expressions 是 UI 白名单：只暴露指定表情，顺序照 descriptor 来
  let expressions = allExpressions;
  if (descriptor.expressions && descriptor.expressions.length > 0) {
    const picked: LoadedExpressionRef[] = [];
    for (const wanted of descriptor.expressions) {
      const wantedName = typeof wanted === "string" ? wanted : wanted.name;
      const hit = allExpressions.find(
        (item) =>
          item.name.toLowerCase() === wantedName.toLowerCase() || item.file.toLowerCase() === wantedName.toLowerCase(),
      );
      if (!hit) {
        warnings.push(`descriptor.expressions 里的「${wantedName}」在模型清单里不存在，已忽略。`);
        continue;
      }
      if (!picked.includes(hit)) picked.push(hit);
    }
    expressions = picked;
  }

  // 5) 可选资源：动作、物理、兜底图（缺失只告警）
  const motionGroups: LoadedMotionGroupRef[] = manifest.motionGroups.map((group) => ({ name: group.name, count: group.files.length }));
  if (!options.skipProbe) {
    for (const group of manifest.motionGroups) {
      for (const file of group.files) {
        const result = await probe(fetchImpl, resolveAssetUrl(baseUrl, file));
        if (!result.ok) warnings.push(`动作文件缺失：${file}（组 ${group.name}），播放该动作会失败，其余不受影响。`);
      }
    }
    if (physicsUrl) {
      const result = await probe(fetchImpl, physicsUrl);
      if (!result.ok) warnings.push(`物理文件缺失：${shortName(physicsUrl)}，模型会退化为无物理效果。`);
    }
    if (fallbackImageUrl) {
      const result = await probe(fetchImpl, fallbackImageUrl);
      if (!result.ok) warnings.push(`兜底图缺失：${shortName(fallbackImageUrl)}。`);
    }
  }

  // 6) 运行时与 Cubism Core
  assertCubismCore();
  const runtime = resolveRuntime(options.runtime);

  // 7) 真正加载
  const idleGroup = idleGroupFromDescriptor(descriptor);
  const modelOptions: Record<string, unknown> = {
    autoUpdate: false,
    // 0.5 起 autoInteract 拆成了 autoHitTest / autoFocus（传旧的会打印 deprecated 警告）。
    // 舞台自己驱动 focus 与指针交互，这两个自动行为都要关掉。
    autoHitTest: false,
    autoFocus: false,
    motionPreload: "NONE",
    ...(idleGroup ? { idleMotionGroup: idleGroup } : {}),
    ...options.modelOptions,
  };

  let model: Live2DModelLike;
  try {
    model = await runtime.Live2DModel.from(manifestUrl, modelOptions);
  } catch (error) {
    const reason = error instanceof Error ? error.message : String(error);
    throw new CharacterModelError("E_MODEL_LOAD_FAILED", `加载模型「${descriptor.name}」失败：${reason}`, {
      cause: error,
      detail: { manifestUrl, reason },
    });
  }

  const detectedIdleGroup = detectIdleGroup(model, descriptor);
  const declaredIdleGroup = idleGroupFromDescriptor(descriptor);
  if (declaredIdleGroup && !motionGroups.some((group) => group.name.toLowerCase() === declaredIdleGroup.toLowerCase())) {
    warnings.push(`descriptor 指定的待机组「${declaredIdleGroup}」不在清单的动作组里，舞台会使用程序化待机。`);
  }

  let disposed = false;
  return {
    descriptor,
    model,
    baseUrl,
    manifestUrl,
    attribution: buildAttribution(descriptor),
    idleGroup: detectedIdleGroup,
    expressions,
    motionGroups,
    fallbackImageUrl,
    warnings,
    get disposed(): boolean {
      return disposed;
    },
    dispose(): void {
      if (disposed) return;
      disposed = true;
      destroyModelOnce(model);
    },
  };
}

/** 从 URL 读取 descriptor 再加载模型（应用内最常用的入口）。 */
export async function loadCharacterModelFromUrl(
  descriptorUrl: string,
  options: LoadCharacterModelOptions = {},
): Promise<LoadedCharacterModel> {
  const fetchImpl =
    options.fetchImpl ?? (typeof globalThis.fetch === "function" ? globalThis.fetch.bind(globalThis) : undefined);
  if (!fetchImpl) {
    throw new CharacterModelError("E_DESCRIPTOR_FETCH", "当前环境没有 fetch，无法读取 descriptor。");
  }

  let response: Response;
  try {
    response = await fetchImpl(descriptorUrl, { cache: "no-cache" });
  } catch (error) {
    throw new CharacterModelError("E_DESCRIPTOR_FETCH", `读取 descriptor 失败：${descriptorUrl}`, {
      cause: error,
      detail: { descriptorUrl },
    });
  }
  if (!response.ok) {
    throw new CharacterModelError("E_DESCRIPTOR_FETCH", `descriptor 返回 HTTP ${response.status}：${descriptorUrl}`, {
      detail: { descriptorUrl, status: response.status },
    });
  }

  let json: unknown;
  try {
    json = await response.json();
  } catch (error) {
    throw new CharacterModelError("E_DESCRIPTOR_INVALID", `descriptor 不是合法 JSON：${descriptorUrl}`, {
      cause: error,
      detail: { descriptorUrl },
    });
  }

  return loadCharacterModel(json, { ...options, descriptorUrl });
}
