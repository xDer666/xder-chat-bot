import {
  Alert,
  Badge,
  Button,
  Radio,
  Select,
  Skeleton,
  Textarea,
  TextInput,
} from "@mantine/core";
import { useMutation, useQuery, useQueryClient } from "@tanstack/react-query";
import {
  apiPrefix,
  contextBudgetPercents,
  defaultContextWindowTokens,
  ErrorSchema,
  maxContextWindowTokens,
  minContextWindowTokens,
  SessionSchema,
  SessionSettingsSchema,
  type ModelSettings,
  type ModelSettingsRequest,
  type PluginEntry,
  type Session,
  type SessionSettings,
} from "@xder/contracts";
import {
  useEffect,
  useLayoutEffect,
  useRef,
  useState,
  type FormEvent,
} from "react";
import { useMatch } from "react-router";
import { Array as ArraySchema, type Static, type TSchema } from "typebox";
import { Check } from "typebox/value";
import { fetchCharacterCredit, type CharacterCredit } from "../../character/live2d";
import { chatApi } from "../../chatApi";
import { companionHref } from "../../companionRoutes";
import { Icon } from "../../Icon";
import { systemPromptsApi } from "../../systemPromptsApi";
import { characterHeader } from "../scope";
import styles from "./CoreChatPanel.module.css";

/**
 * 基础对话（core-chat）插件面板：这是本应用唯一的「基础能力」入口。
 *
 * 程序本身只提供界面，能真的聊起来要靠这个插件——停用或缺失时这里的三项设置也就没人
 * 提供了。三项设置作用域不同，所以分区承载、各自保存：
 *   1. 模型接入（人物级）：GET/PUT /api/v1/model-settings（按 X-Xder-Character-Id 取人物）
 *   2. 核心提示词与分条规则（人物级）：GET/PUT /api/v1/characters/:cid/system-prompts
 *   3. 上下文窗口（会话级）：GET/PUT /api/v1/sessions/:id/settings
 *
 * 这里只用既有接口，不新增后端能力；原先散在聊天菜单里的三个弹窗由它一并接管。
 */

const minK = minContextWindowTokens / 1000;
const maxK = maxContextWindowTokens / 1000;
const defaultK = defaultContextWindowTokens / 1000;

const sessionListSchema = ArraySchema(SessionSchema);

const modelSettingsKey = (characterId: string) =>
  ["core-chat-model-settings", characterId] as const;
const promptsKey = (characterId: string) =>
  ["core-chat-system-prompts", characterId] as const;
const sessionsKey = (characterId: string) =>
  ["core-chat-sessions", characterId] as const;
const sessionSettingsKey = (characterId: string, sessionId: string) =>
  ["core-chat-session-settings", characterId, sessionId] as const;

function runeCount(text: string): number {
  return Array.from(text).length;
}

function formatClock(value?: string): string {
  if (!value) return "";
  const parsed = new Date(value);
  return Number.isNaN(parsed.getTime())
    ? ""
    : parsed.toLocaleString("zh-CN", {
        month: "numeric",
        day: "numeric",
        hour: "2-digit",
        minute: "2-digit",
      });
}

/**
 * 会话接口以 X-Xder-Character-Id 定人物，所以这里显式带上面板拿到的人物，
 * 不依赖模块级的“当前人物”，避免在别人的插件页里改到别人的会话。
 */
async function coreRequest<Schema extends TSchema>(
  path: string,
  schema: Schema,
  characterId: string,
  init?: RequestInit,
): Promise<Static<Schema>> {
  const headers = new Headers(init?.headers);
  headers.set(characterHeader, characterId);
  let response: Response;
  try {
    response = await fetch(`${apiPrefix}${path}`, {
      cache: "no-store",
      ...init,
      headers,
    });
  } catch (error) {
    if (init?.signal?.aborted) throw error;
    throw new Error("无法连接本地服务，请检查服务是否已启动。");
  }
  const value: unknown = await response.json().catch(() => undefined);
  if (!response.ok) {
    if (Check(ErrorSchema, value)) {
      throw new Error(
        response.status === 400 ? `输入有误：${value.error}` : value.error,
      );
    }
    if (response.status === 404) throw new Error("这个会话已经不在了，请重新选择。");
    throw new Error(`请求失败（${response.status}）。`);
  }
  if (!Check(schema, value)) throw new Error("服务返回了无法识别的数据。");
  return value as Static<Schema>;
}

