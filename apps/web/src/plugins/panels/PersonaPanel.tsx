import {
  Alert,
  Badge,
  Button,
  Modal,
  Progress,
  Select,
  Skeleton,
  Switch,
  Textarea,
} from "@mantine/core";
import { useMutation, useQuery, useQueryClient } from "@tanstack/react-query";
import { apiPrefix } from "@xder/contracts";
import { useEffect, useState } from "react";
import { pluginApi, pluginCatalogKey } from "../api";
import styles from "./PersonaPanel.module.css";

/**
 * 迭代人格（iterative-persona）插件专属设置面板。
 *
 * 只用既有接口，不新增后端能力：
 *   GET  /api/v1/characters/:cid/plugins
 *        目录条目里的 config 与 diagnostics；diagnostics 由插件自身
 *        Diagnostics() 上报：人格正文、字数、字数上限、版本、更新时间、
 *        累计修改次数、最近 40 条修改记录和已挂载工具。
 *   GET  /api/v1/characters/:cid/system-prompts   宿主核心提示词与分条规则
 *   PUT  /api/v1/characters/:cid/system-prompts   保存上面那两段
 *   PUT  /api/v1/characters/:cid/plugins/iterative-persona/config
 *   PUT  /api/v1/characters/:cid/plugins/iterative-persona/enabled
 *
 * 插件没有读写人格正文的 HTTP 接口：正文只由模型通过 iterative_persona_edit
 * 工具写入，所以这里只读展示，也没有历史版本正文与回滚接口。
 */

export type PersonaPanelProps = {
  characterId: string;
  /**
   * 宿主传入的插件清单条目。除 id 外一律按可选处理：registry 里无论用哪一份
   * PluginEntry 定义，条目都能赋给这个面板。
   */
  entry: {
    id: string;
    name?: string;
    installed?: boolean;
    enabled?: boolean;
    state?: string;
    error?: string;
    config?: Record<string, unknown>;
    diagnostics?: unknown;
  };
};

type PersonaEdit = { at: string; action: string; chars: number; version: number };

type PersonaRead = {
  active: boolean;
  enabled: boolean;
  allowSelfEdit: boolean;
  content: string;
  chars: number;
  version: number;
  updatedAt: string;
  totalEdits: number;
  maxChars: number;
  recent: PersonaEdit[];
  toolAttached: boolean;
};

type ConfigDraft = { enabled: boolean; allowSelfEdit: boolean; logLevel: string };

function asRecord(value: unknown): Record<string, unknown> | null {
  return typeof value === "object" && value !== null && !Array.isArray(value)
    ? (value as Record<string, unknown>)
    : null;
}
function asText(value: unknown): string {
  return typeof value === "string" ? value : "";
}
function asCount(value: unknown): number | null {
  return typeof value === "number" && Number.isFinite(value) ? value : null;
}
function runeCount(text: string): number {
  return Array.from(text).length;
}
function formatClock(value?: string): string {
  if (!value) return "—";
  const parsed = new Date(value);
  return Number.isNaN(parsed.getTime()) ? value : parsed.toLocaleString("zh-CN");
}
function actionLabel(action: string): string {
  if (action === "replace") return "整段改写";
  if (action === "append") return "追加新认识";
  if (action === "clear") return "清空重写";
  return action ? action : "修改";
}

/** 插件自报的运行快照；每个字段都先校验再用，后端换形状也不会让面板崩掉。 */
function readPersona(diagnostics: unknown): PersonaRead | null {
  const root = asRecord(diagnostics);
  if (!root) return null;
  const persona = asRecord(root.persona);
  if (!persona) return null;
  const content = asText(persona.content);
  const recent: PersonaEdit[] = [];
  if (Array.isArray(root.recent)) {
    for (const item of root.recent) {
      const record = asRecord(item);
      if (!record) continue;
      recent.push({
        at: asText(record.at),
        action: asText(record.action),
        chars: asCount(record.chars) ?? 0,
        version: asCount(record.version) ?? 0,
      });
    }
  }
  const tools = Array.isArray(root.tools)
    ? root.tools.filter((tool): tool is string => typeof tool === "string")
    : [];
  return {
    active: root.active === true,
    enabled: root.enabled !== false,
    allowSelfEdit: root.allowSelfEdit === true,
    content,
    chars: asCount(persona.chars) ?? runeCount(content),
    version: asCount(persona.version) ?? 0,
    updatedAt: asText(persona.updatedAt),
    totalEdits: asCount(root.totalEdits) ?? 0,
    maxChars: asCount(root.maxChars) ?? 6000,
    recent,
    toolAttached: tools.length > 0,
  };
}

