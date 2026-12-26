import { expect, test, type Locator } from "@playwright/test";

const inputName = "输入消息";
const newChatPath = "/companions/dafeiyu/new";

async function visibleBox(locator: Locator) {
  await expect(locator).toBeVisible();
  const box = await locator.boundingBox();
  if (!box) throw new Error(`Could not measure ${locator}`);
  return box;
}

test("shows an opening bubble, then places messages on opposite sides", async ({
  page,
}) => {
  await page.goto(newChatPath);
  const chat = page.getByRole("region", { name: "对话消息" });
  const opening = chat.getByRole("article", { name: "开场白", exact: true });
  await expect(page.getByRole("heading", { name: /^大肥鱼/ })).toBeVisible();
  await expect(
    opening.getByText("你好，我是大肥鱼", { exact: true }),
  ).toBeVisible();
  await expect(opening.getByTestId("whale-companion")).toBeVisible();
  const header = page.locator("header").filter({
    has: page.getByRole("heading", { name: /^大肥鱼/ }),
  });
  await expect(header.getByRole("button", { name: "聊天菜单" })).toBeVisible();
  await expect(
    opening.getByText("嗨，今天过得怎么样？想聊的话，我在听。", {
      exact: true,
    }),
  ).toBeVisible();
  await expect(chat.getByTestId("user-message")).toHaveCount(0);
  await expect(chat.getByTestId("assistant-message")).toHaveCount(0);
  await expect(chat.getByRole("button")).toHaveCount(0);

  const composer = page.getByRole("form", { name: "消息编辑器" });
  const input = composer.getByRole("textbox", { name: inputName });
  const send = composer.getByRole("button", { name: "发送", exact: true });
  await input.fill("你好");
  await expect(send).toBeEnabled();
  const [inputBox, sendBox] = await Promise.all([
    visibleBox(input),
    visibleBox(send),
  ]);
  expect(sendBox.x, "Send is beside the textbox").toBeGreaterThanOrEqual(
    inputBox.x + inputBox.width,
  );
  expect(
    Math.min(inputBox.y + inputBox.height, sendBox.y + sendBox.height),
    "Textbox and Send overlap vertically",
  ).toBeGreaterThan(Math.max(inputBox.y, sendBox.y));

  await input.press("Shift+Enter");
  await expect(input).toHaveValue("你好\n");
  await expect(opening).toBeVisible();
  await input.press("Enter");
  const user = chat.getByRole("article", { name: "你的消息", exact: true });
  const assistant = chat.getByRole("article", {
    name: "助手消息",
    exact: true,
  });
  await expect(user).toBeVisible();
  await expect(opening).toHaveCount(0);
  await expect(
    page.getByRole("heading", { name: "对方正在输入", exact: true }),
  ).toBeVisible();
  // 文字回复边收边显示：第一个 delta 到达就有助手气泡，状态先是 streaming，
  // 整轮结束才转成 complete。
  await expect(chat.getByTestId("assistant-message")).toHaveCount(1);
  await expect(assistant).toHaveAttribute("data-status", "streaming");
  await expect(assistant).toHaveAttribute("data-status", "complete");
  await expect(page.getByRole("heading", { name: /^大肥鱼/ })).toBeVisible();
  await expect(assistant.getByTestId("whale-companion")).toBeVisible();

  const [chatBox, userBox, assistantBox] = await Promise.all([
    visibleBox(chat),
    visibleBox(user.getByText("你好", { exact: true })),
    visibleBox(assistant.getByText("Mock response 你好", { exact: true })),
  ]);
  const midpoint = chatBox.x + chatBox.width / 2;
  expect(
    userBox.x + userBox.width / 2,
    "User message is on the right",
  ).toBeGreaterThan(midpoint);
  expect(
    assistantBox.x + assistantBox.width / 2,
    "Assistant reply is on the left",
  ).toBeLessThan(midpoint);
});

