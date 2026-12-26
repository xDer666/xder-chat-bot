import { CharacterModelError } from "./errors.js";
import type { Live2DRuntime } from "./types.js";

/** Cubism Core 官方地址。仓库不保存这份文件，只能由使用者自行下载或引用。 */
export const CUBISM_CORE_URL = "https://cubism.live2d.com/sdk-web/cubismcore/live2dcubismcore.min.js";

export interface RuntimeScriptUrls {
  /** Cubism Core（必须先于 live2d 脚本加载）。 */
  core?: string;
  /** pixi.js v7 UMD 构建（v7 的 UMD 在 dist/ 根目录，没有 browser/ 子目录）。 */
  pixi?: string;
  /** pixi-live2d-display 的 cubism4 UMD 构建（用 sekai-world 的 mulmotion 分支，理由见下面 DEFAULT_RUNTIME_SCRIPTS）。 */
  live2d?: string;
}

/** 默认走官方 CDN；demo 里可以换成自托管的本地副本。 */
export const DEFAULT_RUNTIME_SCRIPTS: Required<RuntimeScriptUrls> = {
  core: CUBISM_CORE_URL,
  pixi: "https://cdn.jsdelivr.net/npm/pixi.js@7.4.3/dist/pixi.min.js",
  // 为什么要用 sekai-world 的 mulmotion 分支：官方 pixi-live2d-display 0.4.0 把单张 render texture 的
  // 裁剪遮罩上限固定在 36（ClippingMaskMaxCountOnDefault），大肥鱼这类需要 49 个上下文的模型会静默失败——
  // 超出上限的上下文里有一个正片叠底 drawable 会采到黑色，表现为两眼之间的黑方块（鼻子缺陷）。
  // mulmotion 0.5.1 把上限提到 999，49 个上下文全部布局成功，缺陷消失；实测全图仅 0.08% 像素与 0.4.0 基线不同，
  // 且差异全部落在鼻周脸部（其余 99.92% 逐像素一致）。
  live2d: "https://cdn.jsdelivr.net/npm/@sekai-world/pixi-live2d-display-mulmotion@0.5.1/dist/cubism4.min.js",
};

interface PixiGlobalLike {
  Application?: unknown;
  live2d?: { Live2DModel?: unknown };
}

function readPixiGlobal(): PixiGlobalLike | undefined {
  const value = (globalThis as { PIXI?: unknown }).PIXI;
  return typeof value === "object" && value !== null ? (value as PixiGlobalLike) : undefined;
}

/** Cubism Core 是否已加载。 */
export function hasCubismCore(): boolean {
  return typeof (globalThis as { Live2DCubismCore?: unknown }).Live2DCubismCore !== "undefined";
}

/** Cubism Core 未加载时抛出带官方地址的中文错误。 */
export function assertCubismCore(): void {
  if (hasCubismCore()) return;
  throw new CharacterModelError(
    "E_CUBISM_CORE_MISSING",
    "未检测到 Live2D Cubism Core（window.Live2DCubismCore 未定义），模型无法解码 moc3。",
    { detail: { expectedGlobal: "Live2DCubismCore", coreUrl: CUBISM_CORE_URL } },
  );
}

/**
 * 取运行时：显式传入优先，否则从 window.PIXI 上取（UMD 全局）。
 * 这样同一套代码既能被打包器引用，也能被 CDN script 标签直接驱动。
 */
export function resolveRuntime(explicit?: Live2DRuntime): Live2DRuntime {
  if (explicit) return explicit;
  const pixi = readPixiGlobal();
  const Live2DModel = pixi?.live2d?.Live2DModel;
  if (!pixi || typeof pixi.Application !== "function" || typeof Live2DModel !== "function") {
    throw new CharacterModelError(
      "E_RUNTIME_MISSING",
      "未找到 pixi.js 或 pixi-live2d-display（需要 window.PIXI 与 window.PIXI.live2d.Live2DModel）。",
      { detail: { hasPixi: Boolean(pixi), hasLive2DModel: typeof Live2DModel === "function" } },
    );
  }
  return {
    PIXI: pixi as unknown as Live2DRuntime["PIXI"],
    Live2DModel: Live2DModel as unknown as Live2DRuntime["Live2DModel"],
  };
}

const pendingScripts = new Map<string, Promise<void>>();

function injectScript(url: string, label: string): Promise<void> {
  if (typeof document === "undefined") {
    return Promise.reject(
      new CharacterModelError("E_RUNTIME_MISSING", `无法注入 ${label} 脚本：当前环境没有 document。`, {
        hint: "loadRuntimeFromScripts 只能在浏览器里使用；其他环境请直接传入 runtime。",
      }),
    );
  }
  const cached = pendingScripts.get(url);
  if (cached) return cached;

  const task = new Promise<void>((resolve, reject) => {
    const script = document.createElement("script");
    script.src = url;
    script.async = false;
    script.dataset.xderLive2dRuntime = label;
    script.addEventListener("load", () => resolve(), { once: true });
    script.addEventListener(
      "error",
      () =>
        reject(
          new CharacterModelError("E_RUNTIME_MISSING", `加载 ${label} 脚本失败：${url}`, {
            hint: "检查网络或改用自托管副本（demo 支持 ?pixi=&live2d=&core= 覆盖脚本地址）。",
            detail: { url, label },
          }),
        ),
      { once: true },
    );
    document.head.append(script);
  });

  pendingScripts.set(url, task);
  task.catch(() => pendingScripts.delete(url));
  return task;
}

/**
 * 按正确顺序（Cubism Core → pixi.js → pixi-live2d-display）注入脚本并返回运行时。
 * 重复调用会复用已注入的脚本。
 */
export async function loadRuntimeFromScripts(urls: RuntimeScriptUrls = {}): Promise<Live2DRuntime> {
  const core = urls.core ?? DEFAULT_RUNTIME_SCRIPTS.core;
  const pixi = urls.pixi ?? DEFAULT_RUNTIME_SCRIPTS.pixi;
  const live2d = urls.live2d ?? DEFAULT_RUNTIME_SCRIPTS.live2d;

  // 1) Cubism Core 必须在 pixi-live2d-display 之前就位，否则 cubism4 构建会在加载时直接抛错。
  if (!hasCubismCore()) {
    await injectScript(core, "cubism-core");
    assertCubismCore();
  }

  // 2) pixi.js（提供 PIXI 全局，UMD 版本）。
  if (readPixiGlobal()?.Application === undefined) {
    await injectScript(pixi, "pixi");
  }

  // 3) pixi-live2d-display 的 cubism4 构建，注册 window.PIXI.live2d。
  if (readPixiGlobal()?.live2d?.Live2DModel === undefined) {
    await injectScript(live2d, "pixi-live2d-display");
  }

  return resolveRuntime();
}
