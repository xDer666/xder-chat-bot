import { randomUUID } from "node:crypto";
import { once } from "node:events";
import { createServer } from "node:http";
import { expect, test } from "@playwright/test";

test("tests an OpenAI-compatible provider, then chats through it", async ({
  page,
  request,
}) => {
  // The local fixture keeps only a boolean auth result, never the header.
  const key = randomUUID();
  const prompt = "今天想聊聊海边。";
  const calls: {
    path: string | undefined;
    authenticated: boolean;
    body: Record<string, unknown>;
  }[] = [];
  const upstream = createServer((incoming, outgoing) => {
    incoming.setEncoding("utf8");
    let body = "";
    incoming.on("data", (part: string) => {
      body += part;
    });
    incoming.on("end", () => {
      const authenticated = incoming.headers.authorization === `Bearer ${key}`;
      calls.push({
        path: incoming.url,
        authenticated,
        body: JSON.parse(body),
      });
      if (!authenticated) {
        outgoing.writeHead(401).end();
        return;
      }
      outgoing.writeHead(200, {
        "Content-Type": "text/event-stream; charset=utf-8",
      });
      for (const content of ["我们去", "海边吧。"]) {
        outgoing.write(
          `data: ${JSON.stringify({ choices: [{ index: 0, delta: { content } }] })}\n\n`,
        );
      }
      outgoing.end("data: [DONE]\n\n");
    });
  });
  upstream.listen(0, "127.0.0.1");
  try {
    await once(upstream, "listening");
    const address = upstream.address();
    if (!address || typeof address === "string")
      throw new Error("Missing test port");
    const baseUrl = `http://127.0.0.1:${address.port}/v1`;
    await page.goto("/");
    await page.getByRole("button", { name: "模型配置" }).click();
    const modal = page.getByRole("dialog", { name: "人物插件中心" });
    await expect(modal.getByRole("region", { name: "模型接入" })).toBeVisible();
    await modal.getByRole("radio", { name: "OpenAI 兼容模型" }).check();
    const base = modal.getByLabel(/^Base URL/);
    const model = modal.getByLabel(/^模型名/);
    const apiKey = modal.getByLabel(/API Key/).filter({ visible: true });
    const verify = modal.getByRole("button", { name: "测试连接" });
    const save = modal.getByRole("button", { name: "保存并启用" });
    await base.fill(baseUrl);
    await model.fill("fixture-model");
    await apiKey.fill(randomUUID());
    await expect(save).toBeDisabled();
    await verify.click();
    await expect(modal.getByText(/连接测试失败/)).toBeVisible();
    await expect(model).toHaveValue("fixture-model");
    await expect(save).toBeDisabled();
    await apiKey.fill(key);
    await verify.click();
    await expect(save).toBeEnabled();
    await model.fill("different-model");
    await expect(save).toBeDisabled();
    await model.fill("fixture-model");
    await verify.click();
    await expect(save).toBeEnabled();
    const saved = page.waitForResponse(
      (response) =>
        response.url().endsWith("/api/v1/model-settings") &&
        response.request().method() === "PUT",
    );
    await save.click();
    expect((await saved).ok()).toBe(true);
    const settings = await request.get("/api/v1/model-settings");
    expect(await settings.json()).toEqual({
      mode: "openai",
      model: "fixture-model",
      baseUrl,
      hasApiKey: true,
    });
    await expect(
      modal.getByText(/配置已保存并启用/),
    ).toBeVisible();
    await page.keyboard.press("Escape");
    await expect(modal).not.toBeVisible();
    await page.getByRole("link", { name: "和大肥鱼聊天" }).click();
    await page.getByRole("button", { name: "聊天菜单" }).click();
    await page.getByRole("menuitem", { name: "插件管理" }).click();
    const reopened = page.getByRole("dialog", { name: "人物插件中心" });
    await reopened.getByRole("button", { name: /基础对话/ }).click();
    await expect(reopened.getByRole("radio", { name: "OpenAI 兼容模型" })).toBeChecked();
    await expect(reopened.getByLabel(/^Base URL/)).toHaveValue(baseUrl);
    await expect(reopened.getByLabel(/^模型名/)).toHaveValue("fixture-model");
    await expect(reopened.getByLabel(/API Key/)).toHaveValue("");
    await expect(reopened.getByText(/已有密钥/)).toBeVisible();
    await page.keyboard.press("Escape");
    await expect(reopened).not.toBeVisible();
    await page.goto("/companions/dafeiyu/new");
    await page.getByRole("textbox", { name: "输入消息" }).fill(prompt);
    await page.getByRole("button", { name: "发送", exact: true }).click();
    const reply = page.getByTestId("assistant-message");
    await expect(reply).toHaveAttribute("data-status", "complete");
    await expect(reply).toContainText("我们去海边吧");
    expect(calls).toHaveLength(4);
    for (const call of calls) {
      expect(call.path).toBe("/v1/chat/completions");
      expect(call.body).toMatchObject({ model: "fixture-model", stream: true });
    }
    expect(
      calls.slice(0, 3).every((call) => !("reasoning_effort" in call.body)),
    ).toBe(true);
    expect(calls[3]?.body).toMatchObject({ reasoning_effort: "low" });
    expect(calls.map((call) => call.authenticated)).toEqual([false, true, true, true]);
    for (const call of calls.slice(0, 3)) {
      expect(call.body.messages).toEqual([
        { role: "user", content: "Reply with OK only." },
      ]);
    }
    const messages = calls[3]?.body.messages as { role: string; content: string }[];
    expect(messages[0]).toMatchObject({
      role: "system",
      content: expect.stringContaining("你是一个 AI"),
    });
    expect(messages.slice(0, -1).every((message) => message.role === "system")).toBe(true);
    expect(messages.at(-1)?.role).toBe("user");
    expect(messages.at(-1)?.content).toMatch(/^\[发送时间：.+\]\n/);
    expect(messages.at(-1)?.content.split("\n").at(-1)).toBe(prompt);
  } finally {
    try {
      expect(
        (
          await request.put("/api/v1/model-settings", {
            data: { mode: "mock" },
          })
        ).ok(),
      ).toBe(true);
    } finally {
      if (upstream.listening) {
        const closed = once(upstream, "close");
        upstream.close();
        upstream.closeAllConnections();
        await closed;
      }
    }
  }
});
