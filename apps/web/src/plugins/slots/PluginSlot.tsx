import { Component, Suspense, useMemo } from "react";
import type { ComponentType, ErrorInfo, ReactNode } from "react";
import { useSlotEntries, useSlotEnvironment } from "./context";
import type { CharacterSlotProps, SlotName } from "./types";

export type PluginSlotProps = {
  /** 渲染哪个槽位。 */
  name: SlotName;
  /**
   * 槽位为空时显示什么。默认什么都不渲染——外壳自己保证这一块本来就留好了位置，
   * 不靠这里的兜底去撑开版面。
   */
  empty?: ReactNode;
  /** 某一份内容加载或渲染失败时显示什么。默认只留一条日志，不占版面。 */
  failed?: ReactNode;
};

/**
 * 把一个命名槽位渲染出来。
 *
 * 同一个槽位里的多份内容按 `order` 排列，各自套一层错误边界与 Suspense：某一份
 * 加载失败只让那一份消失，槽位里的其他内容和整个外壳照常可用（第 7.4 节的约定）。
 */
export function PluginSlot({ name, empty = null, failed = null }: PluginSlotProps) {
  const entries = useSlotEntries(name);
  const environment = useSlotEnvironment();
  const props = useMemo<CharacterSlotProps>(
    () => ({
      ...environment,
      slot: name,
      mode: name === "chat.stage" ? "stage" : "background",
    }),
    [environment, name],
  );
  if (entries.length === 0) return <>{empty}</>;
  return (
    <>
      {entries.map((entry) => {
        const Entry = entry.Component as ComponentType<CharacterSlotProps>;
        return (
          <SlotBoundary
            key={`${entry.owner}:${entry.id}`}
            slot={name}
            owner={entry.owner}
            fallback={failed}
          >
            <Suspense fallback={null}>
              <Entry {...props} />
            </Suspense>
          </SlotBoundary>
        );
      })}
    </>
  );
}

type SlotBoundaryProps = {
  slot: SlotName;
  owner: string;
  fallback: ReactNode;
  children?: ReactNode;
};

/**
 * 槽位内容的错误边界。装饰性内容失败不该把聊天页一起带走，所以这里既不抛也不
 * 报错给用户，只在控制台留一条能对上插件 id 的记录。
 */
class SlotBoundary extends Component<SlotBoundaryProps, { failed: boolean }> {
  state = { failed: false };

  static getDerivedStateFromError() {
    return { failed: true };
  }

  componentDidCatch(error: unknown, info: ErrorInfo) {
    const { slot, owner } = this.props;
    console.warn(
      `[plugins] 插件「${owner}」在槽位 ${slot} 里的内容渲染失败，已单独降级`,
      error,
      info.componentStack,
    );
  }

  render() {
    return this.state.failed ? this.props.fallback : this.props.children;
  }
}
