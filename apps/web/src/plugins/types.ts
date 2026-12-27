import type { Message, PluginEntry } from "@xder/contracts";
import type { ReactNode } from "react";

export type ExtensionIcon =
  "mic" | "phone" | "settings" | "message" | "history" | "home";

export interface ComposerAction {
  id: string;
  label: string;
  icon: ExtensionIcon;
  disabled?: boolean;
  onSelect: () => void;
}

export interface MenuExtensionItem {
  id: string;
  label: string;
  icon: ExtensionIcon;
  disabled?: boolean;
  onSelect: () => void;
}

/** One row contributed to the transcript timeline by a native frontend plugin. */
export interface ChatTimelineExtra {
  id: string;
  createdAt: string;
  node: ReactNode;
}

/**
 * Native plugins return already-trusted React nodes. The host never evaluates
 * HTML or JavaScript from a plugin manifest or an MCP server.
 */
export interface ChatPresentation {
  renderMessage?(message: Message): ReactNode | null;
  timeline?: readonly ChatTimelineExtra[];
  overlay?: ReactNode;
}

export const emptyPresentation: ChatPresentation = {};

/** Props handed from the host's composer to a plugin-controlled input mode. */
export interface ComposerExtension {
  speechMode: boolean;
  speechBar?: ReactNode;
  onSpeechStart?: () => void;
  speechDisabled: boolean;
  actions: readonly ComposerAction[];
  actionsDisabled: boolean;
}

/** Props handed from the host's overflow menu to active plugins. */
export interface PluginChrome {
  composer: ComposerExtension;
  menuItems: readonly MenuExtensionItem[];
  overlay: ReactNode;
  busy: boolean;
  blocksCoreInput: boolean;
}

/**
 * The package-manifest `ui` block a plugin package may ship. Native plugins
 * have none; only declarative packages carry a static interface, and the host
 * needs nothing but its title to label the frame.
 */
export interface PluginPackageUi {
  entry?: string;
  title?: string;
  description?: string;
  slots?: string[];
}

/**
 * A catalog entry plus the optional manifest fields the detail page reads.
 * Every field is optional, so a plain `PluginEntry` stays assignable here.
 */
export type PluginDetailEntry = PluginEntry & { ui?: PluginPackageUi };