const listSessions = (characterId: string, signal: AbortSignal) =>
  coreRequest("/sessions", sessionListSchema, characterId, { signal });

const readSessionSettings = (
  characterId: string,
  sessionId: string,
  signal: AbortSignal,
) =>
  coreRequest(
    `/sessions/${encodeURIComponent(sessionId)}/settings`,
    SessionSettingsSchema,
    characterId,
    { signal },
  );

const writeSessionSettings = (
  characterId: string,
  sessionId: string,
  settings: SessionSettings,
) =>
  coreRequest(
    `/sessions/${encodeURIComponent(sessionId)}/settings`,
    SessionSettingsSchema,
    characterId,
    {
      method: "PUT",
      headers: { "Content-Type": "application/json" },
      body: JSON.stringify(settings),
      redirect: "error",
    },
  );

const modeLabels = { mock: "演示模式", openai: "OpenAI 兼容模型" } as const;

export type CoreChatPanelProps = { characterId: string; entry: PluginEntry };

export function CoreChatPanel({ characterId, entry }: CoreChatPanelProps) {
  return (
    <div className={styles.panel}>
      <header className={styles.head}>
        <div className={styles.headText}>
          <h2 className={styles.title}>基础对话</h2>
          <p className={styles.lead}>
            本插件提供基础对话能力：模型接入、核心提示词与上下文窗口都在这里。
            停用或缺失时无法聊天——程序本身只提供界面，能力由这个插件提供。
          </p>
        </div>
      </header>

      {entry.installed === false && (
        <Alert color="red" title="基础对话插件没有安装到当前人物">
          没有它这个人物就没有可用的对话能力。官方核心插件随人物自动安装、不能卸载也不能停用；
          如果这里显示未安装，说明插件目录被改过，请重启服务让核心插件按内置清单补齐。
        </Alert>
      )}

      <ModelAccessSection characterId={characterId} />
      <PromptsSection characterId={characterId} />
      <ContextWindowSection characterId={characterId} />
      <CharacterCreditSection />
    </div>
  );
}

/**
 * 关于角色形象：只读署名块。
 *
 * 模型由作者免费配布、禁止再分发（descriptor 的 redistributable=false），授权要求
 * 界面上显示署名。舞台右下角那行小字是可看见的短署名，完整信息（模型名、作者、来源、
 * 许可全文）放在这里，数据全部来自 GET /api/v1/live2d/descriptor，代码里不写死。
 * 这块原本在「角色设置 → 角色形象」里，入口收进插件后跟着搬了过来。
 */
function CharacterCreditSection() {
  const [credit, setCredit] = useState<CharacterCredit | null>(null);
  const [phase, setPhase] = useState<"loading" | "ready" | "missing">("loading");

  useEffect(() => {
    let cancelled = false;
    void fetchCharacterCredit().then(
      (value) => {
        if (cancelled) return;
        setCredit(value);
        setPhase(value ? "ready" : "missing");
      },
      () => {
        if (!cancelled) setPhase("missing");
      },
    );
    return () => {
      cancelled = true;
    };
  }, []);

  return (
    <section className={styles.credit} aria-label="关于角色形象" aria-labelledby="core-chat-credit-heading">
      <h3 id="core-chat-credit-heading">关于角色形象</h3>
      {phase === "loading" && (
        <p className={styles.hint} role="status">
          正在读取角色形象信息…
        </p>
      )}
      {phase === "missing" && (
        <p className={styles.hint}>
          没有读到角色形象描述文件，聊天页的立绘会使用静态头像。
        </p>
      )}
      {phase === "ready" && credit !== null && (
        <>
          <dl className={styles.creditList}>
            <div className={styles.creditRow}>
              <dt className={styles.creditTerm}>模型</dt>
              <dd className={styles.creditValue}>{credit.name}</dd>
            </div>
            <div className={styles.creditRow}>
              <dt className={styles.creditTerm}>作者署名</dt>
              <dd className={styles.creditValue}>{credit.author}</dd>
            </div>
            <div className={styles.creditRow}>
              <dt className={styles.creditTerm}>来源</dt>
              <dd className={styles.creditValue}>
                {credit.source}
                {credit.sourceUrl ? (
                  <>
                    {" "}
                    <a
                      className={styles.creditLink}
                      href={credit.sourceUrl}
                      target="_blank"
                      rel="noreferrer noopener"
                    >
                      作者发布页
                    </a>
                  </>
                ) : null}
              </dd>
            </div>
            <div className={styles.creditRow}>
              <dt className={styles.creditTerm}>授权</dt>
              <dd className={styles.creditValue}>{credit.licenseText}</dd>
            </div>
          </dl>
          {credit.redistributable ? null : (
            <p className={styles.hint}>
              该模型由作者免费配布，禁止重新分发模型文件；本机只做本地加载并显示署名。
            </p>
          )}
          {credit.attributionNote ? (
            <p className={styles.hint}>{credit.attributionNote}</p>
          ) : null}
        </>
      )}
    </section>
  );
}

