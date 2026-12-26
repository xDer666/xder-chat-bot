import { ActionIcon, Menu, useMantineColorScheme } from "@mantine/core";
import type { MantineColorScheme } from "@mantine/core";
import { Icon } from "./Icon";
import styles from "./ThemeControl.module.css";

const themes = {
  auto: { icon: "system", label: "跟随系统" },
  light: { icon: "sun", label: "浅色" },
  dark: { icon: "moon", label: "深色" },
} as const;

export function ThemeControl() {
  const { colorScheme, setColorScheme } = useMantineColorScheme();
  const active = themes[colorScheme] ?? themes.auto;

  return (
    <Menu position="bottom-end" offset={6} width={160} withArrow shadow="md">
      <Menu.Target>
        <ActionIcon
          size={36}
          variant="default"
          className={styles.control}
          aria-label={`界面主题：${active.label}`}
          title="切换界面主题"
        >
          <Icon name={active.icon} width="18" height="18" />
        </ActionIcon>
      </Menu.Target>
      <Menu.Dropdown className={styles.menu}>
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
