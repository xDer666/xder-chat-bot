import type { ComponentType } from "react";
import { PluginSlotFrame } from "../PluginSlotFrame";
import type { PluginDetailEntry } from "../types";
import type { SlotContribution } from "./contributions";
import type { CharacterSlotProps, SlotName } from "./types";

/**
 * 已知槽位名的运行时名字表。
 *
 * `SlotName` 是唯一的真相，但它编译成 JS 之后就没了；校验第三方清单里写的名字
 * 必须有一张运行时表。用 `Record<SlotName, true>` 声明：`SlotName` 加了成员而这里
 * 没补、或者这里写了不存在的名字，都直接编译不过，不会静默漏配一个槽位。
 */
const KNOWN_SLOTS: Record<SlotName, true> = {
  "chat.stage": true,
  "chat.background": true,
};

/**
 * 清单里写的名字是不是宿主认识的槽位。
 *
 * 用 `Object.hasOwn` 而不是 `in`：`in` 会认原型链上的 `toString`、`constructor`
 * 之类，第三方包写个同名字符串就能混过去。
 */
export function isSlotName(value: string): value is SlotName {
  return Object.hasOwn(KNOWN_SLOTS, value);
}

/** 第三方插件包排在官方原生内容（order 0）之后：官方先画，第三方叠在后面。 */
const PACKAGE_ORDER = 100;

/**
 * 清单 `ui.slots` 是没经过契约校验的外部 JSON：类型上写的是 `string[]`，
 * 运行时可能是任何东西（一个字符串、一个对象、null）。这里收窄成可遍历的未知
 * 数组，非数组一律当成没声明槽位。
 */
function declaredSlots(entry: PluginDetailEntry): readonly unknown[] {
  const raw: unknown = entry.ui?.slots;
  return Array.isArray(raw) ? raw : [];
}

/**
 * 为一份插件清单造一个槽位组件。
 *
 * 组件本身是宿主编译好的代码：插件包里没有任何 JS 进宿主 bundle，界面仍旧跑在
 * 沙箱 iframe 里。插件 id、名字、清单标题都是这里的闭包变量，和 props 一起交给
 * <PluginSlotFrame>；一个插件包声明几个槽位，就有几个互不相干的 Frame。
 */
function slotFrameComponent(
  entry: PluginDetailEntry,
): ComponentType<CharacterSlotProps> {
  const pluginId = entry.id;
  const pluginName = entry.name;
  const uiTitle = entry.ui?.title;
  return function PackageSlotFrame({
    characterId,
    theme,
    slot,
    mode,
  }: CharacterSlotProps) {
    return (
      <PluginSlotFrame
        characterId={characterId}
        pluginId={pluginId}
        pluginName={pluginName}
        slot={slot}
        mode={mode}
        theme={theme}
        uiTitle={uiTitle}
      />
    );
  };
}

/**
 * 把插件清单里声明的 `ui.slots` 变成槽位声明表。
 *
 * 只认正在运行（`state === "active"`）且真的声明了槽位的条目：停用的插件不该在
 * 聊天页留下空空的占位。槽位名不认识就跳过并留一条警告——第三方包写错一个名字
 * 不该让聊天页崩掉，这和 `PluginSlot` 的错误边界是同一个态度：装饰性内容失败就
 * 地降级，不牵连同屏的其他东西。
 */
export function packageContributions(
  entries: readonly PluginDetailEntry[],
): SlotContribution[] {
  const contributions: SlotContribution[] = [];
  for (const entry of entries) {
    if (entry.state !== "active") continue;
    // 没有 ui.entry 的 ui 块只声明槽位，没有自带页面：官方原生插件（live2d）就是这样，
    // 它的内容由 PLUGIN_SLOT_CONTRIBUTIONS 里的 React 组件提供。若不看 entry，会给它
    // 再叠一条 iframe，去拉一个不存在的页面，然后盖在立绘上。声明式包的 ui.entry 由
    // validateDeclarative 强制，所以这一条恰好把「只声明槽位」的原生包排除干净。
    if (!entry.ui?.entry) continue;
    const slots = declaredSlots(entry);
    if (slots.length === 0) continue;
    // 同一插件把同一个槽位写两遍只算一条：注册表里 (owner, id) 本来就只留一条。
    const seen = new Set<SlotName>();
    for (const raw of slots) {
      if (typeof raw !== "string" || !isSlotName(raw)) {
        console.warn(
          `[plugins] 插件「${entry.name}」声明了未知槽位 ${String(raw)}，已跳过`,
        );
        continue;
      }
      if (seen.has(raw)) continue;
      seen.add(raw);
      const Frame = slotFrameComponent(entry);
      // 遍历 `SlotContribution`（`{ [K in SlotName]: {...} }[SlotName]` 的联合）时，
      // 「slot 与组件 props 绑在一起」这层关系会被编译器退化成名字联合：raw 已经
      // 由 isSlotName 收窄、Frame 也确实收 CharacterSlotProps，运行时一定匹配，但
      // 编译器没法把名字联合和 props 类型重新对上，只能在这里断言一次
      // （slots/context.tsx 注册时是同样的取舍）。
      const contribution = {
        plugin: entry.id,
        slot: raw,
        order: PACKAGE_ORDER,
        load: async () => ({ default: Frame }),
      } as SlotContribution;
      contributions.push(contribution);
    }
  }
  return contributions;
}
