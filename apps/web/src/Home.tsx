import { Button, UnstyledButton } from "@mantine/core";
import { m } from "motion/react";
import { Link } from "react-router";
import { companionHref } from "./companionRoutes";
import { Icon } from "./Icon";
import { ThemeControl } from "./ThemeControl";
import { companionName, WhaleCompanion } from "./WhaleCompanion";
import styles from "./Home.module.css";

const easeOut: [number, number, number, number] = [0.22, 1, 0.36, 1];
const reveal = (delay: number) => ({
  initial: { opacity: 0, y: 16 },
  animate: { opacity: 1, y: 0 },
  transition: { delay, duration: 0.42, ease: easeOut },
});

/**
 * Home 顶栏的「模型配置」按钮不再自己渲染一份模型表单：模型接入是 core-chat
 * 「基础对话」插件的人物级设置，这里只负责把用户送到插件中心的那个面板。
 */
export function Home({ onOpenPlugins }: { onOpenPlugins: () => void }) {
  return (
    <main className={styles.page}>
      <header className={styles.header}>
        <div className={styles.headerInner}>
          <div className={styles.brand}>
            <span className={styles.brandIcon} aria-hidden="true">
              <Icon name="home" width="18" height="18" />
            </span>
            <span className={styles.product}>XDerChatBot</span>
            <span className={styles.crumb} aria-hidden="true" />
            <h1>Home</h1>
          </div>
          <div className={styles.headerActions}>
            <Button
              variant="default"
              className={styles.settings}
              leftSection={<Icon name="settings" width="17" height="17" />}
              title="打开插件中心里的「基础对话」设置：模型接入、核心提示词、上下文窗口"
              onClick={onOpenPlugins}
            >
              模型配置
            </Button>
            <ThemeControl />
          </div>
        </div>
      </header>
      <section className={styles.content} aria-label="陪伴伙伴">
        <div className={styles.hero}>
          <m.p className={styles.eyebrow} {...reveal(0)}>
            <span className={styles.eyebrowDot} aria-hidden="true" />
            陪伴伙伴
          </m.p>
          <m.h2 className={styles.headline} {...reveal(0.05)}>
            想聊的时候，
            <br />
            <span>她就在。</span>
          </m.h2>
          <m.p className={styles.lead} {...reveal(0.1)}>
            点开大肥鱼的卡片，接着上次的话慢慢聊。
          </m.p>
        </div>
        <m.ul className={styles.list} {...reveal(0.14)}>
          <m.li
            className={styles.listItem}
            whileHover={{ y: -5 }}
            whileTap={{ scale: 0.985 }}
          >
            <UnstyledButton
              component={Link}
              to={companionHref}
              className={styles.person}
              aria-label={`和${companionName}聊天`}
            >
              <div className={styles.portrait} aria-hidden="true">
                <span className={styles.greeting}>今天想聊什么？</span>
                <m.span
                  className={styles.avatarFrame}
                  animate={{ y: [0, -5, 0] }}
                  transition={{
                    duration: 5.2,
                    repeat: Infinity,
                    ease: "easeInOut",
                  }}
                >
                  <WhaleCompanion className={styles.mascot} />
                </m.span>
                <span className={styles.sparkleOne} />
                <span className={styles.sparkleTwo} />
              </div>
              <div className={styles.identity}>
                <div className={styles.nameRow}>
                  <h3>{companionName}</h3>
                  <span className={styles.role}>陪伴伙伴</span>
                </div>
                <p>蓝发鲸鱼少女，喜欢听你慢慢说。</p>
              </div>
              <span className={styles.enter} aria-hidden="true">
                <span>去找她聊聊</span>
                <Icon name="next" width="16" height="16" />
              </span>
            </UnstyledButton>
          </m.li>
        </m.ul>
        <m.p className={styles.note} {...reveal(0.22)}>
          每次点开，都会回到你们最近的对话。
        </m.p>
      </section>
    </main>
  );
}
