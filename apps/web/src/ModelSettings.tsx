import { Button, Checkbox, Loader, Modal, Radio, TextInput } from "@mantine/core";
import type { ButtonProps } from "@mantine/core";
import { useReducedMotion } from "@mantine/hooks";
import { useQueryClient } from "@tanstack/react-query";
import { m } from "motion/react";
import type {
  ModelSettings as Settings,
  ModelSettingsRequest,
} from "@xder/contracts";
import {
  useEffect,
  useLayoutEffect,
  useRef,
  useState,
  type FormEvent,
} from "react";
import { chatApi } from "./chatApi";
import { Icon } from "./Icon";
import { DEFAULT_CHARACTER_ID } from "./plugins/scope";
import styles from "./ModelSettings.module.css";

const statusQuery = { queryKey: ["status"], exact: true } as const;
const fieldEase: [number, number, number, number] = [0.22, 1, 0.36, 1];
const modeLabels = { mock: "演示模式", openai: "OpenAI 兼容模型" } as const;
const primaryVars: ButtonProps["vars"] = () => ({
  root: {
    "--button-bg": "var(--chat-accent)",
    "--button-hover": "var(--chat-accent-hover)",
    "--button-color": "var(--chat-accent-ink)",
  },
});
const secondaryVars: ButtonProps["vars"] = () => ({
  root: {
    "--button-bg": "var(--chat-surface)",
    "--button-hover": "var(--chat-accent-soft)",
    "--button-color": "var(--chat-accent)",
    "--button-bd": "1px solid var(--chat-line)",
  },
});

export function ModelSettings({
  opened,
  onClose,
  characterId = DEFAULT_CHARACTER_ID,
}: {
  opened: boolean;
  onClose: () => void;
  /** 模型接入按人物卡保存，调用方必须交代是替哪个人物改。 */
  characterId?: string;
}) {
  const reduceMotion = useReducedMotion();
  const queryClient = useQueryClient();
  const saveInFlight = useRef(false);
  const [saving, setSaving] = useState(false);

  async function save(settings: ModelSettingsRequest) {
    if (saveInFlight.current) return;
    saveInFlight.current = true;
    setSaving(true);
    try {
      return await chatApi.saveModelSettings(settings, characterId);
    } finally {
      // Even if the receipt was lost, the runtime may have applied the PUT.
      void queryClient.cancelQueries(statusQuery).then(() => {
        void queryClient.invalidateQueries(statusQuery);
      });
      saveInFlight.current = false;
      setSaving(false);
    }
  }

  return (
    <Modal
      opened={opened}
      onClose={() => {
        if (!saveInFlight.current) onClose();
      }}
      title="模型配置"
      size="34rem"
      xOffset="0.75rem"
      yOffset="0.75rem"
      centered
      closeOnClickOutside={false}
      closeOnEscape={!saving}
      closeButtonProps={{ "aria-label": "关闭模型配置", disabled: saving }}
      transitionProps={{ transition: "pop", duration: reduceMotion ? 0 : 220 }}
      classNames={{
        inner: styles.inner,
        content: styles.content,
        header: styles.header,
        title: styles.title,
        body: styles.body,
        close: styles.close,
      }}
    >
      {opened && (
        <SettingsContent save={save} saving={saving} characterId={characterId} />
      )}
    </Modal>
  );
}

interface SaveProps {
  save: (request: ModelSettingsRequest) => Promise<Settings | undefined>;
  saving: boolean;
  characterId: string;
}

type LoadState =
  | { phase: "loading" }
  | { phase: "error" }
  | { phase: "ready"; settings: Settings };

function SettingsContent({ characterId, ...props }: SaveProps) {
  const [attempt, setAttempt] = useState(0);
  const [load, setLoad] = useState<LoadState>({ phase: "loading" });

  useEffect(() => {
    const controller = new AbortController();
    void chatApi.modelSettings(characterId, controller.signal).then(
      (settings) => {
        if (!controller.signal.aborted) setLoad({ phase: "ready", settings });
      },
      () => {
        if (!controller.signal.aborted) setLoad({ phase: "error" });
      },
    );
    return () => controller.abort();
  }, [attempt, characterId]);

  if (load.phase === "ready") {
    return (
      <SettingsForm initial={load.settings} characterId={characterId} {...props} />
    );
  }

  return (
    <div className={styles.loadState}>
      {load.phase === "loading" ? (
        <p className={styles.loading} role="status">
          <Loader size="xs" color="var(--chat-accent)" aria-hidden="true" />
          正在读取当前配置…
        </p>
      ) : (
        <>
          <p role="alert" className={styles.loadError}>
            无法读取模型配置。请确认本地服务已启动，再重试。
          </p>
          <Button
            className={`${styles.button} ${styles.secondary}`}
            variant="outline"
            vars={secondaryVars}
            onClick={() => {
              setLoad({ phase: "loading" });
              setAttempt((value) => value + 1);
            }}
          >
            重试
          </Button>
        </>
      )}
    </div>
  );
}

