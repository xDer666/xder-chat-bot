import { Alert, Button, Modal, Textarea } from "@mantine/core";
import { useEffect, useState } from "react";
import { Icon } from "./Icon";
import { systemPromptsApi, type SystemPromptSettings as Settings } from "./systemPromptsApi";
import styles from "./SystemPromptSettings.module.css";

const runeCount = (text: string) => Array.from(text).length;
type Status = { tone: "info" | "error" | "saved"; text: string } | null;

export function SystemPromptSettings({ opened, onClose }: { opened: boolean; onClose: () => void }) {
  const [attempt, setAttempt] = useState(0);
  const [settings, setSettings] = useState<Settings | null>(null);
  const [core, setCore] = useState("");
  const [bubble, setBubble] = useState("");
  const [saving, setSaving] = useState(false);
  const [status, setStatus] = useState<Status>(null);
  useEffect(() => {
    if (!opened) return;
    const controller = new AbortController();
    setSettings(null);
    setStatus(null);
    void systemPromptsApi.get(controller.signal).then((next) => {
      if (controller.signal.aborted) return;
      setSettings(next); setCore(next.corePrompt); setBubble(next.bubblePrompt);
    }, (error: unknown) => {
      if (!controller.signal.aborted) setStatus({ tone: "error", text: error instanceof Error ? error.message : "读取系统提示词失败。" });
    });
    return () => controller.abort();
  }, [opened, attempt]);
  const coreOver = !!settings && runeCount(core) > settings.maxCoreChars;
  const bubbleOver = !!settings && runeCount(bubble) > settings.maxBubbleChars;
  const dirty = !!settings && (core !== settings.corePrompt || bubble !== settings.bubblePrompt);
  async function save() {
    if (!settings || saving || coreOver || bubbleOver || !dirty) return;
    setSaving(true); setStatus(null);
    try {
      const saved = await systemPromptsApi.save(core, bubble);
      setSettings(saved); setCore(saved.corePrompt); setBubble(saved.bubblePrompt);
      setStatus({ tone: "saved", text: saved.customized ? "已保存。下一次回复起使用你的系统提示词。" : "已保存为默认文案。下一次回复起生效。" });
    } catch (error) {
      setStatus({ tone: "error", text: error instanceof Error ? error.message : "保存失败，请稍后重试。" });
    } finally { setSaving(false); }
  }
  function restoreDefaults() {
    if (!settings) return;
    setCore(settings.defaults.corePrompt); setBubble(settings.defaults.bubblePrompt);
    setStatus({ tone: "info", text: "已填入默认文案；点击「保存并应用」后生效。" });
  }
  return (
    <Modal opened={opened} onClose={() => { if (!saving) onClose(); }} title="系统提示词" centered closeOnClickOutside={!dirty} closeOnEscape={!saving} closeButtonProps={{ "aria-label": "关闭系统提示词", disabled: saving }} classNames={{ content: styles.content, header: styles.header, title: styles.title, body: styles.body, close: styles.close }}>
      <p className={styles.lead}>这里只保存当前人物的表达与人格指引，从下一轮对话开始生效。回复 JSON、语音朗读、工具与安全等必要运行协议仍由程序自动附加，不在这里显示。</p>
      {!settings && status?.tone === "error" && <Alert color="red" title="读取失败">{status.text}<Button mt="sm" size="xs" variant="default" onClick={() => setAttempt((n) => n + 1)}>重试</Button></Alert>}
      {!settings && !status && <p className={styles.hint}>正在读取系统提示词…</p>}
      {settings && (<>
        <div className={styles.field}>
          <div className={styles.fieldHead}><strong>核心系统提示词</strong><span className={styles.count} data-over={coreOver || undefined}>{runeCount(core)} / {settings.maxCoreChars}</span></div>
          <p className={styles.hint}>每轮最先发送。可以清空；清空后不会发送这一层。注意：若清空，助手回复仍需遵守下方分条规则与隐藏的格式协议。</p>
          <Textarea aria-label="核心系统提示词" value={core} onChange={(event) => { setCore(event.currentTarget.value); setStatus(null); }} autosize minRows={4} maxRows={14} classNames={{ input: styles.textarea }} />
        </div>
        <div className={styles.field}>
          <div className={styles.fieldHead}><strong>多条文字气泡的分条规则</strong><span className={styles.count} data-over={bubbleOver || undefined}>{runeCount(bubble)} / {settings.maxBubbleChars}</span></div>
          <p className={styles.hint}>告诉模型什么时候用双竖线分成多个文字气泡。可以自己改短或重写；留空则不发送这段规则。程序仍只识别顶层 || / ｜｜，不会把标点替换掉。</p>
          <Textarea aria-label="多条文字气泡的分条规则" value={bubble} onChange={(event) => { setBubble(event.currentTarget.value); setStatus(null); }} autosize minRows={4} maxRows={18} classNames={{ input: styles.textarea }} />
        </div>
        {status && <p className={styles.status} data-tone={status.tone} role={status.tone === "error" ? "alert" : "status"}>{status.text}</p>}
        {(coreOver || bubbleOver) && <p className={styles.status} data-tone="error" role="alert">内容超过字数上限，请精简后再保存；当前不会截断或提交。</p>}
        <div className={styles.actions}>
          {dirty && <span className={styles.unsaved}>有未保存修改</span>}
          <Button variant="default" size="sm" disabled={saving} onClick={restoreDefaults}>恢复默认</Button>
          <Button size="sm" leftSection={<Icon name="settings" width="16" height="16" />} loading={saving} disabled={saving || !dirty || coreOver || bubbleOver} onClick={() => void save()}>保存并应用</Button>
        </div>
      </>)}
    </Modal>
  );
}
