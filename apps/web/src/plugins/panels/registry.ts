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

/** 纯界面插件只接收人物标识，不能把它们写进后端目录缓存。 */
export type WebPanel = {
  id: `web:${string}`;
  name: string;
  state: "local";
  Panel: ComponentType<{ characterId: string }>;
};

export const WEB_PANELS: readonly WebPanel[] = [
  {
    id: "web:scene-cards",
    name: "双人场景笺",
    state: "local",
    Panel: lazy(() => import("./SceneCardsPanel")),
  },
  {
    id: "web:fish-room",
    name: "海边小屋",
    state: "local",
    Panel: lazy(() => import("./fish-room/FishRoomPanel")),
  },
];

/** 只在同名官方包已经接管该能力时隐藏本地入口。 */
export function browserPanels(entries: PluginEntry[]): (PluginEntry | WebPanel)[] {
  if (!entries.length) return [];
  const local = WEB_PANELS.filter(
    (panel) => !entries.some((entry) => entry.official && panel.id === `web:${entry.id}`),
  );
  return [...entries, ...local];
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
  // 插件自行选择原创立绘或用户本机的 Live2D 描述与许可。
  live2d: lazyPanel({
    name: "角色立绘",
    exportName: "PortraitSettings",
    load: () => import("../live2d/PortraitSettings"),
  }),
  ...Object.fromEntries(
    WEB_PANELS.map(({ id, Panel }) => [id.slice("web:".length), Panel]),
  ),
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
      "这个插件的设置暂时无法打开，请刷新页面重试；仍可在「更多」查看日志和数据。"
    );
  }
}
