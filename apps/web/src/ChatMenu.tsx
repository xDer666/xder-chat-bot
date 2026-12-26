/*
 * 聊天右上角菜单的约定（改之前先读完）：
 *
 * 这里只放宿主自己的界面能力：聊天记录、界面主题、插件管理。
 * 任何「与某个插件有关」的功能入口都必须出现在「插件管理 → 该插件详情页」里，由插件自己的
 * 面板承载（注册表见 plugins/panels/registry.ts）；需要挂到聊天里的按钮请走插件的 chrome
 * 扩展（extra menu items / composer actions），那是插件在运行时提供的，不是写死在这里。
 *
 * 曾经「角色设置」「系统提示词」「模型配置」都直接写在这个菜单里，于是基础设置留在了插件
 * 体系之外：插件停用时用户看不出这些功能属于谁，也没法把它们当成插件的一部分去维护。
 * 现在它们统一由 core-chat「基础对话」插件的面板提供，请不要再加回来。
 */
import { ActionIcon, Menu, useMantineColorScheme } from "@mantine/core";
import type { MantineColorScheme } from "@mantine/core";
import { useReducedMotion } from "@mantine/hooks";
import { Icon } from "./Icon";
import type { MenuExtensionItem } from "./plugins/types";
import styles from "./ChatMenu.module.css";

const themes = {
  auto: { icon: "system", label: "跟随系统" },
  light: { icon: "sun", label: "浅色" },
  dark: { icon: "moon", label: "深色" },
} as const;

interface ChatMenuProps {
  onOpenHistory: () => void;
  /** 插件运行时提供的菜单项（例如语音插件的「语音设置」）；空数组表示没有插件要挂菜单。 */
  extensionItems?: readonly MenuExtensionItem[];
  onOpenPlugins?: () => void;
}

export function ChatMenu({
  onOpenHistory,
  extensionItems = [],
  onOpenPlugins,
}: ChatMenuProps) {
  const { colorScheme, setColorScheme } = useMantineColorScheme();
  const reduceMotion = useReducedMotion();

  return (
    <Menu
      position="bottom-end"
      offset={8}
      width={220}
      shadow="md"
      transitionProps={{ transition: "fade", duration: reduceMotion ? 0 : 140 }}
    >
      <Menu.Target>
        <ActionIcon
          size={40}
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
        <Menu.Divider className={styles.divider} />
        <Menu.Label className={styles.label}>界面主题</Menu.Label>
        <Menu.RadioGroup
          value={colorScheme}
          onChange={(value) => setColorScheme(value as MantineColorScheme)}
        >
          {(Object.keys(themes) as MantineColorScheme[]).map((value) => (
            <Menu.RadioItem key={value} value={value} className={styles.item}>
              <span className={styles.itemContent}>
                <Icon name={themes[value].icon} width="16" height="16" />
                <span>{themes[value].label}</span>
              </span>
            </Menu.RadioItem>
          ))}
        </Menu.RadioGroup>
      </Menu.Dropdown>
    </Menu>
  );
}