test("follows the OS theme by default and remembers an explicit choice", async ({
  page,
}) => {
  const html = page.locator("html");
  const body = page.locator("body");
  await page.emulateMedia({ colorScheme: "dark" });
  await page.goto("/");
  await expect(page.getByRole("heading", { name: "Home" })).toBeVisible();
  await expect(html).toHaveAttribute("data-mantine-color-scheme", "dark");
  await expect(body).toHaveCSS("background-color", "rgb(17, 17, 17)");
  await expect(
    page.getByRole("button", { name: "界面主题：跟随系统" }),
  ).toBeVisible();
  await page.emulateMedia({ colorScheme: "light" });
  await expect(html).toHaveAttribute("data-mantine-color-scheme", "light");
  await expect(body).toHaveCSS("background-color", "rgb(237, 237, 237)");
  await page.emulateMedia({ colorScheme: "dark" });
  await expect(html).toHaveAttribute("data-mantine-color-scheme", "dark");

  await page.getByRole("button", { name: "界面主题：跟随系统" }).click();
  await expect(
    page.getByRole("menuitemradio", { name: "跟随系统" }),
  ).toHaveAttribute("aria-checked", "true");
  await page.getByRole("menuitemradio", { name: "浅色", exact: true }).click();
  await expect(html).toHaveAttribute("data-mantine-color-scheme", "light");
  await expect(body).toHaveCSS("background-color", "rgb(237, 237, 237)");
  await expect(
    page.getByRole("button", { name: "界面主题：浅色" }),
  ).toBeVisible();
  await page.reload();
  await expect(html).toHaveAttribute("data-mantine-color-scheme", "light");
  await expect(
    page.getByRole("button", { name: "界面主题：浅色" }),
  ).toBeVisible();

  await page.getByRole("button", { name: "界面主题：浅色" }).click();
  await page.getByRole("menuitemradio", { name: "深色", exact: true }).click();
  await expect(html).toHaveAttribute("data-mantine-color-scheme", "dark");
  await page.emulateMedia({ colorScheme: "light" });
  await page.reload();
  await expect(html).toHaveAttribute("data-mantine-color-scheme", "dark");
  await expect(body).toHaveCSS("background-color", "rgb(17, 17, 17)");
});

test("sends once, displays the reply and reloads saved history", async ({
  page,
}) => {
  const errors: string[] = [];
  page.on("pageerror", (error) => errors.push(error.message));
  let sends = 0;
  page.on("request", (request) => {
    if (request.method() === "POST" && request.url().endsWith("/generations"))
      sends++;
  });
  await page.goto(newChatPath);
  await page.getByRole("button", { name: "聊天菜单" }).click();
  await expect(
    page.getByRole("menuitem", { name: /模型配置/ }),
  ).toContainText("演示模式");
  await page.keyboard.press("Escape");
  const input = page.getByRole("textbox", { name: inputName });
  const text = "跨设备验收 " + "LongUnbrokenToken".repeat(35);
  await input.fill(text);
  await page.getByRole("button", { name: "发送", exact: true }).click();
  const answers = page.getByTestId("assistant-message");
  const firstAnswer = answers.first();
  const answer = answers.last();
  await expect(
    page.getByRole("heading", { name: "对方正在输入", exact: true }),
  ).toBeVisible();
  // 流式期间气泡已经可见（不是等整段结束才出现），结束后才转成终态。
  await expect(answer).toHaveCount(1);
  await expect(answer).toHaveAttribute("data-status", "streaming");
  await expect(answer).toHaveAttribute("data-status", "complete", {
    timeout: 20_000,
  });
  await expect(page.getByRole("heading", { name: /^大肥鱼/ })).toBeVisible();
  await expect(firstAnswer).toContainText("跨设备验收");
  await expect(answer).toContainText("LongUnbrokenToken");
  await expect(page.getByTestId("user-message")).toHaveCount(1);
  expect(sends).toBe(1);
  const scrollport = page
    .getByRole("region", { name: "对话消息" })
    .locator('[tabindex="0"]')
    .filter({ has: answer });
  expect(
    await scrollport.evaluate(
      (element) => element.scrollWidth - element.clientWidth,
    ),
    "Long messages do not overflow the chat scrollport horizontally",
  ).toBeLessThanOrEqual(0);
  expect(
    await page.evaluate(() => document.documentElement.scrollWidth),
  ).toBeLessThanOrEqual(page.viewportSize()!.width);
  await page.reload();
  await expect(page.getByTestId("user-message")).toContainText(text);
  await expect(answer).toHaveAttribute("data-status", "complete");
  expect(errors).toEqual([]);
});