/** 插件配置默认值与 config.go 的 DefaultConfig 一致：两个开关默认开启。 */
function readConfig(config: Record<string, unknown> | undefined): ConfigDraft {
  const source = config ?? {};
  return {
    enabled: source.enabled !== false,
    allowSelfEdit: source.allowSelfEdit !== false,
    logLevel:
      typeof source.logLevel === "string" && source.logLevel
        ? source.logLevel
        : "info",
  };
}

const LOG_LEVELS = [
  { value: "debug", label: "调试" },
  { value: "info", label: "信息" },
  { value: "warn", label: "警告" },
  { value: "error", label: "错误" },
];

type HostPrompts = {
  corePrompt: string;
  bubblePrompt: string;
  defaults: { corePrompt: string; bubblePrompt: string };
  customized: boolean;
  updatedAt: string;
  maxCoreChars: number;
  maxBubbleChars: number;
};

const hostPromptsKey = (characterId: string) =>
  ["character-host-prompts", characterId] as const;

function readHostPrompts(value: unknown): HostPrompts | null {
  const root = asRecord(value);
  if (!root) return null;
  const defaults = asRecord(root.defaults);
  if (!defaults) return null;
  if (typeof root.corePrompt !== "string") return null;
  if (typeof root.bubblePrompt !== "string") return null;
  if (typeof defaults.corePrompt !== "string") return null;
  if (typeof defaults.bubblePrompt !== "string") return null;
  return {
    corePrompt: root.corePrompt,
    bubblePrompt: root.bubblePrompt,
    defaults: {
      corePrompt: defaults.corePrompt,
      bubblePrompt: defaults.bubblePrompt,
    },
    customized: root.customized === true,
    updatedAt: asText(root.updatedAt),
    maxCoreChars: asCount(root.maxCoreChars) ?? 8000,
    maxBubbleChars: asCount(root.maxBubbleChars) ?? 4000,
  };
}

/** 宿主系统提示词：GET 读取、PUT 保存，路径里的人物就是面板拿到的人物。 */
async function hostPromptsRequest(
  characterId: string,
  init?: RequestInit,
): Promise<HostPrompts> {
  let response: Response;
  try {
    response = await fetch(
      `${apiPrefix}/characters/${encodeURIComponent(characterId)}/system-prompts`,
      { cache: "no-store", redirect: "error", ...init },
    );
  } catch (error) {
    if (init?.signal?.aborted) throw error;
    throw new Error("无法连接本地服务，请检查服务是否已启动。");
  }
  const value: unknown = await response.json().catch(() => undefined);
  if (!response.ok) {
    const body = asRecord(value);
    const detail = body ? asText(body.error) : "";
    if (detail) {
      throw new Error(response.status === 400 ? `输入有误：${detail}` : detail);
    }
    throw new Error(`请求系统提示词失败（${response.status}）。`);
  }
  const parsed = readHostPrompts(value);
  if (!parsed) throw new Error("服务返回了无法识别的系统提示词数据。");
  return parsed;
}

const clampPercent = (part: number, whole: number) =>
  whole > 0 ? Math.min(100, Math.max(0, Math.round((part / whole) * 100))) : 0;

function Stat({
  label,
  value,
  hint,
  tone,
}: {
  label: string;
  value: string;
  hint: string;
  tone?: "ok" | "warn";
}) {
  return (
    <div className={styles.stat}>
      <span>{label}</span>
      <strong data-tone={tone}>{value}</strong>
      <small>{hint}</small>
    </div>
  );
}

