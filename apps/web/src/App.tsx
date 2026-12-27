import { ActionIcon, Drawer, useComputedColorScheme } from "@mantine/core";
import { useMediaQuery, useReducedMotion } from "@mantine/hooks";
import { useQuery } from "@tanstack/react-query";
import { m } from "motion/react";
import { lazy, Suspense, useEffect, useMemo, useRef, useState, type CSSProperties } from "react";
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
  BREAKPOINT_PX,
  CHAT_COLUMN_MAX_PX,
  CHAT_COLUMN_MIN_PX,
  CHAT_COLUMN_RATIO,
  ratioToPercent,
  SPLIT_DIVIDER_PX,
  STAGE_MIN_WIDTH_PX,
} from "./character/layout";
import { companionHref, sessionHref } from "./companionRoutes";

// 小世界是独立服务，只有用户真的左滑/点菜单时才下载这一层代码。
const LittleWorldLayer = lazy(() => import("./world/LittleWorld"));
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
import { companionName } from "./WhaleCompanion";
import { useChat } from "./useChat";
import styles from "./App.module.css";

const emptyCalls = [] as const;
setActiveCharacterId(DEFAULT_CHARACTER_ID);

/*
 * 双形态布局的尺寸只在 character/layout.ts 定义一次，这里写成 CSS 变量交给样式表；
 * 轨道怎么用见 App.module.css 里的 .workspace[data-layout="split"]。
 */
const layoutStyle = {
  "--chat-column-min": `${CHAT_COLUMN_MIN_PX}px`,
  "--chat-column-max": `${CHAT_COLUMN_MAX_PX}px`,
  "--chat-column-ratio": ratioToPercent(CHAT_COLUMN_RATIO),
  "--stage-min-width": `${STAGE_MIN_WIDTH_PX}px`,
} as CSSProperties;
const splitBreakpointQuery = `(min-width: ${BREAKPOINT_PX}px)`;
/** 聊天列硬下限 + 立绘最小宽度 + 分隔线：视口窄于它就降级成单栏背景态。 */
const splitRoomQuery = `(min-width: ${
  CHAT_COLUMN_MIN_PX + STAGE_MIN_WIDTH_PX + SPLIT_DIVIDER_PX
}px)`;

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
  /*
   * 清单还没到之前先按声明表放行：官方内置插件始终是启用的，若等异步结果再决定，
   * 宽屏下立绘这一栏会先塌掉再突然撑开，版面会跳。
   */
  const enabledPluginIds = useMemo(
    () =>
      plugins
        ? plugins
            .filter((plugin) => plugin.state === "active")
            .map((plugin) => plugin.id)
        : PLUGIN_SLOT_CONTRIBUTIONS.map((contribution) => contribution.plugin),
    [plugins],
  );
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
  voiceEnabled,
  allowVoiceMessages,
  allowVoiceCalls,
  voiceMicOptions,
  enabledPluginIds,
  slotContributions,
  proactiveActive,
}: {
  onOpenPlugins: () => void;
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
  const [historyOpen, setHistoryOpen] = useState(false);
  const [worldOpen, setWorldOpen] = useState(false);
  const isDesktop = useMediaQuery("(min-width: 48rem)");
  /*
   * 宽屏双栏形态：视口 ≥ BREAKPOINT_PX 且算下来放得下（聊天列 400 + 立绘 440 + 分隔线）
   * 才是「左立绘 + 右聊天」，否则单栏、立绘降级成消息区背景水印。
   * getInitialValueInEffect: false → 首帧就按真实视口渲染，宽屏不会先闪一下单栏。
   */
  const wideViewport = useMediaQuery(splitBreakpointQuery, undefined, {
    getInitialValueInEffect: false,
  });
  const roomForSplit = useMediaQuery(splitRoomQuery, undefined, {
    getInitialValueInEffect: false,
  });
  /*
   * 槽位里有内容才留位置：没有立绘插件就不该空出半屏，没有背景内容就不该铺水印。
   * 这个判断走的是声明表而不是渲染结果，所以首帧就是对的，不会先空一帧再收窄。
   */
  const hasStage = slotContributions.some((item) => item.slot === "chat.stage");
  const hasBackground = slotContributions.some(
    (item) => item.slot === "chat.background",
  );
  const splitLayout = wideViewport && roomForSplit && hasStage;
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
  // Some mobile keyboards shrink only the visual viewport, not the layout viewport.
  useEffect(() => {
    const viewport = window.visualViewport;
    const container = workspace.current;
    if (!viewport || !container || isDesktop) return;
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
  }, [isDesktop]);

  if (!entry && !newChat && !match) return <Navigate to="/" replace />;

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
      layout={splitLayout ? "split" : "stacked"}
      enabled={enabledPluginIds}
      contributions={slotContributions}
    >
      <m.div
        className={styles.workspace}
        ref={workspace}
        data-layout={splitLayout ? "split" : "stacked"}
        style={layoutStyle}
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
        {splitLayout && (
          /* 左半屏：插件注入的立绘舞台（槽位 chat.stage）。宿主只留位置，内容归插件。 */
          <div className={styles.stageColumn}>
            <PluginSlot name="chat.stage" />
          </div>
        )}
        <main className={styles.main}>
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
              <ChatMenu
                onOpenHistory={() => setHistoryOpen(true)}
                extensionItems={[
                  ...chrome.menuItems,
                  {
                    id: "little-world",
                    label: "小世界",
                    icon: "home",
                    onSelect: () => setWorldOpen(true),
                  },
                ]}
                onOpenPlugins={onOpenPlugins}
              />
            </div>
          </header>
          {/* 窄屏形态：立绘插件降级到 chat.background 槽位，铺层与顶部渐隐由 ChatPane 负责。 */}
          <ChatPane
            key={sessionId ?? "new"}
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
            onOpenWorld={() => setWorldOpen(true)}
            backdrop={
              splitLayout || !hasBackground ? undefined : (
                <PluginSlot name="chat.background" />
              )
            }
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
          {worldOpen && (
            <Suspense fallback={null}>
              <LittleWorldLayer onClose={() => setWorldOpen(false)} />
            </Suspense>
          )}
        </main>
        {chrome.overlay}
      </m.div>
    </PluginSlotsProvider>
  );
}