test("stops an active response and shows an explicit failure on interrupted output", async ({
  page,
}) => {
  await page.goto(newChatPath);
  const input = page.getByRole("textbox", { name: inputName });
  await input.fill("停止测试：" + "请继续生成 ".repeat(35));
  await page.getByRole("button", { name: "发送", exact: true }).click();
  const stop = page.getByRole("button", { name: "停止生成" });
  const answer = page.getByTestId("assistant-message").last();
  await expect(stop).toBeEnabled();
  await expect(
    page.getByRole("heading", { name: "对方正在输入", exact: true }),
  ).toBeVisible();
  // 按停止之前用户看到的已经是边收边长的助手气泡（streaming），
  // 停止后同一条消息落到 stopped。
  await expect(answer).toHaveAttribute("data-status", "streaming");
  await stop.click();
  await expect(answer).toHaveAttribute("data-status", "stopped");
  await expect(page.getByRole("heading", { name: /^大肥鱼/ })).toBeVisible();
  await input.fill("/disconnect");
  await page.getByRole("button", { name: "发送", exact: true }).click();
  await expect(answer).toHaveAttribute("data-status", "failed");
  await expect(page.getByRole("heading", { name: /^大肥鱼/ })).toBeVisible();
  await expect(input).toBeEnabled();
});

test("keeps the composer accessible after closing the role history", async ({
  page,
}) => {
  await page.goto(newChatPath);
  const menu = page.getByRole("button", { name: "聊天菜单" });
  await menu.click();
  await page.getByRole("menuitem", { name: "聊天记录", exact: true }).click();
  const drawer = page.getByRole("dialog");
  await expect(drawer).toBeVisible();
  await expect(drawer).toHaveAccessibleName("大肥鱼的聊天记录");
  await expect(
    drawer
      .getByRole("button", { name: "新对话", exact: true })
      .or(drawer.getByRole("link", { name: "新对话", exact: true })),
  ).toBeVisible();
  await page.keyboard.press("Escape");
  await expect(drawer).not.toBeVisible();
  await expect(menu).toBeVisible();
  await expect(page.getByRole("textbox", { name: inputName })).toBeVisible();
});

test("Home lists people, resumes their chat and supports legacy links", async ({
  page,
  request,
}) => {
  const response = await request.post("/api/v1/sessions");
  expect(response.status()).toBe(201);
  const { id } = (await response.json()) as { id: string };
  await page.goto("/");
  await expect(page.getByRole("heading", { name: "Home" })).toBeVisible();
  const roles = page.getByRole("region", { name: "陪伴伙伴" });
  await expect(roles.getByRole("listitem")).toHaveCount(1);
  await expect(roles.getByRole("link", { name: "和大肥鱼聊天" })).toBeVisible();
  await expect(page.getByRole("textbox", { name: inputName })).toHaveCount(0);
  await roles.getByRole("link", { name: "和大肥鱼聊天" }).click();
  const canonical = `/companions/dafeiyu/sessions/${id}`;
  await expect(page).toHaveURL(new RegExp(`${canonical}$`));
  await expect(page.getByRole("textbox", { name: inputName })).toBeEditable();
  await page.getByRole("link", { name: "返回 Home" }).click();
  await expect(page.getByRole("heading", { name: "Home" })).toBeVisible();
  await page.goto(`/sessions/${id}`);
  await expect(page).toHaveURL(new RegExp(`${canonical}$`));
  await expect(page.getByRole("heading", { name: /^大肥鱼/ })).toBeVisible();
});
