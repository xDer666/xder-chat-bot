import type { CharacterSlotProps } from "../slots/types";
import { CharacterPortrait } from "./Stage";

/**
 * 舞台态的底部出血比例：脚站到画面下沿之外 8% 高度，人物因此更大。
 *
 * 这个数以前由宿主（apps/web/src/character/layout.ts 的 STAGE_BOTTOM_BLEED_RATIO）传进
 * 组件，现在归插件自己：宿主只负责把槽位摆好，画多大、从哪切是立绘的呈现细节。
 */
const STAGE_BOTTOM_BLEED_RATIO = 0.08;

/** 水印态不允许出血：它平铺在消息区背后，出血会越过消息区边界压到相邻区域。 */
const BACKGROUND_BOTTOM_BLEED_RATIO = 0;

/**
 * live2d 插件在 `chat.stage` / `chat.background` 两个槽位里的内容。
 *
 * 注册表按 `load: () => import("../live2d/slot")` 取这里的默认导出，宿主渲染时把
 * CharacterSlotProps 传进来，槽位名与 `mode` 一一对应。
 *
 * 只有 `mode` 影响呈现：
 * - 模型由服务端的描述文件决定（一个人物只有一个当前模型），所以不看 `characterId`；
 * - 舞台底色与署名颜色走 CSS 主题变量，所以不看 `theme`；
 * - 出不出血、位置在哪由 CSS 按 `data-mode` 决定，宽窄两态共用同一套规则，所以不看 `layout`。
 * 这些字段先留着：等插件真的要因为环境变化（例如按人物换模型、按布局换构图）再消费，
 * 现在读它们只会让人误以为存在一套并不存在的分支。
 */
export default function Live2dSlot({ mode }: CharacterSlotProps) {
  return (
    <CharacterPortrait
      mode={mode}
      bottomBleedRatio={
        mode === "stage" ? STAGE_BOTTOM_BLEED_RATIO : BACKGROUND_BOTTOM_BLEED_RATIO
      }
    />
  );
}
