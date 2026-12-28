/**
 * 转写模型顺带给出的语气与声音事件，转换成极短的标注。
 *
 * 只翻译有把握的几个标签：模型偶尔会吐出没见过的值，
 * 与其猜一个中文词贴到主人的话前面，不如什么都不加。
 */
const TONES: Record<string, string> = {
  happy: "开心",
  sad: "难过",
  angry: "生气",
  surprised: "惊讶",
  fearful: "害怕",
  disgusted: "嫌弃",
};

const SOUNDS: Record<string, string> = {
  laughter: "笑",
  cry: "哭",
  applause: "掌声",
  bgm: "背景音乐",
  music: "音乐",
  cough: "咳嗽",
  sneeze: "打喷嚏",
  noise: "杂音",
};

/**
 * 生成句子前缀，例如「[声音:开心·笑] 」。语气和事件重合时只留一个，
 * 中性语气和单纯说话由服务端预先滤掉，这里拿到空值就不产生任何文字。
 */
export function soundLabel(emotion?: string, event?: string): string {
  const tone = TONES[(emotion ?? "").toLowerCase()] ?? "";
  const sound = SOUNDS[(event ?? "").toLowerCase()] ?? "";
  const parts = tone && sound && tone !== sound ? [tone, sound] : [tone || sound];
  const shown = parts.filter(Boolean);
  return shown.length ? `[声音:${shown.join("·")}] ` : "";
}
