import { Alert, Button } from "@mantine/core";
import { apiPrefix } from "@xder/contracts";
import { useEffect, useLayoutEffect, useRef, useState } from "react";
import styles from "./PluginUiFrame.module.css";

/** The only slot the host drives today: the body of a plugin detail page. */
const detailSlot = "plugin.detail.view";
/** How long "正在加载界面…" waits for `xder:ready` before it steps aside. */
const readyTimeoutMs = 6_000;

type PluginUiTheme = "light" | "dark";

type PluginUiFrameProps = {
  characterId: string;
  pluginId: string;
  pluginName: string;
  /** Manifest title, used as the frame's accessible name. */
  uiTitle?: string;
  /** Resolved colour scheme; the app's own "auto" is never passed through. */
  theme: PluginUiTheme;
};

/**
 * Mounts a package's bundled interface in a sandboxed iframe and speaks the
 * `xder:*` host protocol with it. The iframe only gets `allow-scripts` and
 * an opaque origin, so the host can never read its DOM: both sides talk purely
 * through `postMessage`. `xder:dispose` is final for the interface, so a
 * disposed document is replaced instead of being re-initialised.
 */
export function PluginUiFrame({
  characterId,
  pluginId,
  pluginName,
  uiTitle,
  theme,
}: PluginUiFrameProps) {
  const frameRef = useRef<HTMLIFrameElement | null>(null);
  // The WindowProxy survives re-renders, and a detached iframe no longer
  // reports a contentWindow, so it is captured once the document has loaded.
  const targetRef = useRef<Window | null>(null);
  const loadedRef = useRef(false);
  // Committed theme, for handlers that outlive the render that created them,
  // and the last value actually handed to the interface.
  const currentThemeRef = useRef(theme);
  const sentThemeRef = useRef(theme);
  const [attempt, setAttempt] = useState(0);
  const [loaded, setLoaded] = useState(false);
  const [ready, setReady] = useState(false);
  const [silent, setSilent] = useState(false);
  const [failed, setFailed] = useState(false);

  // No file name: the server answers with the manifest's `ui.entry`.
  const src = `${apiPrefix}/characters/${encodeURIComponent(characterId)}/plugins/${encodeURIComponent(pluginId)}/ui/`;

  const postInit = (target: Window) => {
    target.postMessage(
      {
        type: "xder:init",
        slot: detailSlot,
        locale: "zh-CN",
        theme: currentThemeRef.current,
        characterId,
        pluginId,
        pluginName,
      },
      "*",
    );
    sentThemeRef.current = currentThemeRef.current;
  };

  const handleLoad = () => {
    const target = frameRef.current?.contentWindow ?? null;
    targetRef.current = target;
    loadedRef.current = true;
    setLoaded(true);
    if (target) postInit(target);
  };

  /** Drops the current document so the next one loads and handshakes again. */
  const restart = () => {
    targetRef.current = null;
    loadedRef.current = false;
    setAttempt((value) => value + 1);
    setLoaded(false);
    setReady(false);
    setSilent(false);
    setFailed(false);
  };

  // Publish the committed theme first: layout effects run in declaration order,
  // so the handshake below always answers with the theme the page is showing.
  useLayoutEffect(() => {
    currentThemeRef.current = theme;
  }, [theme]);

  // Inactive tabs keep their panel mounted through React `Activity`, which
  // these effects down but keeps the document, and a kept document never fires
  // `load` again. A disposed interface never revives, so returning to the tab
  // starts a fresh document. A real unmount removes the iframe right after this
  // cleanup runs, so `dispose` still reaches a live document.
  useLayoutEffect(() => {
    const handleMessage = (event: MessageEvent<unknown>) => {
      // Only the frame itself may drive this panel; no other window or nested
      // frame in the page can post into it.
      const source = frameRef.current?.contentWindow ?? targetRef.current;
      if (!source || event.source !== source) return;
      const data = event.data;
      if (typeof data !== "object" || data === null) return;
      if ((data as { type?: unknown }).type === "xder:ready") setReady(true);
    };
    window.addEventListener("message", handleMessage);
    if (loadedRef.current) restart();
    return () => {
      window.removeEventListener("message", handleMessage);
      const target = targetRef.current;
      targetRef.current = null;
      target?.postMessage({ type: "xder:dispose" }, "*");
    };
  }, [characterId, pluginId, pluginName]);

  useEffect(() => {
    if (sentThemeRef.current === theme) return;
    sentThemeRef.current = theme;
    targetRef.current?.postMessage({ type: "xder:theme", theme }, "*");
  }, [theme]);

  // A package may never answer the handshake; stop covering its interface.
  useEffect(() => {
    if (!loaded || ready) return;
    const timer = window.setTimeout(() => setSilent(true), readyTimeoutMs);
    return () => window.clearTimeout(timer);
  }, [loaded, ready]);

  if (failed)
    return (
      <Alert color="red" title="界面加载失败">
        <p className={styles.note}>
          插件自带的界面没能加载出来，可能文件缺失或本地服务已停止。
        </p>
        <Button
          className={styles.retry}
          size="xs"
          variant="default"
          onClick={restart}
        >
          重新加载
        </Button>
      </Alert>
    );

  return (
    <div className={styles.frame}>
      <div className={styles.stage}>
        <iframe
          key={attempt}
          ref={frameRef}
          className={styles.canvas}
          src={src}
          title={uiTitle ?? `${pluginName} 界面`}
          sandbox="allow-scripts"
          referrerPolicy="no-referrer"
          onLoad={handleLoad}
          onError={() => setFailed(true)}
        />
        {(!loaded || (!ready && !silent)) && (
          <div className={styles.loading} role="status">
            正在加载界面…
          </div>
        )}
      </div>
      <p className={styles.note}>
        这个界面由插件包自带，运行在隔离沙箱中，只能通过消息与当前页面交换信息，读不到聊天内容或登录状态。
      </p>
    </div>
  );
}
