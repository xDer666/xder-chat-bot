import { Button, Textarea } from "@mantine/core";
import { useRef, useState } from "react";
import { QPanelFrame, QPanelSection } from "../../ui/PanelPrimitives";
import styles from "./SceneCardsPanel.module.css";

type SceneCard = {
  id: string;
  title: string;
  mood: string;
  setting: string;
  prompt: string;
  icon: string;
};

const SCENE_CARDS = [
  {
    id: "moon-tea",
    title: "月光茶摊",
    mood: "安静 · 夜晚",
    setting: "窗边、两杯热茶、刚下过雨",
    prompt: "今晚我们不开会，只在窗边各说一件今天还没来得及分享的小事。你想先听我的，还是先讲你的？",
    icon: "M4 11h13v4a5 5 0 0 1-5 5H9a5 5 0 0 1-5-5Zm13 1h1a3 3 0 0 1 0 6h-2M8 7c-2-2 2-2 0-5m5 5c-2-2 2-2 0-5",
  },
  {
    id: "tiny-trip",
    title: "十分钟小旅行",
    mood: "轻快 · 想象",
    setting: "不用收行李的即兴出发",
    prompt: "如果现在有十分钟可以一起去任何地方，我们会先看见什么？请你选一个方向，我来把沿途写出来。",
    icon: "M3 9 21 3l-6 18-4-8Zm8 4L21 3M4 15l-2 2m6 0-3 3",
  },
  {
    id: "shared-kitchen",
    title: "共享厨房",
    mood: "生活 · 暖",
    setting: "冰箱里只剩三样东西",
    prompt: "我们一起打开冰箱，只有三样食材。你负责挑一样，我负责把它变成今晚的故事，好吗？",
    icon: "M3 10h18M5 10l1 8a2 2 0 0 0 2 2h8a2 2 0 0 0 2-2l1-8M5 7q7-6 14 0M11 4V2h2v2M6 15H3m15 0h3",
  },
  {
    id: "weather-postcard",
    title: "天气明信片",
    mood: "温柔 · 观察",
    setting: "同一场天气，两种视角",
    prompt: "把你此刻看到的天气写成一张明信片寄给我。我会回一张同样的天气，但从我的视角出发。",
    icon: "M5 17a4 4 0 1 1 1-8 6 6 0 0 1 11-1 4.5 4.5 0 1 1 1 9ZM7 20l-1 2m7-2-1 2m7-2-1 2",
  },
  {
    id: "secret-library",
    title: "秘密书架",
    mood: "好奇 · 慢聊",
    setting: "每本书都藏着一个问题",
    prompt: "我们面前有一排没有书名的书。你随手抽一本，我来猜它会问我们什么；然后我们一起回答。",
    icon: "M3 5q5-2 9 1 4-3 9-1v14q-5-2-9 1-4-3-9-1Zm9 1v14m3-14v6l2-2 2 2V5",
  },
  {
    id: "small-victory",
    title: "小小庆功会",
    mood: "明亮 · 鼓励",
    setting: "为一件差点被忽略的好事举杯",
    prompt: "今天有没有一件很小、但值得被认真庆祝的事？我们为它举杯，再给明天留一个轻轻的愿望。",
    icon: "M4 20l4-12 8 8Zm8-12q0-5 5-5M16 12q4-3 6-1M3 4l2 1m14 11 2 2m-3-11 2-2",
  },
] as const satisfies readonly SceneCard[];

export function SceneCardsPanel() {
  const [selected, setSelected] = useState<SceneCard>(SCENE_CARDS[0]);

  return (
    <QPanelFrame className={styles.scene}>
      <QPanelSection title="想一起做点什么？">
        <div className={styles.grid} role="group" aria-label="场景卡片">
          {SCENE_CARDS.map((card) => (
            <button
              key={card.id}
              type="button"
              className={styles.card}
              aria-pressed={card.id === selected.id}
              onClick={() => setSelected(card)}
            >
              <svg
                viewBox="0 0 24 24" fill="none" stroke="currentColor" strokeWidth="1.7"
                strokeLinecap="round" strokeLinejoin="round" aria-hidden="true"
              >
                <path d={card.icon} />
              </svg>
              <span>
                <strong>{card.title}</strong>
                <small>{card.mood}</small>
              </span>
            </button>
          ))}
        </div>
      </QPanelSection>
      {/* 换卡即卸载旧邀请；延迟返回的剪贴板结果只属于原来那一张。 */}
      <Invitation key={selected.id} card={selected} />
    </QPanelFrame>
  );
}

function Invitation({ card }: { card: SceneCard }) {
  const [status, setStatus] = useState<"ready" | "pending" | "copied" | "manual">("ready");
  const writing = useRef(false);

  async function copyPrompt() {
    if (writing.current) return;
    writing.current = true;
    setStatus("pending");
    try {
      await navigator.clipboard.writeText(card.prompt);
      setStatus("copied");
    } catch {
      setStatus("manual");
    } finally {
      writing.current = false;
    }
  }

  return (
    <QPanelSection title={card.title} description={card.setting} className={styles.invitation}>
      {status === "manual" ? (
        <Textarea
          aria-label="手动复制邀请句"
          value={card.prompt}
          readOnly
          autosize
          onFocus={(event) => event.currentTarget.select()}
        />
      ) : (
        <blockquote className={styles.prompt}>{card.prompt}</blockquote>
      )}
      <div className={styles.actions}>
        <Button size="sm" loading={status === "pending"} onClick={copyPrompt}>
          {status === "copied" ? "已复制邀请句" : "复制邀请句"}
        </Button>
        <span className={styles.status} role="status">
          {status === "copied"
            ? "已放入剪贴板，不会自动发送。"
            : status === "manual"
              ? "无法访问剪贴板，请选中上面的邀请句手动复制。"
              : "复制后粘贴到聊天框，由你决定何时发送。"}
        </span>
      </div>
    </QPanelSection>
  );
}

export default SceneCardsPanel;
