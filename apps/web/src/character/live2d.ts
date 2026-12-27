/**
 * 聊天页 Live2D 立绘的加载入口。
 *
 * 浏览器读不到 %LOCALAPPDATA%，模型文件由 Go 服务以只读路由映射出来：
 * - /api/v1/live2d/descriptor 返回当前模型的描述文件，服务端已把 rootPath 改写成
 *   同源的模型目录地址，所以前端不需要知道模型在本机哪里；
 * - /api/v1/live2d/runtime/<脚本名> 提供 Cubism Core 与 pixi/mulmotion 的本地副本。
 *   这三个文件是专有 / 第三方运行时代码，不进仓库，由使用者的数据目录提供。
 *
 * 运行时脚本是全局注入的，成功加载一次后整个页面共用；加载失败时清掉缓存，
 * 让下一次挂载时可以重试。
 */
import {
  DEFAULT_RUNTIME_SCRIPTS,
  describeError,
  formatLicense,
  loadRuntimeFromScripts,
  normalizeDescriptor,
  type Live2DRuntime,
  type RuntimeScriptUrls,
} from "@xder/live2d-stage";

const LIVE2D_API = "/api/v1/live2d";

/** 当前模型的描述文件。 */
export const DESCRIPTOR_URL = `${LIVE2D_API}/descriptor`;

/** 本地运行时脚本：优先于 CDN，离线也能起立绘。 */
const LOCAL_RUNTIME_SCRIPTS: Required<RuntimeScriptUrls> = {
  core: `${LIVE2D_API}/runtime/live2dcubismcore.min.js`,
  pixi: `${LIVE2D_API}/runtime/pixi.min.js`,
  live2d: `${LIVE2D_API}/runtime/cubism4.min.js`,
};

let runtimeTask: Promise<Live2DRuntime> | null = null;
let localRuntimeBroken = false;

/**
 * 取（或复用）Live2D 运行时：本地脚本优先，本地拿不到就回退 CDN。
 * 失败时抛出，聊天页保留场景背景。
 */
export function ensureStageRuntime(): Promise<Live2DRuntime> {
  if (!runtimeTask) {
    runtimeTask = loadRuntime().catch((error: unknown) => {
      runtimeTask = null;
      throw error;
    });
  }
  return runtimeTask;
}

async function loadRuntime(): Promise<Live2DRuntime> {
  if (!localRuntimeBroken) {
    try {
      return await loadRuntimeFromScripts(LOCAL_RUNTIME_SCRIPTS);
    } catch (error) {
      // 只记一次：之后直接用 CDN，避免每次挂载都发一轮注定失败的请求。
      localRuntimeBroken = true;
      console.warn(
        `[character] 本地 Live2D 运行时脚本不可用，回退 CDN：${describeError(error).message}`,
        `（本地路径 ${LIVE2D_API}/runtime/，文件应放在数据目录的 live2d/runtime/）`,
      );
    }
  }
  return loadRuntimeFromScripts(DEFAULT_RUNTIME_SCRIPTS);
}

/** 界面展示用的署名信息：全部来自描述文件，代码里不写死作者与模型名。 */
export interface CharacterCredit {
  id: string;
  name: string;
  /** 完整作者署名，例如「原画及拆分：神宫凉子 · Live2D 建模：霓虹猫_NeonNeko」。 */
  author: string;
  source: string;
  sourceUrl: string | undefined;
  licenseText: string;
  attributionNote: string | undefined;
  /** false = 作者禁止再分发，界面必须显示署名。 */
  redistributable: boolean;
}

/**
 * 「原画及拆分：神宫凉子 · Live2D 建模：霓虹猫_NeonNeko」→「© 神宫凉子 / 霓虹猫_NeonNeko」。
 *
 * 只从 author 字段派生（不写死名字）：按「·」分段，每段去掉“职责：”前缀，剩下的就是署名主体。
 * 任一段没有冒号时整段保留，字段本身为空时返回空串（由调用方决定不显示）。
 */
export function compactCredit(author: string): string {
  const names = author
    .split("·")
    .map((part) => part.trim())
    .map((part) => part.replace(/^[^：:]*[：:]/, "").trim() || part)
    .filter((part) => part.length > 0);
  if (names.length === 0) return "";
  return `© ${names.join(" / ")}`;
}

/**
 * 读取当前模型的署名信息。读不到（没有描述文件 / 不是合法 JSON / 字段不合契约）时返回 null，
 * 由调用方隐藏署名块，不抛错、不打断设置页。
 */
export async function fetchCharacterCredit(): Promise<CharacterCredit | null> {
  if (typeof globalThis.fetch !== "function") return null;
  try {
    const response = await fetch(DESCRIPTOR_URL, { cache: "no-store" });
    if (!response.ok) return null;
    const { descriptor } = normalizeDescriptor(await response.json(), "local");
    return {
      id: descriptor.id,
      name: descriptor.name,
      author: descriptor.attribution.author,
      source: descriptor.attribution.source,
      sourceUrl: descriptor.attribution.url,
      licenseText: formatLicense(descriptor.license),
      attributionNote: descriptor.attribution.note,
      redistributable: descriptor.redistributable,
    };
  } catch {
    return null;
  }
}

/* ---------------- 模型库：列出 / 上传 / 切换 / 打开目录 ---------------- */

export interface Live2DModelEntry {
  id: string;
  name: string;
  manifest?: string;
  current: boolean;
  files: number;
  bytes: number;
}

export interface Live2DModelList {
  /** 服务端的模型目录，用于界面直接告诉使用者文件放在哪里。 */
  directory: string;
  current: string;
  models: Live2DModelEntry[];
}

async function readModelList(response: Response): Promise<Live2DModelList> {
  const payload = (await response.json().catch(() => null)) as
    | { error?: string }
    | null;
  if (!response.ok) {
    throw new Error(payload?.error || `请求失败（${response.status}）`);
  }
  return payload as Live2DModelList;
}

/** 列出本机已安装的模型。 */
export function fetchLive2DModels(signal?: AbortSignal) {
  return fetch(`${LIVE2D_API}/models`, { cache: "no-store", signal }).then(readModelList);
}

/**
 * 上传模型。整包 zip 能保留子目录（贴图、动作通常在子文件夹里），
 * 所以这是推荐路径；零散文件走平铺，适合只有一层文件的模型。
 */
export function uploadLive2DModel(files: readonly File[], name?: string) {
  const body = new FormData();
  for (const file of files) body.append("files", file, file.name);
  if (name?.trim()) body.append("name", name.trim());
  return fetch(`${LIVE2D_API}/models`, { method: "POST", body }).then(readModelList);
}

/** 切换当前立绘。传空串表示回到「按目录自动选择」。 */
export function selectLive2DModel(id: string) {
  return fetch(`${LIVE2D_API}/models/current`, {
    method: "POST",
    headers: { "content-type": "application/json" },
    body: JSON.stringify({ id }),
  }).then(readModelList);
}

/** 在运行服务的这台机器上打开模型目录，返回打开的真实路径。 */
export async function openLive2DFolder(): Promise<string> {
  const response = await fetch(`${LIVE2D_API}/open-folder`, { method: "POST" });
  const payload = (await response.json().catch(() => null)) as
    | { directory?: string; error?: string }
    | null;
  if (!response.ok) {
    throw new Error(payload?.error || `打开模型目录失败（${response.status}）`);
  }
  return payload?.directory ?? "";
}