function SectionHead({
  title,
  scope,
  scopeHint,
  children,
}: {
  title: string;
  scope: "character" | "session";
  scopeHint: string;
  children?: React.ReactNode;
}) {
  return (
    <div className={styles.sectionHead}>
      <div className={styles.sectionText}>
        <h3>
          {title}
          <span className={styles.scopeTag} data-scope={scope}>
            {scope === "character" ? "人物级" : "会话级"}
          </span>
        </h3>
        <p>{scopeHint}</p>
      </div>
      {children}
    </div>
  );
}

/** 人物级：模型接入。每张人物卡一份，保存后只改当前人物。 */
function ModelAccessSection({ characterId }: { characterId: string }) {
  const queryClient = useQueryClient();
  const settings = useQuery({
    queryKey: modelSettingsKey(characterId),
    queryFn: ({ signal }) => chatApi.modelSettings(characterId, signal),
    staleTime: 0,
  });
  return (
    <section className={styles.section} aria-label="模型接入">
      <SectionHead
        title="模型接入"
        scope="character"
        scopeHint="人物级：只对当前人物生效，换人物就是另一份接入配置；模型服务商、地址与密钥都存在本机。"
      >
        {settings.data && (
          <Badge size="sm" variant="light" color={settings.data.mode === "openai" ? "green" : "yellow"}>
            {`当前生效：${modeLabels[settings.data.mode]}`}
          </Badge>
        )}
      </SectionHead>

      {settings.isPending && (
        <div className={styles.skeletonWrap} role="status" aria-live="polite">
          <p className={styles.note}>正在读取模型接入…</p>
          <Skeleton height={96} radius="md" />
        </div>
      )}

      {settings.isError && (
        <Alert color="red" title="读取模型接入失败" role="alert">
          {settings.error.message}
          <Button
            mt="sm"
            size="xs"
            variant="default"
            onClick={() => void settings.refetch()}
          >
            重试
          </Button>
        </Alert>
      )}

      {/* key 只按人物：保存会让缓存里的模式/模型变化，若把它们放进 key，表单会被
          重挂载，刚显示的「已保存」提示会被立刻冲掉。 */}
      {settings.data && (
        <ModelAccessForm
          key={characterId}
          characterId={characterId}
          initial={settings.data}
          onSaved={(saved) => {
            queryClient.setQueryData(modelSettingsKey(characterId), saved);
            // 聊天顶部与状态接口读的是同一份配置，保存后让它们重新取一次。
            void queryClient.invalidateQueries({ queryKey: ["status"] });
          }}
        />
      )}
    </section>
  );
}

const modelMessages = {
  editing: "",
  testing: "正在测试流式连接…",
  testFailed: "连接测试失败。请检查地址、模型名和密钥后重试。",
  tested: "连接测试成功。现在可以保存并启用。",
  saving: "正在保存并启用…",
  saveFailed: "未能确认保存结果。输入已保留，请重试。",
  saved: "配置已保存并启用，只对这个人物生效。",
};

