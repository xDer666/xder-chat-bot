import { ActionIcon, Drawer, useComputedColorScheme } from "@mantine/core";
import { useMediaQuery, useReducedMotion } from "@mantine/hooks";
import { useQuery } from "@tanstack/react-query";
import { m } from "motion/react";
import { useEffect, useMemo, useRef, useState } from "react";
import {
  Link,
  Navigate,
  Route,
  Routes,
  useMatch,
  useNavigate,
  useParams,
} from "react-router";
import { ChatPane } from "./ChatPane";
import { ChatMenu } from "./ChatMenu";
import {
  CharacterStageVisualProvider,
  type CharacterStageVisualState,
} from "./plugins/live2d/stageContext";
import { companionHref, sessionHref } from "./companionRoutes";
import {
  readDesktopBridge,
  useDesktopWindowMode,
  type DesktopWindowMode,
} from "./desktopBridge";

import { Composer } from "./Composer";
import { History } from "./History";
import { Home } from "./Home";
import { Icon } from "./Icon";
import { pluginApi, pluginCatalogKey } from "./plugins/api";
import { PluginSettings } from "./plugins/PluginSettings";
import { DEFAULT_CHARACTER_ID, setActiveCharacterId } from "./plugins/scope";
import {
  PLUGIN_SLOT_CONTRIBUTIONS,
  PluginSlot,
  PluginSlotsProvider,
  type SlotContribution,
} from "./plugins/slots";
import { packageContributions } from "./plugins/slots/packageContributions";
import type { PluginDetailEntry } from "./plugins/types";
import {
  useVoiceChrome,
  useVoicePresentation,
  useVoiceRuntime,
} from "./plugins/voice";
import { readVoiceMicOptions } from "./plugins/voice/voiceCapture";
import {
  useLiveSpeechRms,
  useLiveSpokenReplyId,
} from "./plugins/voice/voiceLivePlayback";
import { companionName } from "./WhaleCompanion";
import { useChat } from "./useChat";
import styles from "./App.module.css";

const emptyCalls = [] as const;
setActiveCharacterId(DEFAULT_CHARACTER_ID);

export function App() {
  const [pluginsOpen, setPluginsOpen] = useState(false);
  // 插件中心可以直接定位到某个插件的设置页（Home 的「模型配置」就指向 core-chat）。
  const [pluginsFocusId, setPluginsFocusId] = useState<string | undefined>(
    undefined,
  );
  const openPlugins = (pluginId?: string) => {
    setPluginsFocusId(pluginId);
    setPluginsOpen(true);
  };
  const pluginCatalog = useQuery({
    queryKey: pluginCatalogKey(DEFAULT_CHARACTER_ID),
    queryFn: ({ signal }) => pluginApi.catalog(DEFAULT_CHARACTER_ID, signal),
    staleTime: 10_000,
  });
  const voicePlugin = pluginCatalog.data?.plugins.find(
    (plugin) => plugin.id === "voice",
  );
  const voiceEnabled = voicePlugin?.state === "active";
  const proactiveActive =
    pluginCatalog.data?.plugins.some(
      (plugin) =>
        plugin.id === "proactive" &&
        plugin.state === "active" &&
        plugin.config.enabled === true,
    ) ?? false;
  const allowVoiceMessages = voicePlugin?.config.messagesEnabled !== false;
  const allowVoiceCalls = voicePlugin?.config.callsEnabled !== false;
  // 浏览器采集开关来自 voice 插件配置（默认两项都关，见 voiceCapture.ts）。
  const voiceMicOptions = useMemo(
    () => readVoiceMicOptions(voicePlugin?.config),
    [voicePlugin?.config],
  );
  const plugins = pluginCatalog.data?.plugins;
  /*
   * 槽位内容有两个来源：官方原生插件的静态声明表，和装进来的插件包（清单 ui.slots，
   * 只能走沙箱 iframe）。后者由 packageContributions 转成同一种声明。
   *
   * 清单里的 `ui` 不在 TypeBox 契约里（服务端按 PackageUI 序列化，请求只做 Check 不裁剪），
   * 所以这里断言成带 ui 的条目类型，跟 PluginSettings 里的 readPluginUi 同一处理方式。
   */
  const slotContributions = useMemo(
    () => [
      ...PLUGIN_SLOT_CONTRIBUTIONS,
      ...packageContributions((plugins ?? []) as readonly PluginDetailEntry[]),
    ],
    [plugins],
  );
  // 清单返回前也注册内置槽位，避免首帧在普通列表与沉浸对话之间跳动。
  const enabledPluginIds = useMemo(
    () =>
      plugins
        ? plugins
            .filter((plugin) => plugin.state === "active")
            .map((plugin) => plugin.id)
        : PLUGIN_SLOT_CONTRIBUTIONS.map((contribution) => contribution.plugin),
    [plugins],
  );
  // 桌面宿主：非前台时切立绘形态。透明必须在任何路由下都生效（Home 页也要），
  // 所以属性写在 App 顶层，而不是只在聊天页里。
  const desktopMode = useDesktopWindowMode();
  useEffect(() => {
    if (desktopMode === "companion") {
      document.documentElement.dataset.desktopMode = "companion";
    } else {
      delete document.documentElement.dataset.desktopMode;
    }
    return () => {
      delete document.documentElement.dataset.desktopMode;
    };
  }, [desktopMode]);
  return (
    <>
      <Routes>
        <Route
          path="/"
          element={<Home onOpenPlugins={() => openPlugins("core-chat")} />}
        />
        <Route path="/sessions/:sessionId" element={<LegacySession />} />
        <Route
          path={`${companionHref}/*`}
          element={
            <CompanionChat
              onOpenPlugins={() => openPlugins()}
              desktopMode={desktopMode}
              voiceEnabled={voiceEnabled}
              allowVoiceMessages={allowVoiceMessages}
              allowVoiceCalls={allowVoiceCalls}
              voiceMicOptions={voiceMicOptions}
              enabledPluginIds={enabledPluginIds}
              slotContributions={slotContributions}
              proactiveActive={proactiveActive}
            />
          }
        />
        <Route path="*" element={<Navigate to="/" replace />} />
      </Routes>
      {/* 设置只有一处：插件中心。Home 与聊天菜单都只是把用户送到对应插件的面板。 */}
      <PluginSettings
        opened={pluginsOpen}
        onClose={() => setPluginsOpen(false)}
        characterId={DEFAULT_CHARACTER_ID}
        initialPluginId={pluginsFocusId}
      />
    </>
  );
}

