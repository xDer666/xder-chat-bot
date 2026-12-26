import { Button, UnstyledButton } from "@mantine/core";
import { useQuery } from "@tanstack/react-query";
import { m, useReducedMotion } from "motion/react";
import { Link } from "react-router";
import { chatApi } from "./chatApi";
import { companionHref } from "./companionRoutes";
import { HomeSeascape, Shoal } from "./HomeSeascape";
import { HomeSticker } from "./HomeSticker";
import { Icon } from "./Icon";
import { ThemeControl } from "./ThemeControl";
import { sessionsKey } from "./useChat";
import { companionName } from "./WhaleCompanion";
import styles from "./Home.module.css";

const lastChat = new Intl.DateTimeFormat("zh-CN", {
  month: "long",
  day: "numeric",
  hour: "2-digit",
  minute: "2-digit",
  hourCycle: "h23",
});

function welcome(hour: number) {
  if (hour < 5) return "夜深了";
  if (hour < 11) return "早上好";
  if (hour < 14) return "中午好";
  if (hour < 18) return "下午好";
  return "晚上好";
}

/** 首页只显示会话时间，私聊内容留在对话内。入口仍由聊天路由解析。 */
export function Home({ onOpenPlugins }: { onOpenPlugins: () => void }) {
  const reduceMotion = useReducedMotion();
  const sessions = useQuery({
    queryKey: sessionsKey,
    queryFn: ({ signal }) => chatApi.sessions(signal),
  });
  const latest = sessions.data?.[0]?.updatedAt;
  const date = latest ? new Date(latest) : null;
  const returning = date !== null && Number.isFinite(date.getTime());

  return (
    <main className={styles.page} data-companion-ui>
      <HomeSeascape />
      <header className={styles.header}>
        <div className={styles.brand}>
          <img src="/companion.svg" width="34" height="34" alt="" />
          XDerChatBot
        </div>
        <div className={styles.tools}>
          <Button
            className={styles.settings}
            variant="subtle"
            aria-label="模型配置"
            title={`配置${companionName}的对话模型`}
            onClick={onOpenPlugins}
          >
            <Icon name="settings" width="19" height="19" />
            <span className={styles.settingLabel}>模型配置</span>
          </Button>
          <ThemeControl />
        </div>
      </header>
      <section className={styles.scene} aria-label="陪伴伙伴">
        <ul className={styles.people}>
          <m.li
            initial={reduceMotion ? false : { opacity: 0, y: 6 }}
            animate={{ opacity: 1, y: 0 }}
            transition={{ duration: reduceMotion ? 0 : 0.22, ease: "easeOut" }}
          >
            <UnstyledButton
              component={Link}
              to={companionHref}
              className={styles.person}
              aria-label={`和${companionName}聊天`}
            >
              <div className={styles.portrait} aria-hidden="true">
                <HomeSticker className={styles.art} data-testid="whale-companion" />
                <span className={styles.bubbles} />
                <Shoal />
              </div>
              <div className={styles.copy}>
                <p className={styles.greeting}>
                  <svg width="34" height="12" viewBox="0 0 34 12" fill="none" aria-hidden="true">
                    <path d="M1 7Q5 0 9 6T17 6 25 6 33 5" stroke="currentColor" strokeWidth="2.25" strokeLinecap="round" />
                  </svg>
                  {welcome(new Date().getHours())}
                </p>
                <h1>{companionName}</h1>
                <p className={styles.caption}>
                  {returning ? (
                    <time dateTime={latest}>上次聊天 · {lastChat.format(date)}</time>
                  ) : (
                    "今天，想聊点什么？"
                  )}
                </p>
                <span className={styles.enter}>
                  {returning ? "继续聊天" : "开始聊天"}
                  <svg width="22" height="22" viewBox="0 0 24 24" fill="none" aria-hidden="true">
                    <path d="M4 12h15m-6-6 6 6-6 6" stroke="currentColor" strokeWidth="2" strokeLinecap="round" strokeLinejoin="round" />
                  </svg>
                </span>
              </div>
            </UnstyledButton>
          </m.li>
        </ul>
      </section>
    </main>
  );
}