function ModelAccessForm({
  characterId,
  initial,
  onSaved,
}: {
  characterId: string;
  initial: ModelSettings;
  onSaved: (settings: ModelSettings) => void;
}) {
  const [active, setActive] = useState(initial);
  const [mode, setMode] = useState(initial.mode);
  const [baseUrl, setBaseUrl] = useState(initial.baseUrl ?? "");
  const [model, setModel] = useState(initial.model ?? "");
  const [hasDraftKey, setHasDraftKey] = useState(false);
  const [phase, setPhase] = useState<keyof typeof modelMessages>("editing");
  const form = useRef<HTMLFormElement>(null);
  const keyInput = useRef<HTMLInputElement>(null);
  const operation = useRef<AbortController | null>(null);
  const tested = useRef(false);

  const real = mode === "openai";
  const busy =
    phase === "testing" || phase === "saving";
  const needsTest = real && phase !== "tested" && phase !== "saveFailed";
  const canSave = phase !== "saved" && !needsTest;
  const isFailure = phase === "testFailed" || phase === "saveFailed";
  const isSuccess = phase === "tested" || phase === "saved";
  const message =
    modelMessages[phase] ||
    (real
      ? "请先测试连接。测试仅发送固定示例，不发送聊天记录，也不更改配置。"
      : "演示模式使用模拟回复，不连接模型服务。");

  // 面板被切走时中止还在飞的测试/保存请求。
  useLayoutEffect(() => {
    return () => operation.current?.abort();
  }, []);

  function editDraft() {
    tested.current = false;
    setPhase("editing");
  }

  async function submit(action: "test" | "save") {
    if (operation.current || busy) return;
    if (action === "test" && !real) return;
    if (action === "save" && (!canSave || (real && !tested.current))) return;
    if (!form.current?.reportValidity()) return;

    const controller = new AbortController();
    operation.current = controller;
    // 密钥输入框不受控：请求时才读，值不进入 React 状态。
    const apiKey = real ? keyInput.current?.value.trim() : undefined;
    const request: ModelSettingsRequest = real
      ? {
          mode,
          baseUrl: baseUrl.trim(),
          model: model.trim(),
          ...(apiKey ? { apiKey } : {}),
        }
      : { mode };

    if (action === "test") tested.current = false;
    setPhase(action === "test" ? "testing" : "saving");
    try {
      if (action === "test") {
        await chatApi.testModelSettings(request, characterId, controller.signal);
        if (controller.signal.aborted) return;
        tested.current = true;
        setPhase("tested");
        return;
      }
      const saved = await chatApi.saveModelSettings(request, characterId);
      if (controller.signal.aborted) return;
      if (keyInput.current) keyInput.current.value = "";
      tested.current = false;
      setHasDraftKey(false);
      setActive(saved);
      setMode(saved.mode);
      setBaseUrl(saved.baseUrl ?? "");
      setModel(saved.model ?? "");
      setPhase("saved");
      onSaved(saved);
    } catch {
      // 错误信息可能带上提交的凭据，所以只给统一提示，不回显异常内容。
      if (!controller.signal.aborted) {
        setPhase(action === "test" ? "testFailed" : "saveFailed");
      }
    } finally {
      if (operation.current === controller) operation.current = null;
    }
  }

  function onSubmit(event: FormEvent<HTMLFormElement>) {
    event.preventDefault();
    void submit("save");
  }

  return (
    <form
      className={styles.form}
      ref={form}
      onSubmit={onSubmit}
      autoComplete="off"
    >
      <Radio.Group
        label="启用模式"
        value={mode}
        disabled={busy}
        className={styles.modeSection}
        classNames={{ label: styles.label }}
        onChange={(value) => {
          if (value !== "mock" && value !== "openai") return;
          setMode(value);
          setHasDraftKey(false);
          editDraft();
        }}
      >
        <div className={styles.modes}>
          {(["mock", "openai"] as const).map((value) => (
            <Radio
              key={value}
              value={value}
              color="var(--chat-accent)"
              className={styles.modeOption}
              classNames={{ label: styles.modeLabel }}
              label={modeLabels[value]}
            />
          ))}
        </div>
      </Radio.Group>

      {real && (
        <div className={styles.fields}>
          <div className={styles.fieldRow}>
            <TextInput
              required
              type="url"
              label="Base URL"
              placeholder="https://api.example.com/v1"
              spellCheck={false}
              disabled={busy}
              classNames={{
                label: styles.label,
                input: styles.input,
                description: styles.description,
              }}
              value={baseUrl}
              onChange={(event) => {
                setBaseUrl(event.currentTarget.value);
                editDraft();
              }}
            />
            <TextInput
              required
              pattern=".*\S.*"
              label="模型名"
              spellCheck={false}
              disabled={busy}
              classNames={{
                label: styles.label,
                input: styles.input,
                description: styles.description,
              }}
              value={model}
              onChange={(event) => {
                setModel(event.currentTarget.value);
                editDraft();
              }}
            />
          </div>
          <p className={styles.fieldHint}>HTTPS，地址填到 /v1；本机回环可用 HTTP。</p>
          <TextInput
            ref={keyInput}
            type="password"
            label="API Key（可选）"
            autoComplete="off"
            disabled={busy}
            classNames={{
              label: styles.label,
              input: styles.input,
              description: styles.description,
            }}
            description={
              active.hasApiKey && !hasDraftKey ? (
                <span className={styles.warning}>
                  已有密钥；留空保存会移除，测试不使用旧密钥。
                </span>
              ) : (
                "可选，保存在本机；留空表示不使用密钥。"
              )
            }
            onInput={(event) => {
              setHasDraftKey(Boolean(event.currentTarget.value.trim()));
              editDraft();
            }}
          />
        </div>
      )}

      <div className={styles.disclosure}>
        <span className={styles.disclosureIcon} aria-hidden="true">
          <Icon name="alert" width="16" height="16" />
        </span>
        <p>
          这是人物级的全局接入配置：只属于当前人物，其他人物互不影响。
          配置（含 API Key）保存在本机数据库，重启后仍然生效；真实模型会收到当前会话的上下文。
        </p>
      </div>
      <p
        className={styles.feedback}
        data-tone={isFailure ? "error" : isSuccess ? "success" : undefined}
        aria-live="polite"
        aria-atomic="true"
      >
        {message}
      </p>
      <div className={styles.actions} aria-busy={busy}>
        {real && (
          <Button
            type="button"
            variant="outline"
            size="sm"
            disabled={busy && phase !== "testing"}
            aria-disabled={phase === "testing"}
            onClick={() => void submit("test")}
          >
            测试连接
          </Button>
        )}
        <Button
          type="submit"
          size="sm"
          disabled={
            phase !== "saving" && phase !== "saved" && (busy || needsTest)
          }
          aria-disabled={phase === "saving" || phase === "saved"}
        >
          保存并启用
        </Button>
      </div>
    </form>
  );
}