export function PersonaPanel({ characterId, entry }: PersonaPanelProps) {
  const queryClient = useQueryClient();
  const catalog = useQuery({
    queryKey: pluginCatalogKey(characterId),
    queryFn: ({ signal }) => pluginApi.catalog(characterId, signal),
    // 她可能在聊天里刚刚改写了自己，面板打开期间保持新鲜。
    refetchInterval: 15_000,
  });
  const prompts = useQuery({
    queryKey: hostPromptsKey(characterId),
    queryFn: ({ signal }) => hostPromptsRequest(characterId, { signal }),
    staleTime: 30_000,
  });

  const plugin = catalog.data?.plugins.find((item) => item.id === entry.id);
  const source = plugin ?? entry;
  const installed = source.installed !== false;
  const enabled = source.enabled !== false;
  const state = source.state ?? "available";
  const startError = source.error ?? "";
  const base = readConfig(source.config);
  const persona = readPersona(source.diagnostics);

  const [draft, setDraft] = useState<ConfigDraft | null>(null);
  const [editing, setEditing] = useState(false);
  const [refreshing, setRefreshing] = useState(false);

  const current = draft ?? base;
  const dirty =
    draft !== null &&
    (draft.enabled !== base.enabled ||
      draft.allowSelfEdit !== base.allowSelfEdit ||
      draft.logLevel !== base.logLevel);
  const update = (patch: Partial<ConfigDraft>) => {
    setDraft({
      enabled: current.enabled,
      allowSelfEdit: current.allowSelfEdit,
      logLevel: current.logLevel,
      ...patch,
    });
  };

  const saveConfig = useMutation({
    mutationFn: (next: ConfigDraft) =>
      pluginApi.updateConfig(
        entry.id,
        {
          enabled: next.enabled,
          allowSelfEdit: next.allowSelfEdit,
          logLevel: next.logLevel,
        },
        characterId,
      ),
    onSuccess: (data) => {
      queryClient.setQueryData(pluginCatalogKey(characterId), data);
      setDraft(null);
    },
  });
  const toggleEnabled = useMutation({
    mutationFn: (next: boolean) => pluginApi.setEnabled(entry.id, next, characterId),
    onSuccess: (data) => {
      queryClient.setQueryData(pluginCatalogKey(characterId), data);
    },
  });

  const iterating = persona !== null && persona.active && persona.enabled;
  const statusLabel = !installed
    ? "未安装"
    : !enabled
      ? "已停用"
      : state === "error"
        ? "启动失败"
        : persona === null
          ? "未就绪"
          : iterating
            ? "迭代中"
            : "已关闭";
  const statusColor =
    statusLabel === "迭代中"
      ? "green"
      : statusLabel === "启动失败"
        ? "red"
        : statusLabel === "未安装" || statusLabel === "已停用"
          ? "gray"
          : "yellow";

  async function refresh() {
    setRefreshing(true);
    try {
      await Promise.all([catalog.refetch(), prompts.refetch()]);
    } finally {
      setRefreshing(false);
    }
  }

  const recent = persona ? [...persona.recent].reverse() : [];

  return (
    <div className={styles.panel}>
      <header className={styles.head}>
        <div className={styles.headTitle}>
          <h2>她写下的迭代人格</h2>
          <p>
            每轮对话都会作为系统提示携带。写什么、什么时候改，都由她自己决定；这里让你看见她当前写下的内容与改动痕迹。
          </p>
        </div>
        <div className={styles.headBadges}>
          <Badge variant="light" color={statusColor}>
            {statusLabel}
          </Badge>
          <Button
            size="xs"
            variant="default"
            loading={refreshing}
            onClick={() => void refresh()}
          >
            刷新
          </Button>
        </div>
      </header>

      {catalog.isError && (
        <Alert color="red" title="插件清单读取失败" role="alert">
          {catalog.error?.message ?? "无法读取插件数据。"}
        </Alert>
      )}

      {catalog.isPending && persona === null ? (
        <div className={styles.skeletonWrap} role="status" aria-live="polite">
          <p className={styles.note}>正在读取迭代人格…</p>
          <Skeleton height={96} radius="md" />
          <Skeleton height={140} radius="md" />
        </div>
      ) : !installed ? (
        <Alert color="gray" title="这个插件还没有安装到当前人物">
          安装后才会为当前人物创建她自己的迭代人格、配置与日志。安装与卸载在人物插件中心里操作，这里不替你做。
        </Alert>
      ) : !enabled ? (
        <section className={styles.section}>
          <Alert color="yellow" title="插件已停用">
            停用后不再读取她的文档，也不再作为系统提示携带；已经写下的内容仍然保存在人物插件目录里。
          </Alert>
          {toggleEnabled.isError && (
            <Alert color="red" title="启用失败" role="alert">
              {toggleEnabled.error.message}
            </Alert>
          )}
          <div className={styles.actions}>
            <Button
              size="sm"
              loading={toggleEnabled.isPending}
              onClick={() => toggleEnabled.mutate(true)}
            >
              启用插件
            </Button>
          </div>
        </section>
      ) : state === "error" ? (
        <Alert color="red" title="插件启动失败">
          {startError || "插件没能启动，读不到她的迭代人格。"}
        </Alert>
      ) : persona === null ? (
        <Alert color="yellow" title="还没读到她的迭代人格">
          插件在运行，但没有上报人格数据。点「刷新」可以重试；一直这样的话，说明插件实例没有正常启动。
        </Alert>
      ) : (
        <>
          <div className={styles.statGrid}>
            <Stat
              label="自迭代状态"
              value={iterating ? "迭代中" : "已关闭"}
              tone={iterating ? "ok" : "warn"}
              hint={
                iterating
                  ? "每轮对话都会携带这份文档"
                  : "总开关关闭时既不携带也不提供编辑工具"
              }
            />
            <Stat
              label="当前版本"
              value={`v${persona.version}`}
              hint={`最近修改 ${formatClock(persona.updatedAt)}`}
            />
            <Stat
              label="人格字数"
              value={`${persona.chars} / ${persona.maxChars}`}
              hint="上限由程序控制，超出会被拒绝而不是截断"
            />
            <Stat
              label="模型自我编辑"
              value={persona.allowSelfEdit ? "可以改写" : "只读"}
              tone={persona.allowSelfEdit ? undefined : "warn"}
              hint={
                persona.allowSelfEdit
                  ? persona.toolAttached
                    ? "已挂载 iterative_persona_edit"
                    : "配置允许，但工具没有挂载"
                  : "工具未挂载，她只能遵循现有内容"
              }
            />
          </div>
          <Progress
            className={styles.meter}
            size="sm"
            radius="xl"
            value={clampPercent(persona.chars, persona.maxChars)}
            aria-label="迭代人格字数占用"
          />

          {!iterating && (
            <Alert color="yellow" title="迭代人格总开关已关闭">
              现在不会把这份文档带进对话，也不会给她编辑工具。文档本身还在，重新打开开关就能继续用。
              <Button
                mt="sm"
                size="xs"
                variant="default"
                loading={saveConfig.isPending}
                onClick={() => saveConfig.mutate({ ...current, enabled: true })}
              >
                现在启用
              </Button>
            </Alert>
          )}

          <Alert color={iterating ? "blue" : "gray"} title="这是她自己写下的人格">
            性格、情绪反应、习惯、底线与原则、偏好和相处方式，都由她自己决定记什么、改什么。这里不记录她的思考过程，也不代表她能获得新工具、新权限或覆盖更上层的安全约束。
          </Alert>

          <section className={styles.section}>
            <div className={styles.sectionHead}>
              <div className={styles.sectionText}>
                <h3>当前迭代人格</h3>
                <p>
                  {`v${persona.version} · ${persona.chars} / ${persona.maxChars} 字 · ${formatClock(persona.updatedAt)}`}
                </p>
              </div>
            </div>
            {persona.content ? (
              <pre className={styles.document}>{persona.content}</pre>
            ) : (
              <p className={styles.empty}>
                她还没有写下任何内容。写不写、什么时候写、写什么，都由她自己决定；等她调用编辑工具后，正文会出现在这里。
              </p>
            )}
            <p className={styles.note}>
              面板只读展示；正文只由她自己调用 iterative_persona_edit 写入，这里没有替她改写的入口。
            </p>
          </section>

          <section className={styles.section}>
            <div className={styles.sectionHead}>
              <div className={styles.sectionText}>
                <h3>迭代记录</h3>
                <p>
                  {`累计 ${persona.totalEdits} 次修改；记录只有时间、方式、字数与版本号，不含正文，也没有历史版本正文与回滚接口。`}
                </p>
              </div>
            </div>
            {recent.length > 0 ? (
              <ol className={styles.history} aria-label="迭代人格修改记录">
                {recent.map((record, index) => (
                  <li key={`${record.version}-${record.at}-${index}`}>
                    <time>{formatClock(record.at)}</time>
                    <Badge size="xs" variant="light">
                      {actionLabel(record.action)}
                    </Badge>
                    <span>{`v${record.version} · ${record.chars} 字`}</span>
                  </li>
                ))}
              </ol>
            ) : (
              <p className={styles.empty}>她还没有修改过自己的迭代人格。</p>
            )}
          </section>

          <section className={styles.section}>
            <div className={styles.sectionHead}>
              <div className={styles.sectionText}>
                <h3>插件开关</h3>
                <p>
                  保存后插件会按新配置重新加载；她写下的文档保存在人物插件目录里，重新加载与停用都不会删除。
                </p>
              </div>
              <span className={styles.meta}>
                {dirty ? "有未保存修改" : "保存后立即生效"}
              </span>
            </div>
            <div className={styles.switchList}>
              <Switch
                checked={current.enabled}
                onChange={(event) =>
                  update({ enabled: event.currentTarget.checked })
                }
                label="启用迭代人格"
                description="总开关。关闭后不再携带这份文档，也不提供编辑工具；文档本身会保留。"
              />
              <Switch
                checked={current.allowSelfEdit}
                onChange={(event) =>
                  update({ allowSelfEdit: event.currentTarget.checked })
                }
                label="允许模型自我编辑"
                description="关闭后仍携带当前文档，但她不能再调用 iterative_persona_edit 改写，只能遵循现有内容。"
              />
              <Select
                label="日志级别"
                description="只影响插件日志的详细程度，不影响她写下的内容。"
                data={LOG_LEVELS}
                value={current.logLevel}
                allowDeselect={false}
                onChange={(value) => update({ logLevel: value ?? "info" })}
              />
            </div>
            {saveConfig.isError && (
              <Alert color="red" title="保存失败" role="alert">
                {saveConfig.error.message}
              </Alert>
            )}
            <div className={styles.actions}>
              <Button
                variant="default"
                size="sm"
                disabled={!dirty || saveConfig.isPending}
                onClick={() => setDraft(null)}
              >
                放弃修改
              </Button>
              <Button
                size="sm"
                loading={saveConfig.isPending}
                disabled={!dirty || saveConfig.isPending}
                onClick={() => saveConfig.mutate(current)}
              >
                保存开关
              </Button>
            </div>
          </section>
        </>
      )}

      <section className={styles.section}>
        <div className={styles.sectionHead}>
          <div className={styles.sectionText}>
            <h3>宿主提示词（不属于本插件）</h3>
            <p>
              每轮对话还会先收到宿主的这两段提示。它们保存在人物数据里，属于宿主而不是插件，通常从聊天菜单的「系统提示词」维护。
            </p>
          </div>
          <Button size="xs" variant="default" onClick={() => setEditing(true)}>
            编辑
          </Button>
        </div>
        {prompts.isPending ? (
          <Skeleton height={72} radius="md" />
        ) : prompts.isError ? (
          <Alert color="red" title="读取失败" role="alert">
            {prompts.error.message}
          </Alert>
        ) : prompts.data ? (
          <>
            <details className={styles.details}>
              <summary>
                {`核心系统提示词 · ${runeCount(prompts.data.corePrompt)} / ${prompts.data.maxCoreChars} 字`}
                {prompts.data.customized ? " · 已自定义" : " · 默认文案"}
              </summary>
              <pre>
                {prompts.data.corePrompt || "（已清空，这一层不会发送。）"}
              </pre>
            </details>
            <details className={styles.details}>
              <summary>
                {`多条文字气泡的分条规则 · ${runeCount(prompts.data.bubblePrompt)} / ${prompts.data.maxBubbleChars} 字`}
              </summary>
              <pre>
                {prompts.data.bubblePrompt || "（已清空，这一段不会发送。）"}
              </pre>
            </details>
            <p className={styles.note}>
              实际拼装是：先发宿主的核心系统提示词，然后是记忆召回与上下文摘要（有就发），接着是更早的对话，最后在她这一轮消息之前插入一段系统指引——各个插件的提示段按自己的顺序拼在一起，迭代人格是其中顺序 60 的那一段，你改过的分条规则也在这一段里。拼装后的完整提示词没有查询接口，所以这里只能逐段看到内容。
            </p>
          </>
        ) : null}
      </section>

      <HostPromptEditor
        characterId={characterId}
        opened={editing}
        onClose={() => setEditing(false)}
      />
    </div>
  );
}

