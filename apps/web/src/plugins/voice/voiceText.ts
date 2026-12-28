const sentenceBreak = /[。！？!?…]+[」』）】)”’]*|\n+/g;
const pauseBreak = /[，,、：:；;\s]/g;
const captionBoundary = new Set(Array.from("，。！？；：、…～—,.!?;:~．〜"));

function isProtectedCaptionPunctuation(
  chars: readonly string[],
  index: number,
) {
  const char = chars[index]!;
  const previous = chars[index - 1] ?? "";
  const next = chars[index + 1] ?? "";
  if (
    [".", ",", ":", ";", "．", "，", "：", "；"].includes(char) &&
    /[0-9]/.test(previous) &&
    /[0-9]/.test(next)
  )
    return true;
  return (
    char === "." && /[A-Za-z0-9]/.test(previous) && /[A-Za-z0-9]/.test(next)
  );
}

/** Punctuation-free text for the live call captions; TTS keeps the original text. */
export function toDisplayCaption(text: string) {
  const chars = Array.from(text);
  let caption = "";
  for (let index = 0; index < chars.length; index += 1) {
    const char = chars[index]!;
    caption +=
      captionBoundary.has(char) && !isProtectedCaptionPunctuation(chars, index)
        ? " "
        : char;
  }
  return caption.replace(/\s+/g, " ").trim();
}

/** Strip formatting that should not be read aloud. */
export function toSpeakable(text: string) {
  const speakable = text
    .replace(/```[\s\S]*?```/g, " ")
    .replace(/`([^`]*)`/g, "$1")
    .replace(/!\[([^\]]*)\]\([^)]*\)/g, "$1")
    .replace(/\[([^\]]*)\]\([^)]*\)/g, "$1")
    .replace(/https?:\/\/\S+|www\.\S+/gi, " ")
    .replace(/<[^>]+>/g, " ")
    .replace(/[*_~#>|]/g, "")
    .replace(/^[ \t]*[-•][ \t]+/gm, "")
    .replace(/[\u{1F000}-\u{1FAFF}\u{2600}-\u{27BF}\u{FE0F}\u{200D}]/gu, "")
    .replace(/\s+/g, " ")
    .trim();
  return /[\p{L}\p{N}]/u.test(speakable) ? speakable : "";
}

export interface SpeechChunker {
  push(delta: string): string[];
  flush(): string[];
  reset(): void;
}

/** Turns streamed reply deltas into short, speakable sentences. */
export function createSpeechChunker(): SpeechChunker {
  let buffer = "";
  // 第一块特意做短：模型刚吐出十来个字就能送去合成，她开口的时间提前
  // 半秒以上；之后回到正常长度，避免每一块都碎成半句，听感发飘。
  let first = true;
  const softLimit = 26;
  const firstLimit = 12;
  const firstMinCut = 6;

  function drain() {
    const chunks: string[] = [];
    for (;;) {
      sentenceBreak.lastIndex = 0;
      const match = sentenceBreak.exec(buffer);
      if (!match) break;
      const end = match.index + (match[0] ?? "").length;
      const piece = buffer.slice(0, end);
      buffer = buffer.slice(end);
      const speakable = toSpeakable(piece);
      if (speakable) {
        chunks.push(speakable);
        first = false;
      }
    }
    for (;;) {
      const limit = first ? firstLimit : softLimit;
      if (buffer.length <= limit) break;
      const window = buffer.slice(0, limit + 1);
      let cut = -1;
      pauseBreak.lastIndex = 0;
      for (
        let match = pauseBreak.exec(window);
        match;
        match = pauseBreak.exec(window)
      ) {
        cut = match.index + (match[0] ?? "").length;
      }
      // 首块允许更早断在停顿上：宁可短一点，也别让她憋着不出声。
      if (cut < (first ? firstMinCut : 8)) break;
      const piece = buffer.slice(0, cut);
      buffer = buffer.slice(cut);
      const speakable = toSpeakable(piece);
      if (!speakable) continue;
      chunks.push(speakable);
      first = false;
    }
    return chunks;
  }

  return {
    push(delta) {
      buffer += delta;
      return drain();
    },
    flush() {
      const speakable = toSpeakable(buffer);
      buffer = "";
      first = true;
      return speakable ? [speakable] : [];
    },
    reset() {
      buffer = "";
      first = true;
    },
  };
}
