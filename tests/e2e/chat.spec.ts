import { expect, test, type Locator } from "@playwright/test";

const inputName = "输入消息";
const newChatPath = "/companions/dafeiyu/new";

async function visibleBox(locator: Locator) {
  await expect(locator).toBeVisible();
  const box = await locator.boundingBox();
  if (!box) throw new Error(`Could not measure ${locator}`);
  return box;
}

test("shows the current dialogue over the stage and expands the full conversation", async ({
  page,
}) => {
  await page.goto(newChatPath);
  const chat = page.getByRole("region", { name: "对话消息" });
  const opening = chat.getByRole("article", { name: "开场白", exact: true });
  await expect(page.getByRole("heading", { name: /^大肥鱼/ })).toBeVisible();
  await expect(
    opening.getByText("你好，我是大肥鱼", { exact: true }),
  ).toBeVisible();
  await expect(opening.getByTestId("whale-companion")).toBeHidden();
  const stage = page.locator('[data-mode="stage"][data-live2d]');
  await expect(stage).toHaveCount(1);
  const [stageBox, dialogueBox] = await Promise.all([visibleBox(stage), visibleBox(chat)]);
  expect(stageBox.width).toBeGreaterThanOrEqual(dialogueBox.width);
  expect(stageBox.y).toBeLessThan(dialogueBox.y);
  expect(Math.abs(stageBox.y + stageBox.height - dialogueBox.y - dialogueBox.height)).toBeLessThan(2);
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
  const expand = page.getByRole("button", { name: "展开对话" });
  await expect(expand).toHaveAttribute("aria-expanded", "false");
  await expect(chat).toHaveAttribute("data-view", "dialogue");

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
  await expect(user).toHaveCount(0);
  await expect(assistant).toBeVisible();
  await expand.click();
  await expect(chat).toHaveAttribute("data-view", "history");
  await expect(assistant.getByTestId("whale-companion")).toBeVisible();

  await expect(user).toContainText("你好");
  await expect(assistant).toContainText("你好");
  // 长回复的正文可能横跨中线；左右对齐由包含头像和气泡的消息行决定。
  const [chatBox, userBox, assistantBox] = await Promise.all([
    visibleBox(chat),
    visibleBox(user),
    visibleBox(assistant),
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
  await page.getByRole("button", { name: "收起对话" }).click();
  await expect(expand).toHaveAttribute("aria-expanded", "false");
  await expect(user).toHaveCount(0);
  await expect(assistant).toContainText("你好");
  await expect(input).toBeEditable();
});

test("scene tap hides the controls, not the draft or the stage", async ({ page }) => {
  await page.goto(newChatPath);
  const pane = page.getByRole("region", { name: "对话消息" });
  const input = page.getByRole("textbox", { name: inputName });
  const hide = page.getByRole("button", { name: "隐藏聊天界面" });
  const show = page.getByRole("button", { name: "显示聊天界面" });
  const stage = page.locator('[data-mode="stage"][data-live2d]');
  await expect(stage).toHaveCount(1);
  await expect(pane).toHaveCSS("background-color", "rgba(0, 0, 0, 0)");
  await input.fill("还没有发送的草稿");
  await pane.getByRole("article", { name: "开场白" }).click();
  await expect(hide).toBeEnabled();
  await hide.click();
  await expect(show).toBeVisible();
  await expect(page.locator("main [inert] form")).toHaveCount(1);
  await expect(stage).toBeVisible();
  await show.click();
  await expect(input).toHaveValue("还没有发送的草稿");
  await hide.click();
  await page.keyboard.press("Escape");
  await expect(hide).toBeEnabled();
  await expect(input).toBeEditable();
  await expect(input).toHaveValue("还没有发送的草稿");
});

test("keeps Home light and chat dark regardless of system and legacy theme preferences", async ({
  page,
}) => {
  const html = page.locator("html");
  const main = page.getByRole("main");
  await page.emulateMedia({ colorScheme: "dark" });
  await page.goto("/");
  await expect(page.getByRole("heading", { name: "大肥鱼", level: 1 })).toBeVisible();
  await expect(html).toHaveAttribute("data-mantine-color-scheme", "light");
  await expect(main).toHaveCSS("color-scheme", "light");
  await expect(page.getByRole("button", { name: /界面主题/ })).toHaveCount(0);

  const messages = page.getByRole("region", { name: "对话消息" });
  const expectChatColors = async () => {
    await expect(main).toHaveAttribute("data-mantine-color-scheme", "dark");
    await expect(html).toHaveAttribute("data-mantine-color-scheme", "light");
    await expect(messages).toHaveCSS("color-scheme", "dark");
  };
  await page.emulateMedia({ colorScheme: "light" });
  await page.goto(newChatPath);
  await expectChatColors();
  await page.emulateMedia({ colorScheme: "dark" });
  await expectChatColors();

  for (const preference of ["light", "dark"]) {
    await page.evaluate((value) => {
      localStorage.setItem("xder-chat-color-scheme", value);
    }, preference);
    await page.reload();
    await expectChatColors();
  }
});

test("keeps inline history dark but chat menus, the session drawer and settings light", async ({
  page,
}) => {
  await page.emulateMedia({ colorScheme: "dark" });
  await page.goto(newChatPath);
  await page.getByRole("button", { name: "展开对话" }).click();
  const messages = page.getByRole("region", { name: "对话消息" });
  await expect(messages).toHaveAttribute("data-view", "history");
  await expect(messages).toHaveCSS("color-scheme", "dark");

  const openMenu = page.getByRole("button", { name: "聊天菜单" });
  await openMenu.click();
  const menu = page.getByRole("menu");
  await expect(menu).toHaveCSS("color-scheme", "light");
  await expect(menu.getByText("界面主题")).toHaveCount(0);
  await expect(
    menu.getByRole("menuitemradio", { name: /^(跟随系统|浅色|深色)$/ }),
  ).toHaveCount(0);

  await menu.getByRole("menuitem", { name: "聊天记录", exact: true }).click();
  const drawer = page.getByRole("dialog", { name: "大肥鱼的聊天记录" });
  await expect(drawer).toHaveCSS("color-scheme", "light");
  await page.keyboard.press("Escape");
  await expect(drawer).not.toBeVisible();

  await openMenu.click();
  await menu.getByRole("menuitem", { name: "插件管理" }).click();
  const settings = page.getByRole("dialog", { name: "人物插件中心" });
  await expect(settings).toHaveCSS("color-scheme", "light");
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
  await expect(page.getByRole("menuitem", { name: /模型配置/ })).toHaveCount(0);
  await page.getByRole("menuitem", { name: "插件管理" }).click();
  const settings = page.getByRole("dialog", { name: "人物插件中心" });
  await settings.getByRole("button", { name: /基础对话/ }).click();
  await expect(settings.getByRole("radio", { name: "演示模式" })).toBeChecked();
  await page.keyboard.press("Escape");
  await expect(settings).not.toBeVisible();
  const input = page.getByRole("textbox", { name: inputName });
  const text = "跨设备验收 " + "LongUnbrokenToken".repeat(35);
  await input.fill(text);
  await page.getByRole("button", { name: "发送", exact: true }).click();
  const answer = page.getByTestId("assistant-message");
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
  await expect(answer).toHaveCount(1);
  await expect(answer).toContainText("跨设备验收");
  await expect(answer).toContainText("LongUnbrokenToken");
  await expect(page.getByTestId("user-message")).toHaveCount(0);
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
  const expand = page.getByRole("button", { name: "展开对话" });
  await expand.click();
  await expect(page.getByTestId("user-message")).toHaveCount(1);
  await page.reload();
  await expect(answer).toContainText("跨设备验收");
  await expand.click();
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
  await expect(page.getByRole("button", { name: "隐藏聊天界面" })).toBeDisabled();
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

test("Home offers a first chat without showing an invented date", async ({ page }) => {
  await page.route("**/api/v1/sessions", (route) =>
    route.request().method() === "GET"
      ? route.fulfill({ json: [] })
      : route.continue(),
  );
  await page.goto("/");
  const entry = page.getByRole("link", { name: "和大肥鱼聊天" });
  await expect(entry).toContainText("开始聊天");
  await expect(entry.locator("time")).toHaveCount(0);
  await entry.click();
  await expect(page).toHaveURL(newChatPath);
  await expect(page.getByRole("textbox", { name: inputName })).toBeEditable();
});

test("call controls stay reachable when ringing and after a long rejection", async ({
  page,
  isMobile,
}) => {
  if (isMobile) await page.setViewportSize({ width: 844, height: 390 });
  await page.emulateMedia({ reducedMotion: "reduce" });
  const reason = "这会儿不方便接电话，晚点再聊。".repeat(30);
  let requests = 0;
  let releaseDial!: () => void;
  const ringing = new Promise<void>((resolve) => {
    releaseDial = resolve;
  });
  const statusSaved = (status: "cancelled" | "declined") =>
    page.waitForResponse((response) => {
      const request = response.request();
      return (
        request.method() === "POST" &&
        //voice/calls/[^/]+/status$/.test(request.url()) &&
        request.postDataJSON().status === status
      );
    });
  await page.route("**/api/v1/voice/call-request", async (route) => {
    requests += 1;
    if (requests === 1) {
      await ringing;
      await route.abort();
      return;
    }
    await route.fulfill({ json: { decision: "reject", reply: reason } });
  });
  await page.goto(newChatPath);
  const dial = async () => {
    await page.getByRole("button", { name: "更多功能" }).click();
    await page.getByRole("button", { name: "语音通话", exact: true }).click();
  };
  const dialog = page.getByRole("dialog", { name: /语音通话/ });
  try {
    await dial();
    await expect.poll(() => requests).toBe(1);
    const cancel = dialog.getByRole("button", { name: "取消" });
    await expect(cancel).toBeInViewport({ ratio: 1 });
    const [saved] = await Promise.all([
      statusSaved("cancelled"),
      isMobile ? cancel.click() : page.keyboard.press("Escape"),
    ]);
    expect(saved.ok()).toBe(true);
  } finally {
    releaseDial();
  }
  await expect(dialog).toHaveCount(0);
  await expect(page.getByText("已取消", { exact: true })).toBeVisible();
  const session = page.url();
  const [declined] = await Promise.all([statusSaved("declined"), dial()]);
  expect(declined.ok()).toBe(true);
  await expect(dialog).toContainText(reason);
  const back = dialog.getByRole("button", { name: "返回聊天" });
  await expect(back).toBeInViewport({ ratio: 1 });
  await back.click();
  await expect(dialog).toHaveCount(0);
  await expect(page).toHaveURL(session);
  await expect(page.getByRole("textbox", { name: inputName })).toBeEditable();
  await expect(page.getByText("对方已拒绝", { exact: true })).toBeVisible();
  await expect(page.getByTestId("voice-call-record")).toHaveCount(1);
  await page.getByRole("button", { name: "展开对话" }).click();
  await expect(page.getByTestId("voice-call-record")).toHaveCount(2);
  expect(requests).toBe(2);
});

test("Home lists people, resumes their chat and supports legacy links", async ({
  page,
  request,
}) => {
  const response = await request.post("/api/v1/sessions");
  expect(response.status()).toBe(201);
  const { id } = (await response.json()) as { id: string };
  await page.goto("/");
  await expect(page.getByRole("heading", { name: "大肥鱼", level: 1 })).toBeVisible();
  const roles = page.getByRole("region", { name: "陪伴伙伴" });
  await expect(roles.getByRole("listitem")).toHaveCount(1);
  const companion = roles.getByRole("link", { name: "和大肥鱼聊天" });
  await expect(companion).toBeVisible();
  await expect(companion).toContainText("继续聊天");
  await expect(companion.locator("time")).toBeVisible();
  await expect(companion).toBeInViewport();
  expect(await page.locator("main").evaluate((el) => el.scrollWidth - el.clientWidth)).toBeLessThanOrEqual(0);
  await expect(page.getByRole("textbox", { name: inputName })).toHaveCount(0);
  await roles.getByRole("link", { name: "和大肥鱼聊天" }).click();
  const canonical = `/companions/dafeiyu/sessions/${id}`;
  await expect(page).toHaveURL(new RegExp(`${canonical}$`));
  await expect(page.getByRole("textbox", { name: inputName })).toBeEditable();
  await page.getByRole("link", { name: "返回 Home" }).click();
  await expect(page.getByRole("heading", { name: "大肥鱼", level: 1 })).toBeVisible();
  await page.goto(`/sessions/${id}`);
  await expect(page).toHaveURL(new RegExp(`${canonical}$`));
  await expect(page.getByRole("heading", { name: /^大肥鱼/ })).toBeVisible();
});