/** 人物级：核心系统提示词 + 分条规则，接口与校验沿用系统的 system-prompts。 */
function PromptsSection({ characterId }: { characterId: string }) {
  const queryClient = useQueryClient();
  const prompts = useQuery({
    queryKey: promptsKey(characterId),
    queryFn: ({ signal }) => systemPromptsApi.get(signal, characterId),
    staleTime: 30_000,
  });
  // 草稿为 null 时跟随服务端数据；一编辑就脱离，保存成功后再回到跟随状态。
  const [core, setCore] = useState<string | null>(null);
  const [bubble, setBubble] = useState<string | null>(null);
  const [status, setStatus] = useState<{
    tone: "info" | "saved";
    text: string;
  } | null>(null);

  const data = prompts.data;
  const coreValue = core ?? data?.corePrompt ?? "";
  const bubbleValue = bubble ?? data?.bubblePrompt ?? "";
  const save = useMutation({
    mutationFn: (next: { corePrompt: string; bubblePrompt: string }) =>
      systemPromptsApi.save(next.corePrompt, next.bubblePrompt, characterId),
    onSuccess: (saved) => {
      queryClient.setQueryData(promptsKey(characterId), saved);
      setCore(null);
      setBubble(null);
      setStatus({
        tone: "saved",
        text: saved.customized
          ? "已保存。下一次回复起使用你的系统提示词。"
          : "已保存为默认文案。下一次回复起生效。",
      });
    },
  });

  const coreChars = runeCount(coreValue);
  const bubbleChars = runeCount(bubbleValue);
  const coreOver = data !== undefined && coreChars > data.maxCoreChars;
  const bubbleOver = data !== undefined && bubbleChars > data.maxBubbleChars;
  const dirty =
    data !== undefined &&
    (coreValue !== data.corePrompt || bubbleValue !== data.bubblePrompt);
  const blocked = coreOver || bubbleOver || !dirty || save.isPending;

  function restoreDefaults() {
    if (!data) return;
    setCore(data.defaults.corePrompt);
    setBubble(data.defaults.bubblePrompt);
    setStatus({ tone: "info", text: "已填入默认文案；点击「保存并应用」后才生效。" });
    if (save.isError) save.reset();
  }

  return (
    <section className={styles.section} aria-label="核心提示词与分条规则">
      <SectionHead
        title="核心提示词与分条规则"
        scope="character"
        scopeHint="人物级：只保存当前人物的表达与人格指引，对这个人物下的每个会话都一样，从下一轮对话开始生效。"
      >
        {data && (
          <span className={styles.meta}>
            {data.customized ? "已自定义" : "默认文案"}
          </span>
        )}
      </SectionHead>

      {prompts.isPending && (
        <div className={styles.skeletonWrap} role="status" aria-live="polite">
          <p className={styles.note}>正在读取核心提示词…</p>
          <Skeleton height={96} radius="md" />
          <Skeleton height={96} radius="md" />
        </div>
      )}

      {prompts.isError && (
        <Alert color="red" title="读取核心提示词失败" role="alert">
          {prompts.error.message}
          <Button
            mt="sm"
            size="xs"
            variant="default"
            onClick={() => void prompts.refetch()}
          >
            重试
          </Button>
        </Alert>
      )}

      {data && (
        <>
          <div className={styles.field}>
            <div className={styles.fieldHead}>
              <strong>核心系统提示词</strong>
              <span className={styles.count} data-over={coreOver || undefined}>
                {`${coreChars} / ${data.maxCoreChars}`}
              </span>
            </div>
            <p className={styles.hint}>
              每轮最先发送。可以清空；清空后不会发送这一层。注意：若清空，助手回复仍需遵守下方
              分条规则与隐藏的格式协议。
            </p>
            <Textarea
              aria-label="核心系统提示词"
              value={coreValue}
              onChange={(event) => {
                setCore(event.currentTarget.value);
                setStatus(null);
                if (save.isError) save.reset();
              }}
              autosize
              minRows={4}
              maxRows={14}
              classNames={{ input: styles.textarea }}
            />
          </div>

          <div className={styles.field}>
            <div className={styles.fieldHead}>
              <strong>多条文字气泡的分条规则</strong>
              <span className={styles.count} data-over={bubbleOver || undefined}>
                {`${bubbleChars} / ${data.maxBubbleChars}`}
              </span>
            </div>
            <p className={styles.hint}>
              告诉模型什么时候用双竖线分成多个文字气泡。可以自己改短或重写；留空则不发送这段规则。
              程序仍只识别顶层 || / ｜｜，不会把标点替换掉。
            </p>
            <Textarea
              aria-label="多条文字气泡的分条规则"
              value={bubbleValue}
              onChange={(event) => {
                setBubble(event.currentTarget.value);
                setStatus(null);
                if (save.isError) save.reset();
              }}
              autosize
              minRows={4}
              maxRows={18}
              classNames={{ input: styles.textarea }}
            />
          </div>

          {save.isError && (
            <Alert color="red" title="保存失败" role="alert">
              {save.error.message}
            </Alert>
          )}
          {status && (
            <p className={styles.status} data-tone={status.tone} role="status">
              {status.text}
            </p>
          )}
          {(coreOver || bubbleOver) && (
            <p className={styles.status} data-tone="error" role="alert">
              内容超过字数上限，请精简后再保存；当前不会截断或提交。
            </p>
          )}

          <div className={styles.actions}>
            {dirty && <span className={styles.unsaved}>有未保存修改</span>}
            <Button
              variant="default"
              size="sm"
              disabled={save.isPending}
              onClick={restoreDefaults}
            >
              恢复默认
            </Button>
            <Button
              size="sm"
              loading={save.isPending}
              disabled={blocked}
              onClick={() =>
                save.mutate({
                  corePrompt: coreValue,
                  bubblePrompt: bubbleValue,
                })
              }
            >
              保存并应用
            </Button>
          </div>
        </>
      )}
    </section>
  );
}

