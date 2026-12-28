import { Menu, nativeImage, Tray, type MenuItemConstructorOptions } from "electron";
import type { WindowMode } from "./windowState";

export interface TrayState {
  readonly mode: WindowMode;
  readonly capable: boolean;
  readonly autoCompanion: boolean;
  readonly paused: boolean;
}

export interface TrayActions {
  openMain(): void;
  enterCompanion(): void;
  setAutoCompanion(enabled: boolean): void;
  setCompanionPaused(paused: boolean): void;
  quit(): void;
}

export interface TrayHandle {
  update(state: TrayState): void;
  destroy(): void;
}

/**
 * 托盘是常驻陪伴的唯一退出入口：窗口 close 只隐藏，真正退出走这里。
 * 屏幕观察在第一阶段只占位并禁用，避免让用户以为已经可用。
 */
export function createTray(
  iconPath: string,
  actions: TrayActions,
  initialState: TrayState,
): TrayHandle {
  const image = nativeImage.createFromPath(iconPath);
  if (image.isEmpty()) {
    throw new Error(`托盘图标缺失或无法读取：${iconPath}`);
  }
  const tray = new Tray(image);

  const buildMenu = (state: TrayState) => {
    const template: MenuItemConstructorOptions[] = [
      {
        label: state.mode === "companion" ? "让她回到聊天" : "打开聊天",
        click: () => actions.openMain(),
      },
      {
        label: "让她出门陪伴",
        enabled: state.capable && state.mode === "foreground",
        click: () => actions.enterCompanion(),
      },
      { type: "separator" },
      {
        label: "失焦后自动出门",
        type: "checkbox",
        checked: state.autoCompanion,
        click: (item) => actions.setAutoCompanion(item.checked),
      },
      {
        label: "暂停陪伴",
        type: "checkbox",
        checked: state.paused,
        click: (item) => actions.setCompanionPaused(item.checked),
      },
      { label: "屏幕观察（第一阶段未实现）", enabled: false },
      { type: "separator" },
      { label: "退出", click: () => actions.quit() },
    ];
    return Menu.buildFromTemplate(template);
  };

  const apply = (state: TrayState) => {
    tray.setContextMenu(buildMenu(state));
    tray.setToolTip(state.mode === "companion" ? "XDerChatBot · 桌面陪伴" : "XDerChatBot");
  };

  apply(initialState);
  // Windows 上单击托盘图标直接回到聊天；右键仍然走上下文菜单。
  tray.on("click", () => actions.openMain());

  return {
    update: apply,
    destroy: () => tray.destroy(),
  };
}
