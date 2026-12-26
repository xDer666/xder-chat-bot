# 示例界面包（with-ui 模板）

最小可跑的「自带界面」插件包：不启动进程、不带技能，只在人物插件详情页里多一个「界面」页签。

```text
templates/plugin/with-ui/
  plugin.json
  ui/index.html
  README.md
```

## 1. 先复制到草稿目录

把 `templates/plugin/with-ui` 整个目录复制为 `$HOME/my-panel`（示例，目标目录应不存在）。只编辑副本，确保 `plugin.json` 直接位于副本根目录。先别放进 `plugin-packages/`。

在副本的 `plugin.json` 中把顶层 `id` 从 `example-ui` 改成 `my-panel`，再改 `name` 和 `description`。只改文件夹名不会创建新的插件身份。

`<dataDir>`：Windows 默认 `%LOCALAPPDATA%/XDerChatBot`，Linux 默认 `$XDG_DATA_HOME/xder-chat-bot`，`XDER_DATA_DIR` 优先。

## 2. 怎么改

- `id`：应全局唯一，匹配 `^[a-z][a-z0-9_-]{1,31}$`（2–32 位，首字符小写字母），不要占用内置包或宿主保留的 id。
- `ui.title`：iframe 的无障碍标题。
- `ui.entry`：**必须是包内相对路径、且是 `.html` 文件**。可以改目录（例如 `panel/index.html`），但不能是绝对路径、不能有 `..`、不能指向目录。
- `ui.slots`：只在详情页展示时不写。若要额外铺到聊天页，可选 `chat.stage`、`chat.background`，共用同一个 `ui.entry`，作为不可交互的装饰层。`plugin.detail.view` 是详情页握手标识，不要填进 `slots`。
- 页面本身：`ui/index.html` 是完全自包含的 HTML（内联样式与脚本），没有任何外部依赖。

本模板故意不写 `kind`：只有 `ui`、既没有 `mcpServers` 也没有 `skills` 时，宿主会把包推断成 `kind: "skills"`，这只影响插件中心的分类展示，不影响界面。以后加了技能或 MCP 服务，再按实际情况写 `kind`（`skills` / `mcp` / `bundle`）。

## 3. 资源放在哪里（最容易踩的坑）

界面端点只服务 `ui.entry` **所在目录**这一棵子树：

- `ui/index.html` 里写 `<link rel="stylesheet" href="app.css">`、`<script src="app.js">`、`<img src="logo.svg">` 都会解析成 `ui/app.css`、`ui/app.js`、`ui/logo.svg`，可以正常加载。
- `../shared/app.css` 这类**往上一层跑的相对路径不会生效**：包根目录（`plugin.json`、MCP 源码）故意不可达，避免这个端点变成通用文件读取器。
- 只放行这些扩展名：`.html` `.css` `.js` `.mjs` `.json` `.svg` `.png` `.webp` `.jpg` `.jpeg` `.woff2` `.ico`。其它类型（`.wasm`、`.map`、`.txt`、`.woff`）一律 415。
- 图标字体或图片请用上面允许的类型，不要依赖外部 CDN：沙箱里没有网络能力。

## 4. 怎么安装启用

从仓库根目录校验副本（换成你的实际路径）：

```sh
node scripts/validate-plugin.mjs "$HOME/my-panel"
```

确认无错误、逐条检查警告后，把整个副本放到 `<dataDir>/plugin-packages/my-panel/`，不要覆盖已有包或与其他包重名。

1. 打开当前人物的插件中心，按你设置的 `name` 找到插件。
2. 点「安装」。界面属于包本身，但**安装记录按人物隔离**；换人物要再装一次。
3. 本模板安装后默认展示「界面」，版本、说明与日志等信息在「更多」中。

## 5. 怎么验证成功

