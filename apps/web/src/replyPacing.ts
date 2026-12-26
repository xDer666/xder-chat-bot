/** AstrBot's default segmented-reply interval: 1.5–3.5 seconds. */
export const replyGapMinMs = 1_500;
export const replyGapMaxMs = 3_500;

export function nextReplyGapMs(random: () => number = Math.random) {
  return Math.round(
    replyGapMinMs + random() * (replyGapMaxMs - replyGapMinMs),
  );
}

export function waitForReplyGap(ms: number, signal: AbortSignal) {
  return new Promise<void>((resolve, reject) => {
    if (signal.aborted) {
      reject(signal.reason);
      return;
    }
    let timer = 0;
    const onAbort = () => {
      window.clearTimeout(timer);
      reject(signal.reason);
    };
    timer = window.setTimeout(() => {
      signal.removeEventListener("abort", onAbort);
      resolve();
    }, ms);
    signal.addEventListener("abort", onAbort, { once: true });
  });
}
