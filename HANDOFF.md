# XDerChatBot · 桌面立绘交互交接

## 1. 任务目标与验收口径
- 用户最新反馈：“报错了呀，你的子代理失败了”。已确认执行器发生 HTTP 429 限流；尚未收到桌面应用自身的报错文本或截图，不要混淆两类问题。
- 平时仅立绘，靠近时出现右侧三枚圆形按钮；底部文字输入，按住录音、松开发送，通话只保留静音和挂断。大肥鱼语音回复，头顶逐句气泡。点击或拖动角色不回窗，通过主窗显式召回。
- 保留上轮要求：默认全身贴底、聊天内近景，离场保留主窗聊天与草稿、回家控件。全程一个 Live2D 舞台、一套音频与会话，无屏幕采集。

## 2. 已完成改动（已写入工作区，不代表通过验证）
- `apps/desktop/src/main.ts`、`apps/desktop/src/preload.ts`、`apps/web/src/desktopBridge.ts`：保留双窗舞台交接；新增受来源限制的拖动 IPC、跨屏边界及进程内位置记忆。pet-drag 触发 429 未落地；主会话接管 task-13，实现并复核了上述三处差异。
- `apps/web/src/App.tsx`、`App.module.css`：model-click 删除全窗点按召回；主会话接入现有主窗控制器、立绘面板、头顶留白和录音准入。`apps/web/src/desktopCompanionChannel.ts`：同源 BroadcastChannel 状态与命令，channel 中断后主会话接手，call-design 补录音命令与退出清理。
- `apps/web/src/DesktopCompanion.tsx`、`DesktopCompanion.module.css`：panel 完成悬浮圆钮、精简输入、指针捕获、拖动、按住录音、通话和按句气泡。
- `apps/web/src/plugins/voice/index.tsx`、`useVoiceChat.ts`、`VoiceCall.tsx`：call-design 完成主窗复用、长按录音与取消、通话控制及说话字幕。`voiceLivePlayback.ts`、`voiceStreamReply.ts`：主会话补流式剩余时长。
- `apps/web/src/useChat.ts`、`chatApi.ts`、`packages/contracts/src/index.ts`、`apps/server/internal/domain/types.go`、`apps/server/internal/api/validation.go`、`apps/server/internal/chat/generations.go`：主会话接替限流任务，透传 voiceReply，在首段内容前固定语音交付，保留输入类型、普通窗口行为和主窗草稿。

## 3. 已验证状态
- 本轮仅查看源码及 `git diff -U1 -- <涉及文件>`，核对任务板和成员状态；14 项任务均已记录完成，当前无运行中的子代理。任务完成不表示应用无错误。
- 按项目约束，本轮未运行测试、类型检查、构建、格式检查、打包、启动或界面验证。没有可确认的应用编译错误或运行时异常证据。
- 旧交接记录曾由用户授权启动 `npm run dev:desktop`（Vite 4311、Go 4310、Electron，旧作业 pwsh-ce8a63d96f744018）。当前是否仍在运行未核实，不要据此重复启动或停止。

## 4. 下一步立刻执行
1. 先确认用户看到的是子代理 HTTP 429，还是桌面程序另有错误；如后者请获取首条原始错误、相关操作或脱敏截图，不自行采集屏幕。
2. 对照反馈只读核对相关源码及工作区改动，定位后修复，不重做上面已交付的实现。若只是子代理限流，说明已接手的文件范围、未验证部分。
3. 如用户明确授权验证，按其指定范围执行；可优先关注桌面与 Web 的类型兼容、按下后过早松手/失焦、拖动不召回、回复气泡与录音结束后的清理。若桌面开发服务仍在运行，勿重复启动。

## 5. 关键约束与已排雷事项
- 遵守工作区与项目 AGENTS.md。未明确授权不跑验证，不把开发热更当验收。运行中的联合服务只在用户明确要求时启停。
- 既有工作区存在大量未提交改动（含前轮启动脚本、窗口状态机、立绘取景和各插件），勿覆盖、回退或改写旧迁移。临时材料仅放 E:/Codes/_tmp/。
- 桌面和主聊天共用启动地址，小窗不能再建独立 useChat、麦克风或音频队列。语音功能受插件开关限制，缺少语音能力时保留文字。
