import type { SlotComponent, SlotName } from "./types";

/**
 * 一条静态声明：哪个插件往哪个槽位放什么。
 *
 * 借 `{ [K in SlotName]: ... }[SlotName]` 这个联合，`slot` 与 `load()` 的组件 props
 * 类型被绑在一起写错就编译不过。
 */
export type SlotContribution = {
  [K in SlotName]: {
    /** 提供这条内容的插件 id；该插件在人物上启用时才会注册。 */
    plugin: string;
    slot: K;
    /** 同一插件在同一槽位内唯一，缺省等于 plugin。 */
    id?: string;
    order?: number;
    load: () => Promise<{ default: SlotComponent<K> }>;
  };
}[SlotName];

/**
 * 官方插件的槽位声明表。
 *
 * 正式插件都应该是「自带界面内容、由宿主槽位渲染」的形态，而不是宿主源码里写死
 * 一个组件。立绘是第一个搬过来的：它属于 live2d 插件，不属于宿主。
 *
 * 第三方插件包不用这张表——它们按清单 `ui.slots` 走沙箱 iframe。
 */
export const PLUGIN_SLOT_CONTRIBUTIONS: readonly SlotContribution[] = [
  {
    plugin: "live2d",
    slot: "chat.stage",
    id: "stage",
    load: () => import("../live2d/slot"),
  },
  {
    plugin: "live2d",
    slot: "chat.background",
    id: "background",
    load: () => import("../live2d/slot"),
  },
];
