/**
 * 聊天页「立绘 + 聊天」双形态布局的共享尺寸常量。
 *
 * 这些数值只在这里定义一次，三处消费：
 * - App.tsx：判断走双栏还是单栏，并把尺寸写成 CSS 变量交给样式表；
 * - App.module.css：用这些变量拼出网格轨道（见 .workspace[data-layout="split"]）；
 * - CharacterStage / ChatPane：立绘底部出血、顶部渐隐。
 */

/** 双栏断点：视口宽度 ≥ 该值（px）时使用「左侧立绘舞台 + 右侧聊天面板」。 */
export const BREAKPOINT_PX = 960;

/**
 * 右侧聊天列宽度 = clamp(CHAT_COLUMN_MIN_PX, CHAT_COLUMN_RATIO 的视口宽, CHAT_COLUMN_MAX_PX)。
 * CHAT_COLUMN_MIN_PX 是硬下限（至少保住一屏手机宽度），立绘不允许把它压窄。
 */
export const CHAT_COLUMN_MIN_PX = 400;
export const CHAT_COLUMN_MAX_PX = 560;
export const CHAT_COLUMN_RATIO = 0.42;

/** 左侧立绘舞台的最小宽度；聊天列 + 舞台 + 分隔线放不下时降级成单栏背景态。 */
export const STAGE_MIN_WIDTH_PX = 440;

/** 舞台与聊天列之间那条分隔线的宽度（px）。 */
export const SPLIT_DIVIDER_PX = 1;

/** 立绘底部出血比例（相对舞台高度）：脚可以站到画面下沿之外，人物因此更大。 */
export const STAGE_BOTTOM_BLEED_RATIO = 0.08;

/** 0.42 → "42%"：避免 0.42 * 100 的浮点尾巴出现在 CSS 自定义属性里。 */
export function ratioToPercent(ratio: number): string {
  return `${Number((ratio * 100).toFixed(4))}%`;
}
