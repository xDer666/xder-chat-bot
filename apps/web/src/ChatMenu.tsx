/*
 * 聊天右上角菜单的约定（改之前先读完）：
 *
 * 这里只放宿主自己的界面能力：聊天记录、插件管理。
 * 任何「与某个插件有关」的功能入口都必须出现在「插件管理 → 该插件详情页」里，由插件自己的
 * 面板承载（注册表见 plugins/panels/registry.ts）；需要挂到聊天里的按钮请走插件的 chrome
 * 扩展（extra menu items / composer actions），那是插件在运行时提供的，不是写死在这里。
 *
 * 曾经「角色设置」「系统提示词」「模型配置」都直接写在这个菜单里，于是基础设置留在了插件
 * 体系之外：插件停用时用户看不出这些功能属于谁，也没法把它们当成插件的一部分去维护。
 * 现在它们统一由 core-chat「基础对话」插件的面板提供，请不要再加回来。
 */
import { ActionIcon, Menu } from "@mantine/core";
import { useReducedMotion } from "@mantine/hooks";
import { Icon } from "./Icon";
import type { MenuExtensionItem } from "./plugins/types";
import styles from "./ChatMenu.module.css";

interface ChatMenuProps {
  onOpenHistory: () => void;
  /** 插件运行时提供的操作；配置项只在对应插件面板出现。 */
  extensionItems?: readonly MenuExtensionItem[];
  onOpenPlugins?: () => void;
}

export function ChatMenu({
  onOpenHistory,
  extensionItems = [],
  onOpenPlugins,
}: ChatMenuProps) {
  const reduceMotion = useReducedMotion();

  return (
    <Menu
      position="bottom-end"
      offset={8}
      width={224}
      transitionProps={{ transition: "fade", duration: reduceMotion ? 0 : 160 }}
    >
      <Menu.Target>
        <ActionIcon
          size="var(--chat-target)"
          variant="subtle"
          className={styles.control}
          aria-label="聊天菜单"
          title="更多"
        >
          <Icon name="more" width="22" height="22" strokeWidth="2.4" />
        </ActionIcon>
      </Menu.Target>
      <Menu.Dropdown className={styles.menu}>
        <Menu.Item
          className={styles.item}
          leftSection={<Icon name="history" width="18" height="18" />}
          onClick={onOpenHistory}
        >
          聊天记录
        </Menu.Item>
        {extensionItems.map((item) => (
          <Menu.Item
            key={item.id}
            className={styles.item}
            leftSection={<Icon name={item.icon} width="18" height="18" />}
            disabled={item.disabled}
            onClick={item.onSelect}
          >
            {item.label}
          </Menu.Item>
        ))}
        {onOpenPlugins && (
          <Menu.Item
            className={styles.item}
            leftSection={<Icon name="settings" width="18" height="18" />}
            onClick={onOpenPlugins}
          >
            插件管理
          </Menu.Item>
        )}
      </Menu.Dropdown>
    </Menu>
  );
}