/** 宿主提示词编辑器：和聊天菜单里的「系统提示词」是同一份内容、同一个接口。 */
function HostPromptEditor({
  characterId,
  opened,
  onClose,
}: {
  characterId: string;
  opened: boolean;
  onClose: () => void;
}) {
  const queryClient = useQueryClient();
  const prompts = useQuery({
    queryKey: hostPromptsKey(characterId),
    queryFn: ({ signal }) => hostPromptsRequest(characterId, { signal }),
    staleTime: 30_000,
    enabled: opened,
  });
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
      hostPromptsRequest(characterId, {
        method: "PUT",
        headers: { "Content-Type": "application/json" },
        body: JSON.stringify(next),
      }),
    onSuccess: (saved) => {
      queryClient.setQueryData(hostPromptsKey(characterId), saved);
      setCore(null);
      setBubble(null);
      setStatus({
        tone: "saved",
        text: saved.customized
          ? "已保存，下一次回复起使用你的提示词。"
          : "已保存为默认文案，下一次回复起生效。",
      });
    },
  });
  useEffect(() => {
    if (opened) return;
    setCore(null);
    setBubble(null);
    setStatus(null);
    save.reset();
  }, [opened]);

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
    setStatus({ tone: "info", text: "已填入默认文案；保存后生效。" });
  }

  return (
    <Modal
      opened={opened}
      onClose={() => {
        if (!save.isPending) onClose();
      }}
      title="编辑宿主提示词"
      centered
      size="lg"
      closeOnClickOutside={!dirty}
      closeOnEscape={!save.isPending}
    >
      <div className={styles.editor}>
        <p className={styles.hint}>
          这里和聊天菜单的「系统提示词」改的是同一份内容。回复 JSON、语音朗读、工具与安全协议由程序自动附加，不在这里显示；只影响当前人物。
        </p>
        {prompts.isPending ? (
          <p className={styles.note}>正在读取系统提示词…</p>
        ) : prompts.isError ? (
          <Alert color="red" title="读取失败" role="alert">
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
        ) : data ? (
          <>
            <div className={styles.field}>
              <div className={styles.fieldHead}>
                <strong>核心系统提示词</strong>
                <span className={styles.count} data-over={coreOver || undefined}>
                  {`${coreChars} / ${data.maxCoreChars}`}
                </span>
              </div>
              <p className={styles.hint}>
                每轮最先发送。可以清空，清空后这一层不发送；她自己的迭代人格是另一段，不在这里。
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
                maxRows={12}
              />
            </div>
            <div className={styles.field}>
              <div className={styles.fieldHead}>
                <strong>多条文字气泡的分条规则</strong>
                <span
                  className={styles.count}
                  data-over={bubbleOver || undefined}
                >
                  {`${bubbleChars} / ${data.maxBubbleChars}`}
                </span>
              </div>
              <p className={styles.hint}>
                告诉模型什么时候用双竖线分成多条气泡。留空则不发送这段规则，程序仍然只识别顶层的 ||。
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
                maxRows={14}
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
                内容超过字数上限，请精简后再保存；不会截断也不会提交。
              </p>
            )}
            <div className={styles.actions}>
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
                  save.mutate({ corePrompt: coreValue, bubblePrompt: bubbleValue })
                }
              >
                保存并应用
              </Button>
            </div>
          </>
        ) : null}
      </div>
    </Modal>
  );
}

/** 面板同时提供默认导出，宿主用命名导入或默认导入都能接上。 */
export default PersonaPanel;
