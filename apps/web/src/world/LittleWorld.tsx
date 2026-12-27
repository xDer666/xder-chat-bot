import { Button } from "@mantine/core";
import { m, useReducedMotion } from "motion/react";
import { useCallback, useEffect, useRef, useState } from "react";
import { createPortal } from "react-dom";
import styles from "./LittleWorld.module.css";

/*
 * 小世界是独立服务（dafeiyu-room），默认 http://127.0.0.1:5200。
 * 我们的页面是 https，http 的 iframe 会被当成混合内容拦掉，所以统一走
 * scripts/world-proxy.mjs 提供的同证书 https 端口（默认 5202）。
 */
const WORLD_ORIGIN =
  (import.meta.env.VITE_WORLD_ORIGIN as string | undefined) ??
  `https://${window.location.hostname}:5202`;

type Phase = "checking" | "down" | "loading" | "ready";

export default function LittleWorld({ onClose }: { onClose: () => void }) {
  const reduceMotion = useReducedMotion();
  const [phase, setPhase] = useState<Phase>("checking");
  const [attempt, setAttempt] = useState(0);
  const closeButton = useRef<HTMLButtonElement>(null);

  // 先确认世界服务在线，再挂 iframe；否则用户只会看到一个浏览器错误页。
  useEffect(() => {
    const controller = new AbortController();
    const timer = window.setTimeout(() => controller.abort(), 2500);
    setPhase("checking");
    fetch(`${WORLD_ORIGIN}/__world/health`, { signal: controller.signal, cache: "no-store" })
      .then((response) => (response.ok ? response.json() : { up: false }))
      .then((health: { up?: boolean }) => setPhase(health.up ? "loading" : "down"))
      .catch(() => setPhase("down"))
      .finally(() => window.clearTimeout(timer));
    return () => { window.clearTimeout(timer); controller.abort(); };
  }, [attempt]);

  useEffect(() => {
    closeButton.current?.focus();
    const previous = document.body.style.overflow;
    document.body.style.overflow = "hidden";
    const onKey = (event: KeyboardEvent) => { if (event.key === "Escape") onClose(); };
    window.addEventListener("keydown", onKey);
    return () => {
      document.body.style.overflow = previous;
      window.removeEventListener("keydown", onKey);
    };
  }, [onClose]);

  const retry = useCallback(() => setAttempt((value) => value + 1), []);

  return createPortal(
    <m.div
      className={styles.layer}
      role="dialog"
      aria-modal="true"
      aria-label="小世界"
      initial={reduceMotion ? false : { x: "100%" }}
      animate={{ x: 0 }}
      transition={{ duration: reduceMotion ? 0 : 0.24, ease: [0.22, 1, 0.36, 1] }}
    >
      <header className={styles.bar}>
        <Button ref={closeButton} size="compact-sm" variant="default" onClick={onClose}>
          返回聊天
        </Button>
        <span className={styles.title}>小世界 · 大肥鱼的家</span>
        <a className={styles.open} href={WORLD_ORIGIN} target="_blank" rel="noreferrer">
          新窗口打开
        </a>
      </header>
      {phase === "down" ? (
        <div className={styles.notice} role="status">
          <h2>小世界还没启动</h2>
          <p>
            在 <code>E:\Codes\dafeiyu-room</code> 里运行 <code>npm run dev</code>，
            等 5200 端口起来后点下面的重试。
          </p>
          <Button onClick={retry}>重试</Button>
        </div>
      ) : (
        <>
          <iframe
            key={attempt}
            className={styles.frame}
            src={`${WORLD_ORIGIN}/`}
            title="小世界"
            allow="clipboard-write; fullscreen"
            onLoad={() => setPhase("ready")}
          />
          {phase !== "ready" && <p className={styles.loading} role="status">正在载入小世界…</p>}
        </>
      )}
    </m.div>,
    document.body,
  );
}
