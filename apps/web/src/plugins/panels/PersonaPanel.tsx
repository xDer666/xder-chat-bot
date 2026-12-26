import { Alert, Select, Switch } from "@mantine/core";
import { useMutation, useQueryClient } from "@tanstack/react-query";
import { useRef } from "react";
import { pluginApi, pluginCatalogKey } from "../api";
import { QPanelFormActions, usePanelConfigDraft } from "../../ui/PanelPrimitives";
import { PERSONA_KEYS as CONFIG_KEYS } from "./panelFields";
import ui from "./Panel.module.css";
import styles from "./PersonaPanel.module.css";
import type { PluginPanelProps } from "./registry";

export type PersonaPanelProps = PluginPanelProps;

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
  if (action === "clear") return "清空";
  return action ? action : "修改";
}

// 正文只由人物自己修改，面板读取宿主目录里的快照，不单独请求。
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
  return {
    active: root.active === true,
    enabled: root.enabled !== false,
    allowSelfEdit: root.allowSelfEdit === true,
    content,
    chars: asCount(persona.chars) ?? runeCount(content),
    version: asCount(persona.version) ?? 0,
    updatedAt: asText(persona.updatedAt),
    totalEdits: asCount(root.totalEdits) ?? recent.length,
    maxChars: asCount(root.maxChars) ?? 6000,
    recent: recent.reverse(),
    toolAttached: Array.isArray(root.tools) && root.tools.includes("iterative_persona_edit"),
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

function PersonaDocument({ persona }: { persona: PersonaRead }) {
  const inUse = persona.active && persona.enabled;
  return (
    <section className={ui.section} aria-label="当前迭代人格">
      <div className={ui.head}>
        <h3>当前迭代人格</h3>
        <span className={ui.count}>
          {persona.chars} / {persona.maxChars} 字
        </span>
      </div>
      {!inUse ? (
        <p className={ui.note}>目前不会在对话中使用或改写这份内容。</p>
      ) : !persona.allowSelfEdit ? (
        <p className={ui.note}>她会在对话中使用这份内容，但不能改写。</p>
      ) : !persona.toolAttached ? (
        <p className={ui.note} data-tone="error">
          已允许自我编辑，但编辑工具暂时不可用。
        </p>
      ) : null}
      {persona.content ? (
        <pre className={styles.document}>{persona.content}</pre>
      ) : (
        <p className={ui.note}>她还没有写下自己的想法。</p>
      )}
      <details className={ui.details}>
        <summary>修改记录 · 共 {persona.totalEdits} 次</summary>
        <p className={ui.note}>
          当前版本 v{persona.version}
          {persona.updatedAt && ` · 更新于 ${formatClock(persona.updatedAt)}`}
        </p>
        {persona.recent.length > 0 ? (
          <>
            <ol className={`${ui.records} ${styles.history}`} aria-label="迭代人格修改记录">
              {persona.recent.map((record, index) => (
                <li key={`${record.version}-${record.at}-${index}`} className={ui.inline}>
                  <time dateTime={record.at}>{formatClock(record.at)}</time>
                  <span>{actionLabel(record.action)}</span>
                  <span>v{record.version} · {record.chars} 字</span>
                </li>
              ))}
            </ol>
            <p className={ui.note}>只记录修改信息，不保留旧版正文。</p>
          </>
        ) : (
          <p className={ui.note}>暂无修改记录。</p>
        )}
      </details>
    </section>
  );
}

export function PersonaPanel({ characterId, entry }: PersonaPanelProps) {
  const queryClient = useQueryClient();
  const submitting = useRef(false);
  const saved = readConfig(entry.config);
  const form = usePanelConfigDraft(saved, CONFIG_KEYS);
  const { current, changes, dirty } = form;
  const logLevel = entry.configSchema.find((field) => field.key === "logLevel");
  const persona = readPersona(entry.diagnostics);
  const save = useMutation({
    mutationFn: (patch: Partial<ConfigDraft>) =>
      pluginApi.updateConfig(entry.id, patch, characterId),
    onSuccess: async (catalog) => {
      const queryKey = pluginCatalogKey(catalog.characterId);
      // 先停掉保存前发出的目录读取，避免旧快照覆盖保存回执。
      await queryClient.cancelQueries({ queryKey, exact: true });
      queryClient.setQueryData(queryKey, catalog);
      form.undo();
    },
    onSettled: () => {
      submitting.current = false;
    },
  });

  function update(values: Partial<ConfigDraft>) {
    save.reset();
    form.update(values);
  }

  function restoreDefaults() {
    const defaults = Object.fromEntries(
      entry.configSchema.map((field) => [field.key, field.default]),
    );
    form.restoreDefaults(readConfig(defaults));
  }

  function submit() {
    if (!dirty || submitting.current || save.isPending) return;
    submitting.current = true;
    save.mutate(changes);
  }

  return (
    <div className={ui.panel}>
      <section className={ui.section} aria-label="迭代人格设置" aria-busy={save.isPending}>
        <div className={ui.switches}>
          <Switch
            labelPosition="left"
            label="启用迭代人格"
            description="对话时带上她写的自我描述，关闭后保留正文。"
            checked={current.enabled}
            disabled={save.isPending}
            onChange={(event) => update({ enabled: event.currentTarget.checked })}
          />
          <Switch
            labelPosition="left"
            label="允许模型自我编辑"
            description="她可以补充、改写或清空自己的描述。"
            checked={current.allowSelfEdit}
            disabled={save.isPending}
            onChange={(event) => update({ allowSelfEdit: event.currentTarget.checked })}
          />
        </div>
        <details className={ui.details}>
          <summary>日志设置</summary>
          <Select
            label="日志级别"
            data={logLevel?.options}
            value={current.logLevel}
            allowDeselect={false}
            disabled={save.isPending}
            onChange={(value) => {
              if (value) update({ logLevel: value });
            }}
          />
        </details>
        {save.isError && (
          <Alert color="red" title="保存失败" role="alert">
            {save.error.message}
          </Alert>
        )}
        <QPanelFormActions
          dirty={dirty}
          pending={save.isPending}
          status={
            save.isPending
              ? "正在保存…"
              : dirty
                ? "有未保存的修改"
                : save.isSuccess && "已保存"
          }
          onRestoreDefaults={restoreDefaults}
          onUndo={() => update(saved)}
          onSave={submit}
        />
      </section>
      {persona ? (
        <PersonaDocument persona={persona} />
      ) : entry.enabled && entry.state !== "error" ? (
        <p className={ui.note}>暂时读不到她的迭代人格，请刷新后重试。</p>
      ) : (
        <p className={ui.note}>插件未运行，设置会在启动后生效。</p>
      )}
    </div>
  );
}

export default PersonaPanel;
