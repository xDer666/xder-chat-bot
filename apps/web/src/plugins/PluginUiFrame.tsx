import { Alert, Button } from "@mantine/core";
import { apiPrefix } from "@xder/contracts";
import { useEffect, useLayoutEffect, useRef, useState } from "react";
import styles from "./PluginUiFrame.module.css";

/** 缺省槽位：插件详情页正文。命名槽位渲染时由调用方传入真实槽位名。 */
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
  /**
   * 握手协议里声明的槽位名。详情页用缺省的 `plugin.detail.view`；命名槽位
   * （`chat.stage` / `chat.background`）渲染时传真实槽位名，插件据此知道自己被放
   * 在了哪里，而不是永远以为自己在详情页里。
   */
  slot?: string;
  /**
   * 呈现形态。只影响样式与文案，握手、超时、重试、销毁逻辑两种形态完全共用：
   * - `panel`（缺省）详情页那张卡片：外框留白、固定高度、底部一段沙箱说明；
   * - `fill` 槽位用：只有铺满父容器的界面与加载遮罩，没有卡片外框和说明文字。
   *   具体怎么铺满由槽位自己的样式表按 `data-chrome="fill"` 给出，这里不重复。
   */
  chrome?: "panel" | "fill";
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
  slot = detailSlot,
  chrome = "panel",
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
  // 铺满形态里没有任何可点的东西：槽位是装饰层，容器 pointer-events: none。
  const fill = chrome === "fill";

  // No file name: the server answers with the manifest's `ui.entry`.
  const src = `${apiPrefix}/characters/${encodeURIComponent(characterId)}/plugins/${encodeURIComponent(pluginId)}/ui/`;

  const postInit = (target: Window) => {
    target.postMessage(
      {
        type: "xder:init",
        slot,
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
    // `slot` 与身份同等看待：换了槽位就是换了个位置，界面必须按新槽位重新握手。
  }, [characterId, pluginId, pluginName, slot]);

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
        {/*
          槽位容器 pointer-events: none，放个重试按钮只会变成一个点不动的红框；
          装饰层失败就只留提示，重新进入页面自然会再试一次。
        */}
        {fill ? null : (
          <Button
            className={styles.retry}
            size="xs"
            variant="default"
            onClick={restart}
          >
            重新加载
          </Button>
        )}
      </Alert>
    );

  return (
    // data-chrome 只是给槽位样式表的挂钩，详情页不吃这条规则。
    <div className={styles.frame} data-chrome={chrome}>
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
      {fill ? null : (
        <p className={styles.note}>
          这个界面由插件包自带，运行在隔离沙箱中，只能通过消息与当前页面交换信息，读不到聊天内容或登录状态。
        </p>
      )}
    </div>
  );
}
