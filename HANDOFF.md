# 任务交接单（HANDOFF）

## 1. 任务目标与验收口径
- 当前主线：立绘专项验收收尾 + 输出桌面常驻陪伴方案，随后开始 Electron 桌面宿主第一阶段。
- 用户已明确决定：**接受未验收保留项，有条件放行桌面方案实现**，但不得把结果表述为“四项全部通过”。
- 立绘四项：构图与遮挡、角色生命感、场景融合、性能与稳定性。
- 桌面第一阶段范围：Electron 桌面入口、受控 preload、前台/右下角 companion 单窗口状态机、托盘；**暂不实现屏幕捕获**。
- 用户已确认的桌面架构：Electron、单 BrowserWindow 变形、持续屏幕观察需每次会话显式开启、首期只读不做键鼠控制。

## 2. 已完成改动
### 本轮已改（全部未提交，工作区状态为准）
- `apps/web/src/App.module.css`：删除沉浸模式 `.main::before` / `.main::after` 的全屏 wash/vignette 叠层（浅色主题白泛光来源）。
- `apps/web/src/ChatPane.tsx`：会话/视图切换时改为始终滚到最新消息，修复手机 360/390/430px 打开已有长会话时最新气泡尾部被输入胶囊遮挡。
- `packages/live2d-stage/src/life.ts`：新增 `ParamEyeLOpen` / `ParamEyeROpen` 眨眼通道，2.8–6.2 秒随机间隔、约 140ms 闭合，并对 blink 轴使用更快的混合响应。
- `apps/web/src/plugins/voice/voiceLivePlayback.ts`：`readSpeechRms` 增加 0.025→0.18 归一化，使正常 TTS 的嘴型可见；不改变音频播放。
- `apps/web/src/theme.css`：浅色主题 `--chat-bedroom-top` 由 `#fff1edcf` 改为 `transparent`，消除顶部暖白雾带。
- `docs/desktop-companion-plan.md`（新增）：桌面常驻陪伴方案，含窗口状态机、语音控制器拆分、屏幕持续观察、宿主边界、分阶段实施。
- `docs/live2d-acceptance-checklist.md`（新增）：立绘验收清单，已记录两轮实测与“有条件放行”结论。

### 上一提交（已在 origin/main）
- `2b4664e` docs: record pushed commit handoff
- `4d9aae1` feat: ship immersive Live2D chat and remove world bundle

## 3. 已验证状态
### 真实证据（来自第二轮复验，见 `docs/live2d-acceptance-checklist.md`）
- 360/390/430px 打开含长语音消息的会话：最新气泡底部与输入框顶重叠均为 0px（修复前 247/227/191px）。
- 待机 62 秒：检测到 16 次眨眼，单次 142–193ms，间隔 2.6–5.3 秒；眼区亮像素 σ 由 3.84 升至 23.02。
- 语音播放：说话期间 48.1%（152/316 帧）嘴部明显张开，静止期间 0%；修复前始终为闭合细线。
- 浅色主题顶部行亮度差由 +156/+119/+72/+25/+10 收敛为约 +10.4 均匀值，顶部雾带消失。
- 深色主题、背景视频播放/暂停/首帧/切后台恢复、网络断开恢复：通过。

### 未验收 / 保留项
- 真机软键盘弹起/收起时的人物位置与对白可读性。
- 视线跟随的平滑度、延迟、越界（静帧无法判断）。
- 人物与背景的明暗/色温差异与缺失接触阴影（清单中列为“保留观察”）。
- 角色切换释放（服务端只有 dafeiyu 一个模型，无可替代证据）。
- 真实 5 分钟语音通话与挂断清理。
- 真机 10 分钟发热/耗电。

### 未运行
- 未运行 `npm run build`、`typecheck`、`test`、`test:e2e`、`lint`、`format:check`。项目规范要求未获明确授权不得自行加跑。

## 4. 下一步立刻执行
1. 先由用户确认是否提交本轮 5 个源码改动 + 2 份新文档；`git status` 中未跟踪的 `.dsh/` 不要入库。
2. 提交后再开始 Electron 第一阶段，建议新增 `apps/desktop/`：`main.ts`、`preload.ts`、`windowState.ts`、`tray.ts`。
3. Electron 为新增核心依赖，需单独评审后再安装；引入后须更新 `TECH-STACK.md`。
4. 窗口状态机要点：foreground 普通窗口非置顶；失焦/最小化后 800–1200ms 防抖进入 companion；companion 无边框透明、当前显示器 workArea 右下角、16px 边距、`alwaysOnTop`、`showInactive` 不抢焦点；点击恢复原 bounds 且不刷新页面。
5. 必须保持 `contextIsolation: true`、`nodeIntegration: false`，preload 只暴露最小 API（`openMain()`、`enterCompanionMode()`、`getWindowMode()`）。
6. 桌面开发模式下复用现有 `npm run dev`（Vite 4311 + Go 4310），不要把 Electron 打包进 Web 构建；纯 Web 运行方式必须保持可用。
7. 需要跑 typecheck/build/test/lint 时先向用户明确请求授权，只跑指定项并如实报告结果。

## 5. 关键约束与已排雷事项
- 不重复启动第二个 `npm run dev`；开发服务监听 `0.0.0.0:4311`，后端 `0.0.0.0:4310`，应保持运行。
- 不修改卧室背景素材与背景播放逻辑；`seascape.svg` 在源码中无引用，属待排除项。
- 不为语音通话 clip 新增不存在的 transcript 字段；普通语音转写来自 `Message.content`。
- 不回滚工作区既有改动；`apps/world/**` 的大量删除等非本任务产生。
- 本会话 CUA 截图不可读（`MODEL_DOES_NOT_SUPPORT_IMAGES`），只能读无障碍树与尺寸数据，不能替代视觉验收。
- 三个只读子代理（mobile-scroll / live2d-life / scene-light）均因 `RATE_LIMIT 429` 失败，未产生可采信结论；上述修复由主会话基于源码与验收证据完成。
- 本会话中途模型被平台从 `custom-pirten/gpt-6.3-astra` 切换为 `custom-777/deepseek-v4.1-flash-1214`（非主动切换），仅作如实记录。
- 本文件不含密钥、Token、密码或个人隐私。
