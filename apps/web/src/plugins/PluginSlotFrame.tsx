import { PluginUiFrame } from "./PluginUiFrame";
import styles from "./PluginSlotFrame.module.css";
import type { SlotName } from "./slots/types";

export type PluginSlotFrameProps = {
  /** 当前人物卡 id：插件界面的地址和握手内容都按它拼。 */
  characterId: string;
  pluginId: string;
  /** 插件显示名，握手和 iframe 的可访问名用。 */
  pluginName: string;
  /** 渲染到哪个命名槽位；原样透传进 `xder:init` 的 slot 字段。 */
  slot: SlotName;
  /** 这个槽位的用途：主舞台还是背景装饰。 */
  mode: "stage" | "background";
  /** 已解析的主题，永远是具体值，不会是 auto。 */
  theme: "light" | "dark";
  /** 清单里的界面标题，用作 iframe 的可访问名。 */
  uiTitle?: string;
};

/**
 * 把第三方插件包自带的静态界面铺进一个命名槽位。
 *
 * 握手、`xder:ready` 超时退场、主题下发、`xder:dispose`、失败重试、只认自己
 * contentWindow 的消息——这些全部复用 <PluginUiFrame>（槽位名走 slot 透传），
 * 这里只换呈现：去掉详情页那张卡片的外框留白和底部沙箱说明，让界面铺满父容器。
 * 两套 iframe 逻辑不该在这里再长出一份。
 *
 * 槽位是装饰层：整块 `aria-hidden` + `pointer-events: none`，再加 `inert` 让 Tab
 * 也走不进沙箱。背景水印、立绘这类内容不该抢焦点，更不该挡住聊天页的点击。
 * 真要出现需要交互的槽位（可点的小挂件、鼠标跟随），应当按槽位逐个放开，
 * 而不是在这里默认打开。
 */
export function PluginSlotFrame({
  characterId,
  pluginId,
  pluginName,
  slot,
  mode,
  theme,
  uiTitle,
}: PluginSlotFrameProps) {
  // 装饰层的三件事分开写：读屏跳过（aria-hidden）、不可聚焦（inert）、指针穿透
  // （样式表里的 pointer-events）。三件一起才拦得住键盘 Tab 走进沙箱里的界面。
  // data-slot / data-mode 留给样式和排查：同一份 iframe 在两种语义下可以长得不同。
  return (
    <div
      className={styles.root}
      aria-hidden="true"
      inert
      data-slot={slot}
      data-mode={mode}
    >
      <PluginUiFrame
        characterId={characterId}
        pluginId={pluginId}
        pluginName={pluginName}
        uiTitle={uiTitle}
        theme={theme}
        slot={slot}
        chrome="fill"
      />
    </div>
  );
}
