# 任务交接单（HANDOFF）

## 1. 任务目标与验收口径
- 当前主线：立绘专项验收收尾 → **Electron 桌面宿主第一阶段**（本轮已实现并实测通过，未提交）。
- 用户本轮决定：
  - 立绘未验收保留项接受，有条件放行桌面方案，但不得把结果表述为「四项全部通过」。
  - 本轮改动全部提交（`.dsh/` 不入库）；Electron **只装 electron 本身**（不引入 electron-builder）；允许实际启动实测。
  - **桌面程序是默认形态**：宿主自己启动后端并显示自身前端；前台窗口按手机尺寸给，双端 UI 一致；检测到非前台时立绘切换成桌面形态。
- 第一阶段范围：Electron 入口、受控 preload、前台/立绘双形态单窗口状态机、托盘；**不含屏幕捕获**。

## 2. 已完成改动
### 已提交 `67e9976`
`fix: 修立绘眨眼与嘴型、手机长会话滚动遮挡和浅色主题泛光`（8 文件）：`life.ts` 眨眼通道、`voiceLivePlayback.ts` RMS 归一化、`ChatPane.tsx` 滚动落底、`App.module.css` 删 wash/vignette、`theme.css` 去顶部雾带，新增两份 docs。

### 本轮未提交（工作区）
新增 `apps/desktop/`（`@xder/desktop`，唯一新依赖 `electron@45.8.2`，`type: commonjs`，`module/moduleResolution: node16`）：
- `src/windowState.ts`：纯计算。前台 420×880（最小 360×560）居中；立绘 320×460 贴 workArea 右下角 16px；防抖 900ms；记忆 bounds 越界回落。
- `src/main.ts`：单窗口 `transparent + frame:false`；`minimize`/`blur` → 900ms → 立绘形态；focus/restore → 前台且不刷新；证书只放行回环 + `XDerChatBot Local CA`；关闭窗口收进托盘；`show()` 后 1.5s 宽限期避开焦点抖动；变形期间 `suppressFocusRestore` 防止 `restore()` 带回的 focus 立刻弹回前台。
- `src/preload.ts`：`sandbox:true` 下只暴露 `getWindowMode`/`openMain`/`enterCompanionMode`/`onWindowModeChange`/`setCompanionCapable`，不 import 运行时模块。
- `src/tray.ts`：打开聊天、回到立绘形态、失焦自动切换、暂停陪伴、屏幕观察（禁用占位）、退出。
- `src/server.ts`：生产形态拉起 `xder-server` 并轮询 `/api/v1/status`；开发形态复用 `npm run dev`。
- `src/selftest.ts`：`XDER_DESKTOP_SELFTEST=1` 时跑形态自测并退出（见下）。
Web 侧：`apps/web/src/desktopBridge.ts`（新增）、`App.tsx`（App 顶层写 `data-desktop-mode`；聊天页在 companion 时 `sceneView="portrait"`、上报 `setCompanionCapable`、点击整窗改为 `openMain()`）、`App.module.css` + `theme.css`（立绘形态透明、场景层隐藏、scene 变量归零）。
工具链：根 `package.json` 加 `npm run desktop` / `desktop:prod`；新增 `scripts/desktop.mjs`（清 `ELECTRON_RUN_AS_NODE`、先增量编译再启动）；根 `tsconfig.json` 纳入 `apps/desktop`；`.gitignore` 加 `.dsh/`；`TECH-STACK.md` 加 Electron 依赖行并修订「运行产物不依赖 Node」。

## 3. 已验证状态（真实 Electron 窗口实测）
- 前台：`420×880@1070,256`，页面落在 `/companions/dafeiyu/sessions/<id>`。
- **最小化（真实 minimize 事件）**：`窗口最小化 → 窗口恢复 → → 立绘形态（auto）`，900ms 防抖后 `320×460@2224,916`——右下角，边距正好 16px。
- 透明：立绘形态下 `workspace` / `body` / `html` 背景均为 `rgba(0, 0, 0, 0)`；前台恢复为 `rgb(17, 17, 17)`。
- Web 侧：`data-desktop-mode=companion`、`sceneView=portrait`；`route` 与 `canvas` 数量在切换前后都不变（**证明没有刷新、立绘没重建**）。
- 回前台：精确恢复 `420×880@1070,256`。
- 启动时的真实失焦也自动触发过一次立绘形态（`窗口失焦 → 立绘形态`），之后加了 1.5s 宽限期避开 `show()` 抖动。
- 托盘创建成功；`window.xderDesktop` 注入成功（`bridge: "object"`）。
- `tsc -p apps/desktop` 通过；`tsc -p apps/web` 通过。

### 未运行
- 未跑 `npm run build` / 全量 `typecheck` / `test` / `test:e2e` / `lint` / `format:check`。
- 未验证：真实鼠标点击立绘回前台（焦点事件已实测可用，但未用真实点击复现）、拖动拖拽带、托盘菜单逐项点击、深色/浅色两套主题下的立绘形态观感。

## 4. 下一步
1. 提交本轮改动（`apps/desktop/` + `desktopBridge.ts` + `desktop.mjs` + 配置与文档）。
2. 立绘形态专属控件：打开聊天、通话、退出陪伴（目前整窗点击即回前台）。
3. 无边框窗口的标题栏方案：目前只有注入的 10px 顶部拖拽带 + 托盘，没有最小化/关闭按钮。
4. 打包（electron-builder）与 Windows/Linux 安装包验收。
5. 屏幕观察（持续捕获）按方案第 4 节另起。

## 5. 关键约束与已排雷事项
- **环境里预置 `ELECTRON_RUN_AS_NODE=1`**：不清掉它，`electron.exe` 会退化成纯 Node，`require("electron")` 拿不到 `app`/`BrowserWindow`。`scripts/desktop.mjs` 已 `delete env.ELECTRON_RUN_AS_NODE`。
- **本机 PATH 的 node 是 v22.20.0，项目要求 ^24.15.0**：Node 24 在 `E:\Env\node24\node.exe`（自带 npm 11.21.3），跑 npm/tsc 用它。
- **electron 二进制下载**：直连 GitHub 在 0 字节卡死；用 `ELECTRON_MIRROR=https://npmmirror.com/mirrors/electron/` 重跑 `node_modules/electron/install.js` 成功。
- **`win.blur()` 不产生 `blur` 事件**（编程调用），测形态切换请用 `win.minimize()` 或真实失焦。
- 本机有一个窗口长期占前台（`GetForegroundWindow` 恒为同一 hwnd），`SetForegroundWindow`/`AppActivate` 都抢不过来，因此自测走 `minimize` 路径。
- `transparent` 只能在创建时决定（无 `setTransparent`），所以单窗口从创建起就是无边框透明窗口。
- 开发态 Vite 用项目自签 CA 的 https；Electron 只放行回环 + `XDerChatBot Local CA`，不做全局忽略证书错误。
- 不重复启动第二个 `npm run dev`；本轮因 `npm install` 后原开发服务消失，已用 Node 24 重启，现监听 `0.0.0.0:4311` / `0.0.0.0:4310`，应保持运行。
- 不修改卧室背景素材与背景播放逻辑；`seascape.svg` 在源码中无引用，属待排除项。
- 不回滚工作区既有改动；`apps/world/**` 的大量删除等非本任务产生。
- 本会话 CUA 截图不可读（`MODEL_DOES_NOT_SUPPORT_IMAGES`），本轮的形态验证全部用窗口 bounds + 渲染进程 DOM 状态，不依赖截图。
- 本文件不含密钥、Token、密码或个人隐私。
