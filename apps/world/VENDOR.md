# 内置的第三方项目：大肥鱼的小世界

本目录是第三方开源项目 [dafeiyu-room](https://gitee.com/poxiao12138/dafeiyu-room)（GitHub 镜像 [poxiao-12138/dafeiyu-room](https://github.com/poxiao-12138/dafeiyu-room)）的整包副本，作者「破晓手记」，按 MIT 许可内置，用于聊天里的「小世界」入口。

## 版本

| 项 | 值 |
| --- | --- |
| 上游提交 | `3e308e879ef3c276784c432b8a925acec6973e80`（2026-11-13） |
| 上游许可 | MIT，见本目录 `LICENSE` |
| 第三方素材 | 见本目录 `THIRD-PARTY-NOTICES.md`：Polyfork 模型为 CC BY 4.0（需署名）；Dafeiyu 角色模型出自 Hyper3D Rodin，条款不限制输出使用但不保证独占版权；潮汐海岛、飞行王国分别改编自 MIT 项目 Tidewater、Petalwake |

## 我们对它做的唯一改动

1. `package.json`：裁掉 Electron 桌面壳与测试用的开发依赖（electron、electron-builder、playwright、esbuild），只保留运行与构建所需的依赖，并作为本仓库 workspace 成员。
2. 未复制 `desktop/`、`node_modules/`、`.cache/`、`data/`、`.git/`；删除上游的 `package-lock.json`，依赖由根 workspace 统一安装。
3. 源码、素材、忽略规则**均未改动**。

## 怎么运行

由本仓库自己拉起，不使用上游的 `server/start.js`：

- `scripts/world-server.mjs`：调用上游的 `buildServer()`，把存档改到 `%LOCALAPPDATA%\XDerChatBot\world`（Linux 为 `~/.local/share/xder-chat-bot/world`），只监听 `127.0.0.1:5200`。
- `scripts/world-proxy.mjs`：用开发证书在同一台机器上开 `5202` 的 https 反向代理 —— 我们的页面是 https，直接嵌 http 的 iframe 会被当成混合内容拦掉。
- `npm run dev` / `npm start` 都会自动带上这两个进程。

## 升级

拉取上游新版本后整体替换本目录，然后重做上面第 1、2 条改动（`package.json` 与删除锁文件），再跑 `npm run build --workspace dafeiyu-room` 与一次「小世界」入口验收。