1. 详情页的「界面」页签先显示「正在加载界面…」，随后被页面本身取代——这说明宿主在 6 秒内收到了 `xder:ready`。
2. 页面上的「插件名 / 插件 ID / 人物 ID / 槽位 / 语言」都被填上，槽位显示 `plugin.detail.view`；没填上说明握手消息没收到或字段名读错了。
3. 「主题」一行跟随应用设置：把应用切到深色，页面应立刻跟着变深（宿主发 `xder:theme`），**不需要刷新**。
4. 切到别的页签再切回来：界面重新加载并重新握手（切走时宿主发过 `xder:dispose`）。

## 6. 沙箱里不能做什么

宿主用 `<iframe sandbox="allow-scripts">` 加载（没有 `allow-same-origin`），页面处于不透明源，因此：

| 不能做 | 原因 |
| --- | --- |
| `fetch` / `XMLHttpRequest` / WebSocket | 不透明源拿不到宿主登录态，也不该由插件界面直接调宿主 API；模板用 `default-src 'none'` 的 CSP 直接禁掉。 |
| `localStorage` / `sessionStorage` / `document.cookie` | 不透明源下访问会抛 `SecurityError`；需要保存状态请用宿主配置（`config` 字段）或自己后端的存储。 |
| 读写父页面 DOM、读宿主的路由或 React 状态 | 同源隔离，`window.parent.document` 会被拒绝。 |
| 外部 CDN、远程字体、远程图片 | 沙箱没有可用的网络能力，宿主返回的 CSP 也不允许远程源。 |
| 顶层跳转、弹窗 | 没有 `allow-top-navigation` / `allow-popups`。 |

## 7. postMessage 协议（宿主 ↔ 插件界面）

宿主 → 界面：

```js
// 页面 onload 之后立刻发一次
{ type: "xder:init", slot: "plugin.detail.view", locale: "zh-CN", theme: "light" | "dark", characterId: "…", pluginId: "my-panel", pluginName: "我的面板" }
// 应用主题变化时
{ type: "xder:theme", theme: "light" | "dark" }
// 切走页签、切换插件、卸载时（之后这个文档会被替换，不会复活）
{ type: "xder:dispose" }
```

界面 → 宿主：

```js
{ type: "xder:ready" }   // 只在握手完成后发一次；宿主靠它撤掉加载遮罩
```

要点：

- 宿主用 `targetOrigin: "*"` 发送，接收侧只认 `event.source === 该 iframe.contentWindow`。所以你在 `message` 监听里至少要做同样的方向校验（模板里用 `event.source !== window.parent` 过滤）。
- 目前只有 `xder:ready` 一个上行消息，它不带参数，也不会触发任何宿主操作；**界面不能通过消息调用宿主 API**。想做「按钮点一下改配置」，现阶段做不到，请把这部分写成说明文字。
- `xder:dispose` 是终态：收到后必须移除监听器、清定时器、停止媒体，然后把状态改成已关闭。
- 主题只给 `light` / `dark` 两个字符串，宿主**不提供颜色变量**，配色由页面自己维护（模板用 `:root[data-theme="dark"]` 覆盖一组 CSS 变量）。

## 8. 常见错误

| 现象 | 原因 |
| --- | --- |
| 一直显示「正在加载界面…」，6 秒后被页面顶掉 | 页面没有发 `xder:ready`，或脚本在发消息前就报错。看浏览器控制台。 |
| 插件详情页报「界面加载失败」 | `ui.entry` 指向的文件不存在、不是 `.html`，或包没放对位置。先跑 `node scripts/validate-plugin.mjs <包目录>`。 |
| 页面结构出来了但样式全丢 | 引用了 `../` 之外的资源或不允许的扩展名（415）。把资源挪进 entry 所在目录。 |
| 切回页签一片空白 | 页面在 `xder:dispose` 里移除了监听器却没有重新加载逻辑；宿主会替换文档，重新握手即可，检查 `dispose` 是否把不可恢复的状态写死在了文档上。 |
| 深色模式下刺眼 | 没有处理 `xder:theme`，或只写了 `prefers-color-scheme`。宿主主题优先。 |
