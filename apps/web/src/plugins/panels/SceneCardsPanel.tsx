import { Button } from "@mantine/core";
import { useState, type CSSProperties } from "react";
import type { PluginPanelProps } from "./registry";
import { QPanelFrame, QPanelSection } from "../../ui/PanelPrimitives";
import ui from "./Panel.module.css";
import styles from "./SceneCardsPanel.module.css";

type SceneCard = {
  id: string;
  title: string;
  mood: string;
  setting: string;
  prompt: string;
  accent: string;
};

const SCENE_CARDS: readonly SceneCard[] = [
  { id: "moon-tea", title: "月光茶摊", mood: "安静 · 夜晚", setting: "窗边、两杯热茶、刚下过雨", prompt: "今晚我们不开会，只在窗边各说一件今天还没来得及分享的小事。你想先听我的，还是先讲你的？", accent: "#9cc7ff" },
  { id: "tiny-trip", title: "十分钟小旅行", mood: "轻快 · 想象", setting: "不用收行李的即兴出发", prompt: "如果现在有十分钟可以一起去任何地方，我们会先看见什么？请你选一个方向，我来把沿途写出来。", accent: "#ffd37c" },
  { id: "shared-kitchen", title: "共享厨房", mood: "生活 · 暖", setting: "冰箱里只剩三样东西", prompt: "我们一起打开冰箱，只有三样食材。你负责挑一样，我负责把它变成今晚的故事，好吗？", accent: "#ffad9d" },
  { id: "weather-postcard", title: "天气明信片", mood: "温柔 · 观察", setting: "同一场天气，两种视角", prompt: "把你此刻看到的天气写成一张明信片寄给我。我会回一张同样的天气，但从我的视角出发。", accent: "#86e1d2" },
  { id: "secret-library", title: "秘密书架", mood: "好奇 · 慢聊", setting: "每本书都藏着一个问题", prompt: "我们面前有一排没有书名的书。你随手抽一本，我来猜它会问我们什么；然后我们一起回答。", accent: "#d4a8ff" },
  { id: "small-victory", title: "小小庆功会", mood: "明亮 · 鼓励", setting: "为一件差点被忽略的好事举杯", prompt: "今天有没有一件很小、但值得被认真庆祝的事？我们为它举杯，再给明天留一个轻轻的愿望。", accent: "#ffb7d0" },
];

export function SceneCardsPanel({ entry }: PluginPanelProps) {
  const [selectedId, setSelectedId] = useState(SCENE_CARDS[0].id);
  const [copied, setCopied] = useState(false);
  const selected = SCENE_CARDS.find((card) => card.id === selectedId) ?? SCENE_CARDS[0];

  async function copyPrompt() {
    setCopied(false);
    try {
      await navigator.clipboard.writeText(selected.prompt);
      setCopied(true);
    } catch {
      setCopied(false);
    }
  }

  return (
    <QPanelFrame className={ui.panel}>
      <QPanelSection
        title="双人场景笺"
        description="给正在聊天的两个人一个轻巧的起点。选择一张，复制邀请句，再手动粘贴到聊天输入框。"
      >
        <div className={styles.grid} role="list" aria-label="场景卡片">
          {SCENE_CARDS.map((card) => (
            <button
              key={card.id}
              type="button"
              className={styles.card}
              data-selected={card.id === selected.id ? "true" : "false"}
              style={{ "--scene-accent": card.accent } as CSSProperties}
              aria-pressed={card.id === selected.id}
              onClick={() => { setSelectedId(card.id); setCopied(false); }}
            >
              <span className={styles.cardMark} aria-hidden="true">✦</span>
              <span className={styles.cardText}>
                <strong>{card.title}</strong>
                <small>{card.mood}</small>
                <span>{card.setting}</span>
              </span>
            </button>
          ))}
        </div>
      </QPanelSection>
      <QPanelSection title={selected.title} description={selected.setting} className={styles.previewSection} style={{ "--scene-accent": selected.accent } as CSSProperties}>
        <blockquote className={styles.prompt}>“{selected.prompt}”</blockquote>
        <div className={styles.actions}>
          <Button size="sm" onClick={() => void copyPrompt()}>{copied ? "已复制邀请句" : "复制邀请句"}</Button>
          <span className={styles.status} role="status" aria-live="polite">
            {copied ? "已放入剪贴板，不会自动发送。" : "不会修改人物设定，也不会自动发消息。"}
          </span>
        </div>
      </QPanelSection>
      <p className={styles.footer}>当前插件实例：{entry.name} · 场景内容为本地原创短句，不读取会话历史。</p>
    </QPanelFrame>
  );
}

export default SceneCardsPanel;
