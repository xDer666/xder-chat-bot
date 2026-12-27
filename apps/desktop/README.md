# @xder/desktop · 桌面宿主

Electron 主进程。第一阶段只做窗口形态、托盘和后端拉起，**不接屏幕捕获**。

## 两种形态

| 形态 | 窗口 | 行为 |
| --- | --- | --- |
| foreground（默认） | 420×880，最小 360×560，居中 | 手机尺寸窗口，前端因此走手机布局，与手机端保持一致；无边框、透明，靠页面自身背景铺满 |
| companion（立绘） | 320×460，当前显示器 workArea 右下角，16px 边距 | 失焦或最小化 900ms 后进入；透明、置顶、`showInactive` 不抢焦点，页面切到纯立绘 |

回到前台：点击窗口任意位置，或托盘「打开聊天」。恢复进入立绘前的 bounds，**不刷新页面**，会话与草稿都在。

## 运行

```bash
# 开发：复用根目录已在运行的 npm run dev（Vite 4311 + Go 4310），宿主只当外壳
npm run dev
npm run desktop

# 生产：宿主自己拉起 xder-server（默认 127.0.0.1:4310）
npm run build
npm run desktop:prod
```

环境变量：`XDER_DESKTOP_URL` 直接指定加载地址；`XDER_DESKTOP_DEV=1` 表示开发外壳；`XDER_SERVER_BIN` 指定 `xder-server` 路径；`XDER_DESKTOP_TRUST_LOCAL_CA=0` 关掉本地 CA 放行。

## 关键约束

- **透明度只能在创建时决定**：Electron 没有 `setTransparent()`，所以单窗口从创建起就是 `transparent + frame:false`。
- **证书只放行本机**：开发态 Vite 用项目自签 CA 的 https，`main.ts` 只对回环地址 + `XDerChatBot Local CA` 签发的证书放行 `certificate-error`，不做全局忽略。
- **preload 不 import 运行时模块**：`sandbox: true` 下 preload 只能拿到 `electron` / `events` / `timers` / `url`，所以只暴露 `getWindowMode` / `openMain` / `enterCompanionMode` / `onWindowModeChange`，通道名与 `main.ts` 的字面量一致。
- **关闭窗口只收进托盘**：真正退出在托盘菜单；退出时结束自己拉起的 `xder-server`。

## 已知缺口（第一阶段）

- 无边框窗口没有系统标题栏：前台靠注入的 10px 顶部拖拽带移动窗口，最小化/关闭走托盘。自绘标题栏尚未做。
- 立绘形态下的专属控件（打开聊天、通话、退出）尚未做，目前点击整个窗口即回前台。
- 托盘里的「屏幕观察」只占位且禁用。
- 尚未打包（未引入 electron-builder），也没有 Windows/Linux 安装包验收。
