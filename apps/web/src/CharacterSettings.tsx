import { Button, Loader, Modal, TextInput } from "@mantine/core";
import type { ButtonProps } from "@mantine/core";
import { useReducedMotion } from "@mantine/hooks";
import {
  contextBudgetPercents,
  defaultContextWindowTokens,
  maxContextWindowTokens,
  minContextWindowTokens,
  type SessionSettings,
} from "@xder/contracts";
import { useEffect, useRef, useState, type FormEvent } from "react";
import { fetchCharacterCredit, type CharacterCredit } from "./character/live2d";
import { chatApi } from "./chatApi";
import { Icon } from "./Icon";
import styles from "./ModelSettings.module.css";

const minK = minContextWindowTokens / 1000;
const maxK = maxContextWindowTokens / 1000;
const defaultK = defaultContextWindowTokens / 1000;
const primaryVars: ButtonProps["vars"] = () => ({
  root: {
    "--button-bg": "var(--chat-accent)",
    "--button-hover": "var(--chat-accent-hover)",
    "--button-color": "var(--chat-accent-ink)",
  },
});
const fieldClasses = {
  label: styles.label,
  input: styles.input,
  description: styles.description,
};

type LoadState =
  | { phase: "loading" }
  | { phase: "error" }
  | { phase: "ready"; settings: SessionSettings };

export function CharacterSettings({
  opened,
  sessionId,
  onClose,
}: {
  opened: boolean;
  sessionId: string | null;
  onClose: () => void;
}) {
  const reduceMotion = useReducedMotion();
  const [attempt, setAttempt] = useState(0);
  const [load, setLoad] = useState<LoadState>({ phase: "loading" });
  const saving = useRef(false);

  useEffect(() => {
    if (!opened || !sessionId) return;
    const controller = new AbortController();
    setLoad({ phase: "loading" });
    void chatApi.sessionSettings(sessionId, controller.signal).then(
      (settings) => {
        if (!controller.signal.aborted) setLoad({ phase: "ready", settings });
      },
      () => {
        if (!controller.signal.aborted) setLoad({ phase: "error" });
      },
    );
    return () => controller.abort();
  }, [attempt, opened, sessionId]);

  return (
    <Modal
      opened={opened && sessionId !== null}
      onClose={() => {
        if (!saving.current) onClose();
      }}
      title="角色设置"
      size="34rem"
      xOffset="0.75rem"
      yOffset="0.75rem"
      centered
      closeOnClickOutside={false}
      closeOnEscape={!saving.current}
      closeButtonProps={{ "aria-label": "关闭角色设置" }}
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
      {opened && sessionId !== null && load.phase === "ready" && (
        <CharacterSettingsForm
          key={sessionId}
          sessionId={sessionId}
          initial={load.settings}
          savingRef={saving}
        />
      )}
      {opened && sessionId !== null && load.phase === "loading" && (
        <div className={styles.loadState}>
          <p className={styles.loading} role="status">
            <Loader size="xs" color="var(--chat-accent)" aria-hidden="true" />
            正在读取角色设置…
          </p>
        </div>
      )}
      {opened && sessionId !== null && load.phase === "error" && (
        <div className={styles.loadState}>
          <p role="alert" className={styles.loadError}>
            无法读取角色设置。请确认本地服务已启动，再重试。
          </p>
          <Button
            variant="outline"
            className={`${styles.button} ${styles.secondary}`}
            onClick={() => setAttempt((value) => value + 1)}
          >
            重试
          </Button>
        </div>
      )}
      {opened && sessionId !== null && <CharacterPortraitSection />}
    </Modal>
  );
}

