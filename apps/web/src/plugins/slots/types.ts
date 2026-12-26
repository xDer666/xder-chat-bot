import type { ComponentType } from "react";

/**
 * 宿主预留的命名槽位。前缀表示归属：`chat.*` 都在聊天页。
 *
 * 新增一个槽位只要两步：在这里加一个名字；在宿主对应位置渲染一次
 * `<PluginSlot name="..." />`。插件侧不用改任何代码就能注册进来。
 *
 * 第三方插件包不走这里：它们按清单 `ui.slots` 渲染沙箱 iframe（见 PluginUiFrame）。
 */
export type SlotName = "chat.stage" | "chat.background";

/**
 * 槽位交给插件组件的环境信息。
 *
 * 宿主只给环境（我是谁、什么主题、什么布局），不给业务状态——聊天内容、草稿、
 * 会话 id 一概不传。插件要更多数据就用自己的接口去取，别让槽位变成隐式协议。
 */
export type SlotEnvironment = {
  /** 当前人物卡 id。 */
  characterId: string;
  /** 已解析的主题，永远是具体值，不会是 auto。 */
  theme: "light" | "dark";
  /** 宽屏双列 `split` / 窄屏单列 `stacked`。 */
  layout: "split" | "stacked";
};

/**
 * 立绘类槽位的 props：`chat.stage`（宽屏左栏）与 `chat.background`（窄屏水印）
 * 拿到的是同一份，靠 `mode` 区分呈现方式。
 *
 * 尺寸、构图、出血这些呈现细节由插件自己决定，宿主不再传。
 */
export type CharacterSlotProps = SlotEnvironment & {
  slot: SlotName;
  mode: "stage" | "background";
};

/** 槽位名 → 该槽位交给插件组件的 props。加新槽位时在这里补一行。 */
export type SlotPropsMap = {
  "chat.stage": CharacterSlotProps;
  "chat.background": CharacterSlotProps;
};

/** 注册到某个槽位的组件类型。 */
export type SlotComponent<K extends SlotName> = ComponentType<SlotPropsMap[K]>;
