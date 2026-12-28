import { ActionIcon, Button, Drawer } from "@mantine/core";
import { useMediaQuery, useReducedMotion } from "@mantine/hooks";
import { useQuery } from "@tanstack/react-query";
import { m } from "motion/react";
import { useEffect, useLayoutEffect, useMemo, useRef, useState } from "react";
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
import { DesktopCompanion } from "./DesktopCompanion";
import { useDesktopHost, type DesktopSnapshot } from "./desktopCompanionChannel";
import {
  CharacterStageVisualProvider,
  type CharacterStageVisualState,
} from "./plugins/live2d/stageContext";
import { companionHref, sessionHref } from "./companionRoutes";
import {
  readDesktopBridge,
  useDesktopPresence,
  useDesktopWindowMode,
  type DesktopPresence,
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
import type { useVoiceChat } from "./plugins/voice/useVoiceChat";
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
  // 窗口身份固定。桌面首帧不能把尚未读到的身份或位置当作普通浏览器。
  const desktopMode = useDesktopWindowMode();
  const desktopPresence = useDesktopPresence();
  useLayoutEffect(() => {
    if (desktopMode !== "companion") return;
    document.documentElement.dataset.desktopMode = "companion";
    return () => {
      delete document.documentElement.dataset.desktopMode;
    };
  }, [desktopMode]);
  if (readDesktopBridge() && (desktopMode === null || desktopPresence === null)) {
    return null;
  }

  // 立绘窗只发送操作、显示状态。会话、麦克风和播放仍由主聊天页持有。
  if (desktopMode === "companion") {
    if (desktopPresence !== "away") return null;
    return (
      <PluginSlotsProvider
        characterId={DEFAULT_CHARACTER_ID}
        theme="dark"
        layout="immersive"
        enabled={enabledPluginIds}
        contributions={slotContributions}
      >
        <div
          className={styles.workspace}
          data-layout="immersive"
          data-desktop-mode="companion"
          data-desktop-presence={desktopPresence}
        >
          <main className={styles.main} data-mantine-color-scheme="dark">
            <DesktopCompanion>
              <div className={styles.stage} aria-hidden="true" inert>
                <PluginSlot name="chat.stage" />
              </div>
            </DesktopCompanion>
          </main>
        </div>
      </PluginSlotsProvider>
    );
  }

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
              desktopPresence={desktopPresence}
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
  desktopPresence,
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
  /** 单实体所在位置；浏览器里是 null。 */
  desktopPresence: DesktopPresence | null;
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
  const companionAway = desktopPresence === "away";
  const { playback, spokenReply } = useVoiceRuntime(
    voiceEnabled && allowVoiceMessages,
  );
  const chat = useChat(sessionId, spokenReply, { proactiveActive, desktopAway: companionAway });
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
  const isConversation = Boolean(newChat || match);
  // 有启用的舞台才使用沉浸对白。屏幕尺寸只影响排版，不切换或重建舞台。
  const immersive = slotContributions.some(
    ({ slot, plugin }) =>
      slot === "chat.stage" && enabledPluginIds.includes(plugin),
  );
  const canGoOut = isConversation && immersive;
  const layout = immersive ? "immersive" : "stacked";
  const [sceneView, setSceneView] = useState<"dialogue" | "history" | "portrait">(
    "dialogue",
  );
  const transcriptToggle = useRef<HTMLButtonElement>(null);
  const expanded = immersive && sceneView === "history";
  const portraitOnly = immersive && !companionAway && sceneView === "portrait";
  const toggleLabel = expanded ? "收起对话" : "展开对话";
  useEffect(() => {
    setSceneView("dialogue");
  }, [sessionId, immersive]);
  useEffect(() => {
    // 从纯立绘视图自动出门后，回家也要能继续输入；已展开的聊天记录则留在原处。
    if (companionAway) {
      setSceneView((view) => (view === "portrait" ? "dialogue" : view));
    }
  }, [companionAway]);
  // 只看主聊天页是否提供舞台；离场不改变这项能力。
  useEffect(() => {
    const bridge = readDesktopBridge();
    if (!bridge || !canGoOut) return;
    bridge.setCompanionCapable(true);
    return () => bridge.setCompanionCapable(false);
  }, [canGoOut]);
  const reduceMotion = useReducedMotion();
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
  // 只交给语音插件需要的操作，不传图片草稿、消息列表或查询缓存。
  const voiceBridge = {
    createSession: chat.createSession,
    appendMessages: chat.appendMessages,
    hidePluginReplies: chat.hidePluginReplies,
    releasePluginReplies: chat.releasePluginReplies,
    refreshSession: chat.refreshSession,
    refreshSessions: chat.refreshSessions,
    trackPluginGeneration: chat.trackPluginGeneration,
  } satisfies Parameters<typeof useVoiceChat>[1];
  const chrome = useVoiceChrome({
    enabled: voiceEnabled,
    desktopAway: companionAway,
    allowMessages: allowVoiceMessages,
    allowCalls: allowVoiceCalls,
    sessionId,
    // useVoiceChrome 的入口仍声明为完整控制器，实际转交给 useVoiceChat 的仅是上面的桥。
    chat: voiceBridge as typeof chat,
    playback,
    chatBusy,
    chatUnavailable,
    micOptions: voiceMicOptions,
  });
  // 立绘窗是同一会话的遥控器。进入语音或通话后，仍可打断、静音和挂断。
  const remote = chrome.desktop;
  const busy = chatBusy || chrome.busy || !!remote?.call;
  const canText = !chatUnavailable && !busy && !chrome.blocksCoreInput;
  const canVoice = canText && !!remote && voiceEnabled && allowVoiceMessages;
  const canCall = canText && !!remote && voiceEnabled && allowVoiceCalls;
  const speech = remote?.speech ?? chat.desktopSpeech;
  const remoteSpeech = remote?.speech ?? null;
  const call = remote?.call ?? null;
  const recording = remote?.recording ?? false;
  const voicePhase = remote?.voicePhase ?? "off";
  const notice = remote?.notice ?? chat.notice;
  // remote 每次渲染都是新对象，快照又直接进 BroadcastChannel；按字段记忆，
  // 只在真的变了才广播，避免主窗每次渲染都推一帧给小窗。
  const desktopSnapshot = useMemo<DesktopSnapshot>(
    () => ({
      canText,
      canVoice,
      canCall,
      busy,
      voicePhase,
      recording,
      call,
      notice,
      speech,
      visual:
        remoteSpeech && !stageVisual.talking
          ? { ...stageVisual, state: "speaking", talking: true }
          : stageVisual,
    }),
    [canText, canVoice, canCall, busy, voicePhase, recording, call, notice, speech, remoteSpeech, stageVisual],
  );
  useDesktopHost(companionAway && isConversation, desktopSnapshot, (command) => {
    if (command.type === "text") return canText && chat.sendDesktop(command.text);
    if ((command.type === "voice" || command.type === "holdStart") && !canVoice) return false;
    if (command.type === "call" && !canCall) return false;
    return remote?.handle(command) ?? false;
  });
  const calls = chat.detail.data?.calls ?? emptyCalls;
  const voicePresentation = useVoicePresentation({
    enabled: voiceEnabled,
    calls,
    playback,
  });
  const presentation = useMemo<typeof voicePresentation>(
    () => ({
      ...voicePresentation,
      renderMessage: (message) =>
        message.images?.length
          ? null
          : (voicePresentation.renderMessage?.(message) ?? null),
    }),
    [voicePresentation],
  );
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
      theme="dark"
      layout={layout}
      enabled={enabledPluginIds}
      contributions={slotContributions}
    >
      <m.div
        className={styles.workspace}
        ref={workspace}
        data-layout={layout}
        data-desktop-mode={desktopMode ?? undefined}
        data-desktop-presence={desktopPresence ?? undefined}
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
          data-mantine-color-scheme="dark"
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
          {immersive && !companionAway && (
            <div className={styles.stage} aria-hidden="true" inert>
              <CharacterStageVisualProvider value={stageVisual}>
                <PluginSlot name="chat.stage" />
              </CharacterStageVisualProvider>
            </div>
          )}
          {companionAway && immersive && !expanded && (
            <div className={styles.awayPlaceholder}>
              <span className={styles.awayCard} role="status">
                {companionName}正在桌面陪伴你
              </span>
            </div>
          )}
          {immersive && !expanded && !companionAway && (
            <button
              type="button"
              data-scene-surface
              className={styles.sceneToggle}
              aria-label={portraitOnly ? "显示聊天界面" : "隐藏聊天界面"}
              disabled={!portraitOnly && (chatBusy || chrome.busy || historyOpen)}
              onClick={(event) => {
                event.currentTarget.focus({ preventScroll: true });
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
              <div className={styles.topNav}>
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
                {desktopPresence !== null && (canGoOut || companionAway) && (
                  <Button
                    type="button"
                    variant="subtle"
                    size="compact-sm"
                    className={styles.navButton}
                    px={0}
                    title={companionAway ? "让她回到聊天" : "让她出门陪伴"}
                    onClick={() => {
                      const bridge = readDesktopBridge();
                      if (!bridge) return;
                      void (companionAway ? bridge.openMain() : bridge.enterCompanionMode());
                    }}
                  >
                    {companionAway ? "回家" : "出门"}
                  </Button>
                )}
              </div>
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
                {companionAway && (expanded || !immersive) && (
                  <span className={styles.awayStatus} role="status">桌面陪伴中</span>
                )}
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
              images={chat.images}
              onImagesChange={chat.setImages}
              imageScope={chat.imageScope}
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
                void chat.send(chat.draft, chat.images);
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
