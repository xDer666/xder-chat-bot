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