function LegacySession() {
  const { sessionId } = useParams();
  return (
    <Navigate to={sessionId ? sessionHref(sessionId) : companionHref} replace />
  );
}

function CompanionChat({
  onOpenPlugins,
  desktopMode,
  voiceEnabled,
  allowVoiceMessages,
  allowVoiceCalls,
  voiceMicOptions,
  enabledPluginIds,
  slotContributions,
  proactiveActive,
}: {
  onOpenPlugins: () => void;
  /** 桌面宿主的窗口形态；浏览器里是 null。 */
  desktopMode: DesktopWindowMode | null;
  voiceEnabled: boolean;
  allowVoiceMessages: boolean;
  allowVoiceCalls: boolean;
  voiceMicOptions: ReturnType<typeof readVoiceMicOptions>;
  /** 当前人物已启用的插件 id，决定哪些槽位声明会被注册。 */
  enabledPluginIds: readonly string[];
  /** 本页可用的槽位声明：官方原生插件 + 已启用插件包。 */
  slotContributions: readonly SlotContribution[];
  proactiveActive: boolean;
}) {
  const entry = useMatch(companionHref);
  const newChat = useMatch(`${companionHref}/new`);
  const match = useMatch(`${companionHref}/sessions/:sessionId`);
  const sessionId = match?.params.sessionId ?? null;
  const navigate = useNavigate();
  const { playback, spokenReply } = useVoiceRuntime(
    voiceEnabled && allowVoiceMessages,
  );
  const chat = useChat(sessionId, spokenReply, { proactiveActive });
  const liveSpeechRms = useLiveSpeechRms();
  const liveSpokenReplyId = useLiveSpokenReplyId();
  const stageVisual = useMemo<CharacterStageVisualState>(() => {
    const talking =
      chat.phase === "delivering" ||
      liveSpokenReplyId !== null ||
      liveSpeechRms > 0.01;
    let state: CharacterStageVisualState["state"];
    if (chat.phase === "stopping") state = "interrupted";
    else if (talking) state = "speaking";
    else if (chat.phase === "creating" || chat.phase === "submitting") state = "listening";
    else if (chat.phase === "streaming") state = "thinking";
    else state = "idle";
    return {
      state,
      talking,
      lipSync: liveSpeechRms,
    };
  }, [chat.phase, liveSpeechRms, liveSpokenReplyId]);
  const [historyOpen, setHistoryOpen] = useState(false);
  const isDesktop = useMediaQuery("(min-width: 48rem) and (pointer: fine)");
  // 桌面宿主：前台是手机尺寸窗口；切到立绘形态时只保留角色。
  const desktopCompanion = desktopMode === "companion";
  const isConversation = Boolean(newChat || match);
  // 有启用的舞台才使用沉浸对白。屏幕尺寸只影响排版，不切换或重建舞台。
  const immersive = slotContributions.some(
    ({ slot, plugin }) =>
      slot === "chat.stage" && enabledPluginIds.includes(plugin),
  );
  const layout = immersive ? "immersive" : "stacked";
  const [sceneView, setSceneView] = useState<"dialogue" | "history" | "portrait">(
    "dialogue",
  );
  const transcriptToggle = useRef<HTMLButtonElement>(null);
  const expanded = immersive && sceneView === "history";
  const portraitOnly = immersive && sceneView === "portrait";
  const toggleLabel = expanded ? "收起对话" : "展开对话";
  useEffect(() => {
    setSceneView(desktopCompanion ? "portrait" : "dialogue");
  }, [sessionId, immersive, desktopCompanion]);
  // 只有本页有立绘可展示时才允许主进程做失焦自动变形（Home 页就不会缩成空窗）。
  useEffect(() => {
    const bridge = readDesktopBridge();
    if (!bridge) return;
    bridge.setCompanionCapable(true);
    return () => bridge.setCompanionCapable(false);
  }, []);
  const reduceMotion = useReducedMotion();
  // 槽位拿到的主题必须是已解析的具体值：插件不该自己判断 auto。
  const colorScheme = useComputedColorScheme("light", {
    getInitialValueInEffect: false,
  });
  const textArea = useRef<HTMLTextAreaElement>(null);
  const workspace = useRef<HTMLDivElement>(null);
  const waitingForReply = chat.waitingForReply;
  const chatBusy =
    chat.phase !== "idle" ||
    chat.awaitingSnapshot ||
    (sessionId !== null && chat.detail.isPending);
  const chatUnavailable =
    !!entry ||
    chat.awaitingSnapshot ||
    (sessionId !== null && !chat.detail.data);
  const chrome = useVoiceChrome({
    enabled: voiceEnabled,
    allowMessages: allowVoiceMessages,
    allowCalls: allowVoiceCalls,
    sessionId,
    chat,
    playback,
    chatBusy,
    chatUnavailable,
    micOptions: voiceMicOptions,
  });
  const calls = chat.detail.data?.calls ?? emptyCalls;
  const presentation = useVoicePresentation({
    enabled: voiceEnabled,
    calls,
    playback,
  });
  // 触屏横屏也会弹出软键盘；入口重定向后才有可绑定的聊天容器。
  useEffect(() => {
    const viewport = window.visualViewport;
    const container = workspace.current;
    if (!isConversation || !viewport || !container || isDesktop) return;
    const resize = () => {
      if (viewport.scale === 1)
        container.style.setProperty("--visual-height", `${viewport.height}px`);
      else container.style.removeProperty("--visual-height");
    };
    resize();
    viewport.addEventListener("resize", resize);
    return () => {
      viewport.removeEventListener("resize", resize);
      container.style.removeProperty("--visual-height");
    };
  }, [isConversation, isDesktop]);

  if (!entry && !isConversation) return <Navigate to="/" replace />;

  // The card resumes the latest chat. The explicit empty-chat route never auto-resumes.
  const recent = chat.sessions.data?.[0];
  if (entry && recent) return <Navigate to={sessionHref(recent.id)} replace />;
  if (entry && chat.sessions.isSuccess)
    return <Navigate to={`${companionHref}/new`} replace />;

  function focusInput() {
    textArea.current?.focus({ preventScroll: true });
  }

  const history = (
    <History
      sessions={chat.sessions.data ?? []}
      sessionId={sessionId}
      loading={chat.sessions.isPending}
      error={chat.sessions.isError}
      creating={chat.phase === "creating"}
      onRetry={() => {
        void chat.sessions.refetch();
      }}
      onNew={() => {
        setHistoryOpen(false);
        if (isDesktop) focusInput();
        void chat.createSession();
      }}
      onSelect={(id) => {
        setHistoryOpen(false);
        if (id !== sessionId) {
          chat.leave();
          void navigate(sessionHref(id));
        }
      }}
    />
  );

  return (
    <PluginSlotsProvider
      characterId={DEFAULT_CHARACTER_ID}
      theme={colorScheme === "dark" ? "dark" : "light"}
      layout={layout}
      enabled={enabledPluginIds}
      contributions={slotContributions}
    >
      <m.div
        className={styles.workspace}
        ref={workspace}
        data-layout={layout}
        data-desktop-mode={desktopMode ?? undefined}
        initial={reduceMotion ? false : { opacity: 0 }}
        animate={{ opacity: 1 }}
        transition={{ duration: reduceMotion ? 0 : 0.2, ease: "easeOut" }}
      >
        <Drawer
          opened={historyOpen}
          onClose={() => setHistoryOpen(false)}
          title={`${companionName}的聊天记录`}
          size="min(23rem, 90vw)"
          padding={0}
          closeButtonProps={{ "aria-label": "关闭历史" }}
          transitionProps={{ duration: reduceMotion ? 0 : 220 }}
          classNames={{
            content: styles.drawer,
            header: styles.drawerHeader,
            body: styles.drawerBody,
          }}
        >
          {history}
        </Drawer>
        <main
          className={styles.main}
          onKeyDown={(event) => {
            // 忽略菜单、通话详情等 Portal 冒泡的按键，不干扰输入法或抽屉。
            if (
              (!expanded && !portraitOnly) ||
              event.key !== "Escape" ||
              event.nativeEvent.isComposing ||
              event.defaultPrevented ||
              !(event.target instanceof Node) ||
              !event.currentTarget.contains(event.target)
            ) return;
            event.stopPropagation();
            setSceneView("dialogue");
            if (expanded) transcriptToggle.current?.focus({ preventScroll: true });
          }}
        >
          <div className={styles.scenery} aria-hidden="true" inert>
            <PluginSlot name="chat.background" />
          </div>
          {immersive && (
            <div className={styles.stage} aria-hidden="true" inert>
              <CharacterStageVisualProvider value={stageVisual}>
                <PluginSlot name="chat.stage" />
              </CharacterStageVisualProvider>
            </div>
          )}
          {immersive && !expanded && (
            <button
              type="button"
              data-scene-surface
              className={styles.sceneToggle}
              aria-label={portraitOnly ? "显示聊天界面" : "隐藏聊天界面"}
              disabled={!portraitOnly && (chatBusy || chrome.busy || historyOpen)}
              onClick={(event) => {
                event.currentTarget.focus({ preventScroll: true });
                // 立绘形态下点击整窗的含义是「回到聊天」，不是切对话视图。
                if (desktopCompanion) {
                  void readDesktopBridge()?.openMain();
                  return;
                }
                setSceneView(portraitOnly ? "dialogue" : "portrait");
              }}
            />
          )}
          {/* 隐藏时保留输入草稿、滚动位置与舞台尺寸，整层退出焦点和点击顺序。 */}
          <m.div
            className={styles.controls}
            inert={portraitOnly}
            aria-hidden={portraitOnly || undefined}
            initial={false}
            animate={{ opacity: portraitOnly ? 0 : 1 }}
            transition={{ duration: reduceMotion ? 0 : 0.18, ease: "easeOut" }}
          >
            <header className={styles.topbar}>
              <ActionIcon
                component={Link}
                to="/"
                size={40}
                variant="subtle"
                className={styles.navButton}
                aria-label="返回 Home"
              >
                <Icon name="back" width="26" height="26" strokeWidth="2" />
              </ActionIcon>
              <div className={styles.heading}>
                <h1 aria-live="polite">
                  {waitingForReply ? (
                    <>
                      对方正在输入
                      <span className={styles.typingDots} aria-hidden="true">
                        <span>.</span>
                        <span>.</span>
                        <span>.</span>
                      </span>
                    </>
                  ) : (
                    companionName
                  )}
                </h1>
              </div>
              <div className={styles.topActions}>
                {immersive && (
                  <ActionIcon
                    ref={transcriptToggle}
                    type="button"
                    size="var(--chat-target)"
                    variant="subtle"
                    className={styles.navButton}
                    aria-label={toggleLabel}
                    title={toggleLabel}
                    aria-controls="conversation-messages"
                    aria-expanded={expanded}
                    onClick={() => setSceneView(expanded ? "dialogue" : "history")}
                  >
                    <Icon name={expanded ? "close" : "history"} />
                  </ActionIcon>
                )}
                <ChatMenu
                  onOpenHistory={() => setHistoryOpen(true)}
                  extensionItems={chrome.menuItems}
                  onOpenPlugins={onOpenPlugins}
                />
              </div>
            </header>
            <ChatPane
              key={sessionId ?? "new"}
              view={!immersive ? "list" : expanded ? "history" : "dialogue"}
              messages={chat.messages}
              presentation={presentation}
              loading={
                entry
                  ? chat.sessions.isPending
                  : sessionId !== null && chat.detail.isPending
              }
              error={
                (entry ? chat.sessions.error : chat.detail.error)?.message ?? null
              }
              onRetry={() => {
                if (entry) void chat.sessions.refetch();
                else void chat.detail.refetch();
              }}
            />
            <Composer
              inputRef={textArea}
              draft={chat.draft}
              phase={chat.phase}
              blocked={
                !!entry ||
                chat.awaitingSnapshot ||
                (sessionId !== null && !chat.detail.data) ||
                chrome.blocksCoreInput
              }
              notice={chat.notice}
              extension={chrome.composer}
              onDraft={chat.setDraft}
              onSend={() => {
                if (isDesktop) focusInput();
                void chat.send(chat.draft);
              }}
              onStop={() => {
                if (isDesktop) focusInput();
                void chat.stop();
              }}
              onDismiss={chat.clearNotice}
            />
          </m.div>
        </main>
        {chrome.overlay}
      </m.div>
    </PluginSlotsProvider>
  );
}