/** 会话级：上下文窗口。默认对准当前打开的会话，拿不到会话时只给说明与只读回退。 */
function ContextWindowSection({ characterId }: { characterId: string }) {
  const match = useMatch(`${companionHref}/sessions/:sessionId`);
  const currentSessionId = match?.params.sessionId ?? null;
  const sessions = useQuery({
    queryKey: sessionsKey(characterId),
    queryFn: ({ signal }) => listSessions(characterId, signal),
    staleTime: 15_000,
  });
  const [picked, setPicked] = useState<string | null>(null);

  const list: Session[] = sessions.data ?? [];
  const hasCurrent =
    currentSessionId !== null &&
    list.some((session) => session.id === currentSessionId);
  // 用户手动选过就用他选的；否则优先当前打开的会话，再否则第一个会话。
  const chosen =
    picked !== null && list.some((session) => session.id === picked)
      ? picked
      : hasCurrent
        ? currentSessionId
        : (list[0]?.id ?? null);

  const settings = useQuery({
    queryKey: sessionSettingsKey(characterId, chosen ?? "none"),
    queryFn: ({ signal }) =>
      readSessionSettings(characterId, chosen ?? "", signal),
    enabled: chosen !== null,
    staleTime: 0,
  });

  const options = list.map((session) => ({
    value: session.id,
    label: `${session.id === currentSessionId ? "打开中 · " : ""}${
      session.title.trim() || "未命名会话"
    }${formatClock(session.updatedAt) ? ` · ${formatClock(session.updatedAt)}` : ""}`.trim(),
  }));

  return (
    <section className={styles.section} aria-label="上下文窗口">
      <SectionHead
        title="上下文窗口"
        scope="session"
        scopeHint="会话级：压缩触发点、摘要长度、最近保留的原文都按这个数值算；换一个会话就是另一份数值，互不影响。"
      >
        {chosen !== null && chosen === currentSessionId && (
          <Badge size="sm" variant="light" color="green">
            打开中的会话
          </Badge>
        )}
      </SectionHead>

      {sessions.isError && (
        <Alert color="red" title="会话列表读取失败" role="alert">
          {sessions.error.message}
          <Button
            mt="sm"
            size="xs"
            variant="default"
            onClick={() => void sessions.refetch()}
          >
            重试
          </Button>
        </Alert>
      )}

      {sessions.isPending && (
        <div className={styles.skeletonWrap} role="status" aria-live="polite">
          <p className={styles.note}>正在读取会话…</p>
          <Skeleton height={58} radius="md" />
        </div>
      )}

      {sessions.isSuccess && list.length === 0 && (
        <Alert color="gray" title="还没有可以调整的会话">
          上下文窗口是按会话保存的，这个人物下现在还没有任何会话，所以没有可以改的数值。
          先去聊几句生成一个会话，再回到这里；这一节只是说明，不会写任何东西。
        </Alert>
      )}

      {list.length > 0 && chosen !== null && (
        <>
          <div className={styles.picker}>
            <Select
              label="选择会话"
              description="只有选中的这个会话会被改动。"
              data={options}
              value={chosen}
              allowDeselect={false}
              searchable={options.length > 6}
              nothingFoundMessage="没有匹配的会话"
              onChange={(value) => {
                if (value) setPicked(value);
              }}
              classNames={{
                label: styles.label,
                description: styles.description,
                input: styles.input,
              }}
            />
          </div>

          {settings.isPending && (
            <div className={styles.skeletonWrap} role="status" aria-live="polite">
              <p className={styles.note}>正在读取这个会话的上下文窗口…</p>
              <Skeleton height={72} radius="md" />
            </div>
          )}

          {settings.isError && (
            <Alert color="red" title="读取会话设置失败" role="alert">
              {settings.error.message}
              <Button
                mt="sm"
                size="xs"
                variant="default"
                onClick={() => void settings.refetch()}
              >
                重试
              </Button>
            </Alert>
          )}

          {settings.isSuccess && (
            <ContextWindowForm
              key={`${characterId}:${chosen}`}
              characterId={characterId}
              sessionId={chosen}
              initial={settings.data}
            />
          )}
        </>
      )}
    </section>
  );
}

