import { lazy as reactLazy } from "react";
import type { ComponentType, LazyExoticComponent } from "react";
import type { SlotName, SlotPropsMap } from "./types";

/**
 * 一个槽位内容的加载器。返回 `{ default: 组件 }`（配合动态 import）或组件本身。
 * 只有内容真正要上屏时才会被调用，所以插件没启用就一行代码都不会下载。
 */
export type SlotLoader<K extends SlotName> = () => Promise<
  ComponentType<SlotPropsMap[K]> | { default: ComponentType<SlotPropsMap[K]> }
>;

/** 组件对外一律按 Record 处理：具体 props 类型由槽位在渲染处收窄。 */
type AnySlotComponent = ComponentType<Record<string, unknown>>;

/** 一个槽位里的一条内容。 */
export type SlotEntry = {
  /** 注册者，通常是插件 id。用于排序、日志和失败提示。 */
  owner: string;
  /** 同一注册者在同一槽位内唯一；用同一个 id 再注册一次会替换掉旧的。 */
  id: string;
  /** 排序，小的在前；相同则保持注册顺序。 */
  order: number;
  /** 已包成 React.lazy 的组件。 */
  Component: LazyExoticComponent<AnySlotComponent>;
};

/** 一次注册的参数。 */
export type SlotRegistration<K extends SlotName> = {
  /** 缺省时取 `inject()` 的 owner。 */
  owner?: string;
  /** 缺省等于 owner，即一个插件在一个槽位里只放一个组件。 */
  id?: string;
  order?: number;
  load: SlotLoader<K>;
};

/** 空槽位共用一个冻结数组：`useSyncExternalStore` 要求快照引用稳定。 */
const NO_ENTRIES: readonly SlotEntry[] = Object.freeze([]);

/**
 * 命名槽位注册表。与 DSH 的 `ctx.slots` 同构：
 *
 * - `inject(owner, body)` 声明一个注入范围，`body` 里注册的东西一起释放；
 * - `register(slot, { load })` 往槽位里放一条懒加载内容。
 *
 * 注册表本身不认识 React 的生命周期，宿主用 `useSlotInjection` 把它接到 effect 上。
 */
export class SlotRegistry {
  private readonly entries = new Map<SlotName, readonly SlotEntry[]>();
  private readonly listeners = new Set<() => void>();
  private activeOwner: string | null = null;
  private readonly collectors: Array<(dispose: () => void) => void> = [];

  /** 订阅槽位变化，供 `useSyncExternalStore` 使用。 */
  subscribe = (listener: () => void): (() => void) => {
    this.listeners.add(listener);
    return () => {
      this.listeners.delete(listener);
    };
  };

  /** 只在该槽位内容变化时换新数组，其余时候返回同一个引用。 */
  snapshot = (slot: SlotName): readonly SlotEntry[] =>
    this.entries.get(slot) ?? NO_ENTRIES;

  /**
   * 声明一个注册者的注入范围：`body` 里注册的内容都归 `owner`，返回的函数一次性
   * 撤销它们（按注册的逆序）。对应 DSH 的 `ctx.slots.inject`。
   */
  inject(owner: string, body: () => void): () => void {
    const outerOwner = this.activeOwner;
    const disposers: Array<() => void> = [];
    this.activeOwner = owner;
    this.collectors.push((dispose) => disposers.push(dispose));
    try {
      body();
    } finally {
      this.collectors.pop();
      this.activeOwner = outerOwner;
    }
    return () => {
      for (const dispose of disposers.reverse()) dispose();
    };
  }

  /** 往槽位里注册一条内容，返回撤销函数。对应 DSH 的 `ctx.slots.register`。 */
  register<K extends SlotName>(
    slot: K,
    registration: SlotRegistration<K>,
  ): () => void {
    const owner = registration.owner ?? this.activeOwner;
    if (!owner)
      throw new Error(
        `注册槽位 ${slot} 时必须指定 owner，或先调用 inject(owner, ...)`,
      );
    const id = registration.id ?? owner;
    const Component = reactLazy(async () => {
      const loaded = await registration.load();
      const resolved =
        typeof loaded === "function" ? loaded : loaded.default;
      if (typeof resolved !== "function")
        throw new Error(
          `插件「${owner}」注册到槽位 ${slot} 的内容不是 React 组件`,
        );
      return { default: resolved as AnySlotComponent };
    });
    const entry: SlotEntry = {
      owner,
      id,
      order: registration.order ?? 0,
      Component,
    };
    this.write(slot, (current) =>
      [
        ...current.filter((item) => !isSame(item, owner, id)),
        entry,
      ].sort(compareEntries),
    );
    const dispose = () => {
      this.write(slot, (current) =>
        current.filter((item) => !isSame(item, owner, id)),
      );
    };
    this.collectors[this.collectors.length - 1]?.(dispose);
    return dispose;
  }

  private write(
    slot: SlotName,
    next: (current: readonly SlotEntry[]) => readonly SlotEntry[],
  ) {
    const current = this.snapshot(slot);
    const updated = next(current);
    if (updated.length === 0) this.entries.delete(slot);
    else this.entries.set(slot, updated);
    for (const listener of [...this.listeners]) listener();
  }
}

function isSame(entry: SlotEntry, owner: string, id: string) {
  return entry.owner === owner && entry.id === id;
}

/** 按 order 升序；同 order 保持注册顺序（现代引擎的 sort 是稳定的）。 */
function compareEntries(a: SlotEntry, b: SlotEntry) {
  return a.order - b.order;
}
