import { createContext, useContext, useMemo, useSyncExternalStore } from "react";
import type { ReactNode } from "react";
import {
  PLUGIN_SLOT_CONTRIBUTIONS,
  type SlotContribution,
} from "./contributions";
import { SlotRegistry, type SlotEntry, type SlotRegistration } from "./registry";
import type { SlotEnvironment, SlotName } from "./types";

const RegistryContext = createContext<SlotRegistry | null>(null);
const EnvironmentContext = createContext<SlotEnvironment | null>(null);

export type PluginSlotsProviderProps = SlotEnvironment & {
  /** 当前人物已启用的插件 id；没启用的插件不会往任何槽位里注册内容。 */
  enabled: readonly string[];
  /** 缺省用官方插件的声明表；测试可以传一张自己的表。 */
  contributions?: readonly SlotContribution[];
  children: ReactNode;
};

/**
 * 装配一个注册表：把已启用插件的声明逐条注册进去。
 *
 * 声明是静态的、注册是同步的，所以「这个槽位有没有内容」在首帧就能答出来，
 * 宿主的布局不需要等异步加载再决定要不要留这一栏，也就不会跳。
 */
export function createSlotRegistry(
  enabled: readonly string[],
  contributions: readonly SlotContribution[] = PLUGIN_SLOT_CONTRIBUTIONS,
): SlotRegistry {
  const registry = new SlotRegistry();
  const on = new Set(enabled);
  registry.inject("host", () => {
    for (const contribution of contributions) {
      if (!on.has(contribution.plugin)) continue;
      // 遍历会把泛型退化成名字联合；声明表自己保证了 slot 与组件 props 的对应。
      registry.register(
        contribution.slot,
        {
          owner: contribution.plugin,
          id: contribution.id,
          order: contribution.order,
          load: contribution.load,
        } as SlotRegistration<SlotName>,
      );
    }
  });
  return registry;
}

/**
 * 槽位宿主：给聊天页提供「当前是谁、什么主题、什么布局、哪些插件开着」。
 *
 * 注册表按 `enabled` 重建，所以一份内容的生命周期就等于「插件启用状态」，
 * 插件一停用，它的组件立刻就从这个槽位里消失。
 */
export function PluginSlotsProvider({
  characterId,
  theme,
  layout,
  enabled,
  contributions = PLUGIN_SLOT_CONTRIBUTIONS,
  children,
}: PluginSlotsProviderProps) {
  // 调用方每次传新数组也不该重建注册表，所以按排序后的内容做 key。
  const enabledKey = [...enabled].sort().join("\n");
  const registry = useMemo(
    () => createSlotRegistry(enabledKey ? enabledKey.split("\n") : [], contributions),
    [enabledKey, contributions],
  );
  const environment = useMemo<SlotEnvironment>(
    () => ({ characterId, theme, layout }),
    [characterId, theme, layout],
  );
  return (
    <RegistryContext.Provider value={registry}>
      <EnvironmentContext.Provider value={environment}>
        {children}
      </EnvironmentContext.Provider>
    </RegistryContext.Provider>
  );
}

export function useSlotRegistry(): SlotRegistry {
  const registry = useContext(RegistryContext);
  if (!registry)
    throw new Error("槽位只能在 <PluginSlotsProvider> 里使用");
  return registry;
}

export function useSlotEnvironment(): SlotEnvironment {
  const environment = useContext(EnvironmentContext);
  if (!environment)
    throw new Error("槽位只能在 <PluginSlotsProvider> 里使用");
  return environment;
}

/** 某个槽位当前注册了哪些内容。空槽位返回同一个冻结数组。 */
export function useSlotEntries(name: SlotName): readonly SlotEntry[] {
  const registry = useSlotRegistry();
  return useSyncExternalStore(
    registry.subscribe,
    () => registry.snapshot(name),
    () => registry.snapshot(name),
  );
}

/** 这个槽位有没有内容——宿主用它决定要不要留出那一栏。 */
export function useSlotFilled(name: SlotName): boolean {
  return useSlotEntries(name).length > 0;
}