function CharacterSettingsForm({
  sessionId,
  initial,
  savingRef,
}: {
  sessionId: string;
  initial: SessionSettings;
  savingRef: { current: boolean };
}) {
  const [kilotokens, setKilotokens] = useState(
    String(initial.contextWindowTokens / 1000),
  );
  const [phase, setPhase] = useState<"editing" | "saving" | "saved" | "failed">(
    "editing",
  );
  const saving = phase === "saving";
  const parsedK = Number(kilotokens);
  const tokens = Math.round(parsedK * 1000);
  const valid =
    Number.isFinite(parsedK) &&
    tokens >= minContextWindowTokens &&
    tokens <= maxContextWindowTokens;
  const percents = contextBudgetPercents;
  const feedback =
    phase === "saving"
      ? "正在保存角色设置…"
      : phase === "saved"
        ? "已保存。此角色下一轮回复起使用新的上下文窗口设置。"
        : phase === "failed"
          ? "保存失败，输入已保留，请重试。"
          : "修改后点击保存；仅作用于当前角色的会话，不会改动聊天原文和长期记忆。";

  async function submit(event: FormEvent<HTMLFormElement>) {
    event.preventDefault();
    if (!valid || savingRef.current) return;
    savingRef.current = true;
    setPhase("saving");
    try {
      await chatApi.saveSessionSettings(sessionId, {
        contextWindowTokens: tokens,
      });
      // The API response is validated by chatApi. Keep the saved value visible
      // even if the caller closes the modal immediately afterwards.
      setPhase("saved");
    } catch {
      setPhase("failed");
    } finally {
      savingRef.current = false;
    }
  }

  return (
    <form className={styles.form} onSubmit={submit} autoComplete="off">
      <div className={styles.fields}>
        <TextInput
          required
          type="number"
          min={minK}
          max={maxK}
          step={1}
          label="上下文窗口（K tokens）"
          description={`默认 ${defaultK}K。此数值只属于当前角色会话。`}
          classNames={fieldClasses}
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
      </div>
      <div className={styles.disclosure}>
        <span className={styles.disclosureIcon} aria-hidden="true">
          <Icon name="alert" width="16" height="16" />
        </span>
        <p>
          每次压缩都是后台进行，不阻塞当前回复；原始消息永久保留在本地，摘要仅用于当前上下文，失败时不会丢失原话。
        </p>
      </div>
      <p
        className={styles.feedback}
        data-tone={
          phase === "failed"
            ? "error"
            : phase === "saved"
              ? "success"
              : undefined
        }
        aria-live="polite"
        aria-atomic="true"
      >
        {feedback}
      </p>
      <div className={styles.actions} aria-busy={saving}>
        <Button
          type="submit"
          vars={primaryVars}
          className={`${styles.button} ${styles.primary}`}
          disabled={!valid || saving || phase === "saved"}
        >
          {saving ? "保存中…" : "保存设置"}
        </Button>
      </div>
    </form>
  );
}

/**
 * 角色形象：只读署名块。
 *
 * 模型由作者免费配布、禁止再分发（descriptor 的 redistributable=false），授权要求在界面上显示署名。
 * 舞台是 aria-hidden 装饰层，所以完整署名放在这里——读屏用户只能从这里读到它。
 * 数据全部来自 GET /api/v1/live2d/descriptor，代码里不写死模型名、作者与来源。
 */
function CharacterPortraitSection() {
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
    <section className={styles.portraitCard} aria-labelledby="character-portrait-heading">
      <h3 className={styles.portraitTitle} id="character-portrait-heading">
        角色形象
      </h3>
      {phase === "loading" && (
        <p className={styles.fieldHint} role="status">
          正在读取角色形象信息…
        </p>
      )}
      {phase === "missing" && (
        <p className={styles.fieldHint}>
          没有读到角色形象描述文件，聊天页的立绘会使用原创立绘。
        </p>
      )}
      {phase === "ready" && credit !== null && (
        <>
          <dl className={styles.portraitList}>
            <div className={styles.portraitRow}>
              <dt className={styles.portraitTerm}>模型</dt>
              <dd className={styles.portraitValue}>{credit.name}</dd>
            </div>
            <div className={styles.portraitRow}>
              <dt className={styles.portraitTerm}>作者署名</dt>
              <dd className={styles.portraitValue}>{credit.author}</dd>
            </div>
            <div className={styles.portraitRow}>
              <dt className={styles.portraitTerm}>来源</dt>
              <dd className={styles.portraitValue}>
                {credit.source}
                {credit.sourceUrl ? (
                  <>
                    {" "}
                    <a
                      className={styles.portraitLink}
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
            <div className={styles.portraitRow}>
              <dt className={styles.portraitTerm}>授权</dt>
              <dd className={styles.portraitValue}>{credit.licenseText}</dd>
            </div>
          </dl>
          {credit.redistributable ? null : (
            <div className={styles.disclosure}>
              <span className={styles.disclosureIcon} aria-hidden="true">
                <Icon name="alert" width="16" height="16" />
              </span>
              <p>该模型由作者免费配布，禁止重新分发模型文件；本机只做本地加载并显示署名。</p>
            </div>
          )}
          {credit.attributionNote ? (
            <p className={styles.fieldHint}>{credit.attributionNote}</p>
          ) : null}
        </>
      )}
    </section>
  );
}
