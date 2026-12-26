import type { PluginEntry } from "@xder/contracts";
import { Component, lazy } from "react";
import type { ComponentType, ErrorInfo, ReactNode } from "react";

/** Props every plugin-owned settings panel receives from the detail page. */
export type PluginPanelProps = {
  characterId: string;
  entry: PluginEntry;
};

type PanelModule = Record<string, unknown>;

function asPanelModule(raw: unknown): PanelModule {
  return typeof raw === "object" && raw !== null ? (raw as PanelModule) : {};
}

/**
 * Panels are written by the plugin they belong to, so the registry accepts a
 * default export, the conventional named export, or any `<Name>Panel`
 * component the module exports. Returning null lets the caller show a
 * fallback instead of crashing the detail page.
 */
function resolvePanel(
  module: PanelModule,
  exportName: string,
): ComponentType<PluginPanelProps> | null {
  const declared = module.default ?? module[exportName];
  if (typeof declared === "function")
    return declared as ComponentType<PluginPanelProps>;
  for (const [name, value] of Object.entries(module)) {
    if (typeof value === "function" && name.endsWith("Panel"))
      return value as ComponentType<PluginPanelProps>;
  }
  return null;
}

/**
 * A panel is fetched the first time its tab is opened. A rejected import stays
 * rejected for the session, so the error is left to PluginPanelBoundary, which
 * can show Chinese guidance and the shared overview in the same tab.
 */
function lazyPanel({
  name,
  exportName,
  load,
}: {
  name: string;
  exportName: string;
  load: () => Promise<unknown>;
}) {
  return lazy(async () => {
    const panel = resolvePanel(asPanelModule(await load()), exportName);
    if (!panel)
      throw new Error(
        `插件「${name}」的面板模块没有导出组件（期望 default 或 ${exportName}）`,
      );
    return { default: panel };
  });
}

/**
 * Plugin id -> the panel that owns its detail page. A registered panel becomes
 * the first tab (`设置`); any plugin missing here keeps the shared template.
 */
export const PLUGIN_PANELS: Record<string, ComponentType<PluginPanelProps>> = {
  voice: lazyPanel({
    name: "语音",
    exportName: "VoicePanel",
    load: () => import("./VoicePanel"),
  }),
  terminal: lazyPanel({
    name: "宿主状态与时间",
    exportName: "HostPanel",
    load: () => import("./HostPanel"),
  }),
  proactive: lazyPanel({
    name: "主动生活",
    exportName: "ProactivePanel",
    load: () => import("./ProactivePanel"),
  }),
  "iterative-persona": lazyPanel({
    name: "迭代人格",
    exportName: "PersonaPanel",
    load: () => import("./PersonaPanel"),
  }),
  "core-chat": lazyPanel({
    name: "基础对话",
    exportName: "CoreChatPanel",
    load: () => import("./CoreChatPanel"),
  }),
  // 角色立绘（live2d）：模型署名与渲染方式都是它自己的资产，所以「角色形象」那块挂在
  // 这个面板下，而不是 core-chat 名下——一个设置只能有一个家。
  live2d: lazyPanel({
    name: "角色立绘",
    exportName: "Live2dPanel",
    load: () => import("./Live2dPanel"),
  }),
};

type PluginPanelBoundaryProps = {
  children?: ReactNode;
  /**
   * What to show once the panel fails. The plugin center passes its own notice
   * plus the shared overview; the built-in default is a bare reminder so this
   * registry stays free of host styling.
   */
  fallback?: ReactNode;
};

/**
 * Keeps one broken panel inside its own tab: a rejected lazy import or a render
 * error shows the fallback instead of taking down the whole plugin center.
 * Remount it (pass a key) when the selected plugin changes.
 */
export class PluginPanelBoundary extends Component<
  PluginPanelBoundaryProps,
  { failed: boolean }
> {
  state = { failed: false };

  static getDerivedStateFromError() {
    return { failed: true };
  }

  componentDidCatch(error: unknown, info: ErrorInfo) {
    console.error("[plugins] 插件面板加载失败", error, info.componentStack);
  }

  render() {
    if (!this.state.failed) return this.props.children;
    return (
      this.props.fallback ??
      "这个插件的自定义面板没有加载成功，请刷新页面后重试；「配置」「日志」「数据」页签仍然可用。"
    );
  }
}
