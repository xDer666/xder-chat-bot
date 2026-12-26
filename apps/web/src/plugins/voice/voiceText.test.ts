import { describe, expect, it } from "vitest";
import { toDisplayCaption } from "./voiceText";

describe("toDisplayCaption", () => {
  it("replaces spoken sentence punctuation with spaces", () => {
    expect(toDisplayCaption("你好！今天过得怎么样？")).toBe(
      "你好 今天过得怎么样",
    );
    expect(toDisplayCaption("我等了你好久，担心死了。")).toBe(
      "我等了你好久 担心死了",
    );
  });

  it("keeps times and decimals intact", () => {
    expect(toDisplayCaption("现在 12:30 了，吃了吗")).toBe(
      "现在 12:30 了 吃了吗",
    );
    expect(toDisplayCaption("圆周率约 3.14 呀")).toBe("圆周率约 3.14 呀");
  });
});
