import { describe, expect, it } from "vitest";
import { nextReplyGapMs, replyGapMaxMs, replyGapMinMs } from "./replyPacing";

describe("reply pacing", () => {
  it("uses AstrBot's 1.5–3.5 second random gap", () => {
    expect(replyGapMinMs).toBe(1_500);
    expect(replyGapMaxMs).toBe(3_500);
    expect(nextReplyGapMs(() => 0)).toBe(1_500);
    expect(nextReplyGapMs(() => 0.5)).toBe(2_500);
    expect(nextReplyGapMs(() => 1)).toBe(3_500);
  });
});