type SavePhase = "editing" | "saving" | "saved" | "failed";

function ContextWindowForm({
  characterId,
  sessionId,
  initial,
}: {
  characterId: string;
  sessionId: string;
  initial: SessionSettings;
}) {
  const queryClient = useQueryClient();
  const [kilotokens, setKilotokens] = useState(
    String(initial.contextWindowTokens / 1000),
  );
  const [phase, setPhase] = useState<SavePhase>("editing");
  const saving = phase === "saving";
  const parsedK = Number(kilotokens);
  const tokens = Math.round(parsedK * 1000);
  const valid =
    Number.isFinite(parsedK) &&
    tokens >= minContextWindowTokens &&
    tokens <= maxContextWindowTokens;
  const percents = contextBudgetPercents;

  const save = useMutation({
    mutationFn: () =>
      writeSessionSettings(characterId, sessionId, { contextWindowTokens: tokens }),
    onSuccess: (saved) => {
      queryClient.setQueryData(sessionSettingsKey(characterId, sessionId), saved);
      setPhase("saved");
    },
    onError: () => setPhase("failed"),
  });

  const feedback =
    phase === "saving"
      ? "正在保存这个会话的设置…"
      : phase === "saved"
        ? "已保存。这个会话下一轮回复起使用新的上下文窗口设置。"
        : phase === "failed"
          ? "保存失败，输入已保留，请重试。"
          : "修改后点击保存；仅作用于选中的这个会话，不会改动聊天原文和长期记忆。";

  return (
    <form
      className={styles.form}
      autoComplete="off"
      onSubmit={(event) => {
        event.preventDefault();
        if (valid && !saving) {
          setPhase("saving");
          save.mutate();
        }
      }}
    >
      <TextInput
        required
        type="number"
        min={minK}
        max={maxK}
        step={1}
        label="上下文窗口（K tokens）"
        description={`默认 ${defaultK}K。只作用于选中的这个会话。`}
        classNames={{
          label: styles.label,
          description: styles.description,
          input: styles.input,
        }}
        disabled={saving}
        value={kilotokens}
        onChange={(event) => {
          setKilotokens(event.currentTarget.value);
          if (phase !== "editing") setPhase("editing");
        }}
      />
      <p className={styles.fieldHint}>
        {valid
          ? `达到约 ${Math.floor((tokens * percents.compressTrigger) / 100 / 1000).toLocaleString("zh-CN")}K 时后台压缩较早对话，压到约 ${Math.floor((tokens * percents.compactTarget) / 100 / 1000).toLocaleString("zh-CN")}K；最近约 ${Math.floor((tokens * percents.recentRaw) / 100 / 1000).toLocaleString("zh-CN")}K 保留原文，摘要上限 ${Math.floor((tokens * percents.summary) / 100 / 1000).toLocaleString("zh-CN")}K。记忆召回约 ${percents.memoryRecall}%，回复预留约 ${percents.outputReserve}%。`
          : `请输入 ${minK}–${maxK} 之间的整数 K tokens（默认 ${defaultK}K）。`}
      </p>
      <div className={styles.disclosure}>
        <span className={styles.disclosureIcon} aria-hidden="true">
          <Icon name="alert" width="16" height="16" />
        </span>
        <p>
          每次压缩都是后台进行，不阻塞当前回复；原始消息永久保留在本地，摘要仅用于当前上下文，
          失败时不会丢失原话。
        </p>
      </div>
      <p
        className={styles.feedback}
        data-tone={
          phase === "failed" ? "error" : phase === "saved" ? "success" : undefined
        }
        aria-live="polite"
        aria-atomic="true"
      >
        {feedback}
      </p>
      <div className={styles.actions} aria-busy={saving}>
        <Button
          type="submit"
          size="sm"
          disabled={!valid || saving || phase === "saved"}
        >
          {saving ? "保存中…" : "保存设置"}
        </Button>
      </div>
    </form>
  );
}

/** 面板同时提供默认导出，宿主用命名导入或默认导入都能接上。 */
export default CoreChatPanel;
