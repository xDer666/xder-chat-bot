/**
 * 桌面宿主窗口状态机：纯计算，不引用任何 Electron API。
 *
 * 口径（2026-12-27 用户决定）：桌面程序是默认形态，启动后端并显示自身前端；
 * 前台窗口按手机宽度给，前端直接用手机布局，双端 UI 保持一致；
 * 检测到非前台后再缩成右下角的立绘形态。
 */

export type WindowMode = "foreground" | "companion";

export interface Rect {
  readonly x: number;
  readonly y: number;
  readonly width: number;
  readonly height: number;
}

/** 前台默认尺寸：手机宽度，前端因此走手机布局。 */
export const FOREGROUND_DEFAULT_SIZE = { width: 420, height: 880 } as const;
/** 前台可缩到的最小尺寸。 */
export const FOREGROUND_MIN_SIZE = { width: 360, height: 560 } as const;
/** 立绘形态（companion）的窗口尺寸，只承载立绘与少量控件。 */
export const COMPANION_SIZE = { width: 320, height: 460 } as const;
/** 立绘形态可缩到的最小尺寸，用来替换前台的最小尺寸下限。 */
export const COMPANION_MIN_SIZE = { width: 240, height: 300 } as const;
/** 立绘形态贴右下角时保留的边距。 */
export const COMPANION_MARGIN = 16;
/** 失焦后进入立绘形态的防抖窗口（方案要求 800–1200ms）。 */
export const MORPH_DELAY_MS = 900;

function clamp(value: number, min: number, max: number): number {
  if (max < min) return max;
  return Math.min(Math.max(value, min), max);
}

/** 前台窗口：手机尺寸，在 workArea 里居中；workArea 更小时按 workArea 缩。 */
export function defaultForegroundBounds(workArea: Rect): Rect {
  const width = clamp(FOREGROUND_DEFAULT_SIZE.width, 1, workArea.width);
  const height = clamp(FOREGROUND_DEFAULT_SIZE.height, 1, workArea.height);
  return {
    x: workArea.x + Math.floor((workArea.width - width) / 2),
    y: workArea.y + Math.floor((workArea.height - height) / 2),
    width,
    height,
  };
}

/**
 * 立绘形态的位置：当前显示器 workArea 的右下角，保留 COMPANION_MARGIN。
 * workArea 比基准尺寸还小时，先缩到 workArea 尺寸并把边距压到四分之一以内。
 */
export function companionBounds(workArea: Rect): Rect {
  const width = Math.max(1, Math.min(COMPANION_SIZE.width, workArea.width));
  const height = Math.max(1, Math.min(COMPANION_SIZE.height, workArea.height));
  const marginLimit = Math.floor(Math.min(workArea.width, workArea.height) / 4);
  const margin = clamp(COMPANION_MARGIN, 0, marginLimit);
  return {
    x: workArea.x + workArea.width - width - margin,
    y: workArea.y + workArea.height - height - margin,
    width,
    height,
  };
}

/** 记忆的 bounds 是否还有足够一块留在 workArea 内（显示器被拔掉的场景）。 */
function keepsEnoughVisibility(saved: Rect, workArea: Rect): boolean {
  const overlapX = Math.min(saved.x + saved.width, workArea.x + workArea.width) - Math.max(saved.x, workArea.x);
  const overlapY = Math.min(saved.y + saved.height, workArea.y + workArea.height) - Math.max(saved.y, workArea.y);
  return overlapX >= 120 && overlapY >= 80;
}

/**
 * 回到前台时的 bounds：优先用记忆值，但把它拉回当前 workArea；
 * 记忆值不可用时退回手机尺寸居中，避免窗口回到看不见的地方。
 */
export function restoreForegroundBounds(saved: Rect | null, workArea: Rect): Rect {
  if (!saved) return defaultForegroundBounds(workArea);
  if (saved.width < FOREGROUND_MIN_SIZE.width || saved.height < FOREGROUND_MIN_SIZE.height) {
    return defaultForegroundBounds(workArea);
  }
  if (!keepsEnoughVisibility(saved, workArea)) return defaultForegroundBounds(workArea);
  const width = Math.min(saved.width, workArea.width);
  const height = Math.min(saved.height, workArea.height);
  return {
    x: clamp(saved.x, workArea.x, workArea.x + workArea.width - width),
    y: clamp(saved.y, workArea.y, workArea.y + workArea.height - height),
    width,
    height,
  };
}

/** 自动变形是否该发生：只在 foreground、启用自动陪伴、未暂停且窗口可见时生效。 */
export function shouldEnterCompanion(input: {
  readonly mode: WindowMode;
  readonly autoCompanion: boolean;
  readonly paused: boolean;
  readonly visible: boolean;
}): boolean {
  return input.mode === "foreground" && input.autoCompanion && !input.paused && input.visible;
}