const messages = {
  editing: "",
  testing: "正在测试流式连接…",
  testFailed: "连接测试失败。请检查地址、模型名和密钥后重试。",
  tested: "连接测试成功。现在可以保存并启用。",
  saving: "正在保存并启用…",
  saveFailed: "未能确认保存结果。输入已保留，请重试。",
  saved: "配置已保存并启用。",
};

const fieldClasses = {
  label: styles.label,
  input: styles.input,
  description: styles.description,
};

function SettingsForm({
  initial,
  save,
  saving,
  characterId,
}: SaveProps & { initial: Settings }) {
  const [active, setActive] = useState(initial);
  const [mode, setMode] = useState(initial.mode);
  const [baseUrl, setBaseUrl] = useState(initial.baseUrl ?? "");
  const [model, setModel] = useState(initial.model ?? "");
  const [hasDraftKey, setHasDraftKey] = useState(false);
  // 留空默认沿用已存密钥；只有显式勾选才清除。
  const [clearKey, setClearKey] = useState(false);
  const [phase, setPhase] = useState<keyof typeof messages>("editing");
  const form = useRef<HTMLFormElement>(null);
  const keyInput = useRef<HTMLInputElement>(null);
  const operation = useRef<AbortController | null>(null);
  const tested = useRef(false);

  const real = mode === "openai";
  const busy = saving || phase === "testing" || phase === "saving";
  const needsTest = real && phase !== "tested" && phase !== "saveFailed";
  const canSave = phase !== "saved" && !needsTest;
  const isFailure = phase === "testFailed" || phase === "saveFailed";
  const isSuccess = phase === "tested" || phase === "saved";
  const message =
    messages[phase] ||
    (real
      ? "请先测试连接。测试仅发送固定示例，不发送聊天记录，也不更改配置。"
      : "演示模式使用模拟回复，不连接模型服务。");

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
    // The password input is uncontrolled; only the request reads its value.
    const apiKey = real ? keyInput.current?.value.trim() : undefined;
    const request: ModelSettingsRequest = real
      ? {
          mode,
          baseUrl: baseUrl.trim(),
          model: model.trim(),
          ...(clearKey ? { apiKey: "" } : apiKey ? { apiKey } : {}),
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
      } else {
        const settings = await save(request);
        if (controller.signal.aborted) return;
        if (!settings) {
          setPhase("saveFailed");
          return;
        }
        if (keyInput.current) keyInput.current.value = "";
        tested.current = false;
        setHasDraftKey(false);
        setClearKey(false);
        setActive(settings);
        setMode(settings.mode);
        setBaseUrl(settings.baseUrl ?? "");
        setModel(settings.model ?? "");
        setPhase("saved");
      }
    } catch {
      // Never show or log errors that could include submitted credentials.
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
      <div className={styles.current} data-mode={active.mode}>
        <span>当前生效</span>
        <strong>{modeLabels[active.mode]}</strong>
      </div>
      <Radio.Group
        label="启用模式"
        value={mode}
        disabled={busy}
        className={styles.modeSection}
        classNames={{ label: styles.sectionLabel }}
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
        <m.div
          className={styles.fields}
          initial={{ opacity: 0, y: 8 }}
          animate={{ opacity: 1, y: 0 }}
          transition={{ duration: 0.24, ease: fieldEase }}
        >
          <div className={styles.fieldRow}>
            <TextInput
              required
              type="url"
              label="Base URL"
              placeholder="https://api.example.com/v1"
              spellCheck={false}
              disabled={busy}
              classNames={fieldClasses}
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
              classNames={fieldClasses}
              value={model}
              onChange={(event) => {
                setModel(event.currentTarget.value);
                editDraft();
              }}
            />
          </div>
          <p className={styles.fieldHint}>
            HTTPS，地址填到 /v1；本机回环可用 HTTP。
          </p>
          <TextInput
            ref={keyInput}
            type="password"
            label="API Key（可选）"
            autoComplete="off"
            disabled={busy || clearKey}
            classNames={fieldClasses}
            description={
              active.hasApiKey && !hasDraftKey
                ? "已有密钥；留空保存会沿用它，测试也用它，不必重填。"
                : "可选，保存在本机；留空表示不使用密钥。"
            }
            onInput={(event) => {
              setHasDraftKey(Boolean(event.currentTarget.value.trim()));
              editDraft();
            }}
          />
          {active.hasApiKey && (
            <Checkbox
              label="清除已保存的密钥"
              checked={clearKey}
              disabled={busy}
              onChange={(event) => {
                setClearKey(event.currentTarget.checked);
                editDraft();
              }}
            />
          )}
        </m.div>
      )}
      <div className={styles.disclosure}>
        <span className={styles.disclosureIcon} aria-hidden="true">
          <Icon name="alert" width="16" height="16" />
        </span>
        <p>
          配置（含 API Key）保存在本机 SQLite，重启后仍然生效。真实模型会收到当前会话的上下文。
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
            vars={secondaryVars}
            className={`${styles.button} ${styles.secondary}`}
            disabled={busy && phase !== "testing"}
            aria-disabled={phase === "testing"}
            onClick={() => void submit("test")}
          >
            测试连接
          </Button>
        )}
        <Button
          type="submit"
          vars={primaryVars}
          className={`${styles.button} ${styles.primary}`}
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
