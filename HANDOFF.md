# 任务交接单（HANDOFF）

## 1. 任务目标与验收口径
- 当前目标：立绘（Live2D 角色 + 卧室动态背景 + 沉浸式聊天）进入交付前验收与必要打磨。用户已同意「冻结新功能 → 立绘专项验收 → 通过后封版」。
- 用户判断：内部试用可交付；正式版需先通过立绘专项验收。
- 四项验收重点：
  1. 构图与遮挡：桌面/手机/横屏，人物脸部可见，聊天气泡与输入框不长期压脸，键盘弹起不跳动。
  2. 角色生命感：待机呼吸/眨眼、视线跟随是否自然，说话口型准确，说完回到待机。
  3. 场景融合：人物与背景的明暗、色温一致，三层（背景/立绘/UI）看着像一个房间而不是叠图。
  4. 性能与稳定性：切换角色释放旧模型、页面切后台再回来恢复、长时间语音后口型仍正常、手机发热耗电。
- 已知验收缺口：本会话环境读不到 CUA 截图（模型不支持图像输入），因此透明度、对比度、动效自然度这类目测项尚未验收，不能用布局数字替代。

## 2. 已完成改动
### 本会话实际改动
- `apps/web/src/ChatPane.module.css`：语音转写样式（保留换行、`pre-wrap`、`overflow-wrap`）；播放条宽度 `--voice-bar-width` 与正文宽度解耦；`@media (max-width: 47rem)` 下沉浸对白使用完整安全列宽、历史列表收紧内边距、消息行去掉重复的头像扣减（`.message` gap 与 max-width），带转写气泡 `width: fit-content`，短消息仍按内容收缩。

### 前序会话已完成，本会话仅复核
- `apps/web/src/plugins/voice/voiceLivePlayback.ts`：嘴型 RMS 按 WebAudio `when` 实际播放时间排程；停止/新轮次/欠载/无效 PCM/释放时清理未来定时器与 epoch。
- `apps/web/src/plugins/voice/VoiceCall.tsx`：通话强制请求 echoCancellation/noiseSuppression/autoGainControl 并读取实际生效值；未确认 AEC 时不在 speaking 阶段把自回采当成打断，手动打断保留。
- `apps/web/src/plugins/voice/ChatVoiceRows.tsx`：带 audio 且 `message.content.trim()` 非空时，在语音条下方默认显示文字转写；空白不显示；通话 clip 仍为空 content。
- `apps/web/src/App.module.css`、`apps/web/src/Composer.module.css`：沉浸模式主背景透明化、场景 wash/vignette 伪层（`pointer-events: none`）、玻璃顶栏与输入胶囊；`controls`/`sceneToggle` 分层，隐藏时整层 `inert` + `aria-hidden`。

### 立绘相关文件（工作区已存在，本会话只读复核，未修改）
- `apps/web/src/plugins/live2d/`：`Stage.tsx`、`BedroomBackground.tsx`、`sceneGaze.ts`、`stageContext.tsx`、`ModelLibrary.tsx`、`stage.module.css`、`bedroom.webp`、`bedroom.mp4`、`seascape.svg`。
- `packages/live2d-stage/src/`：`gaze.ts`、`life.ts`、`stage.ts`、`index.ts`、`types.ts`。
- `apps/server/internal/api/live2d_manage.go`。
- 注意：上述新增文件多为未跟踪状态（`git status` 中为 `??`），尚未纳入版本控制；不提交则新环境无法运行立绘。

## 3. 已验证状态
### 已真实执行
- 经用户授权，在独立 Edge 窗口（未占用用户其它标签页）访问 `https://127.0.0.1:4311`，进入 `/companions/dafeiyu` 真实聊天页，用无障碍树量取实际布局：
  - 492px 视口：历史长消息正文 289px → 337px，短内容仍 65px，语音转写 168px → 356px，播放滑条 140px 不变。
  - 沉浸对白转写在 492 / 609 / 2552px 视口分别为 432 / 481 / 480px，当前样本完整显示、无需滚动。
  - 点击「隐藏聊天界面」后输入框、菜单、转写退出交互与可访问性树；恢复后全部回来。验收结束后窗口已恢复原始尺寸。
  - 静态复核（非运行验证）：`Stage.tsx` 用 `cancelled` 标志 + 幂等 `release()` 处理卸载与加载竞态；`stage.ts dispose()` 释放 rAF、gaze、life、ResizeObserver、媒体查询、动作、模型、渲染器与 canvas；`BedroomBackground` 按 `document.hidden` 与 `prefers-reduced-motion` 控制视频播放。未发现确定缺陷。
  - 本次续接复核：`git ls-files --others --exclude-standard` 确认 Live2D 新增源码/后端管理文件仍未跟踪；`bedroom.mp4` 为 16,170,201 bytes，`bedroom.webp` 为 395,182 bytes。`routes.go` 已调用 `serveLive2DManage`，`slot.tsx`/`BedroomBackground.tsx` 已引用场景资源；`seascape.svg` 在源码中没有引用，暂不应纳入交付范围。仓库内没有独立许可/来源文件，但用户已明确确认卧室视频与首帧允许随项目再分发。
  - 本次续接的独立 Edge 窗口无障碍树复核（约 619px 窗宽）显示：对话消息区 bounds 573×171，文字转写 bounds 481×107，消息编辑器 bounds 573×55，输入框 bounds 467×45；这些是可测布局证据，不等同于透明度、遮挡或动效自然度验收。

### 未执行 / 未验收
- 环境侧变更（2026-12-27）：经用户授权直接修改 DSH profile，在 `C:\Users\31674\.dsh\profiles\desktop\cordis.patch.yml` 的 11 个 provider 上写入 `retryPolicy`（maxRetries 3，退避 1500/10000/0.25，可重试码在默认 6 种外增加 `PI_AI_ERROR`）。已验证：配置文件 11 处 `retryPolicy` 存在、462 行、原件备份于 `E:\Codes\_tmp\20261227-dsh-llm-retry\backup\cordis.patch.yml.orig`。子代理报告的端到端重试日志未能由主会话独立复现（该会话原始日志仅存 header，`.dsh\logs` 无匹配），此项按「子代理声明」对待。
- 结论修正：DSH 的 `@deepseek-ai/dsh-llm-retry` 本来就在运行（默认会重试 503 等），此前反复失败的真实原因是 `PI_AI_ERROR` 不在默认可重试集里；`llm/stream` 无法区分是否已输出，不可用于重放。
- 未运行 `npm run build`、`typecheck`、`test`、`test:e2e`、`lint`、`format:check`。项目规范要求未获明确授权不得自行加跑。
- 未验收：透明度与对比度目测、真机动效手感、嘴型实际听看、长时间运行稳定性、360–430px 真机布局；当前 CUA 截图仍因 `MODEL_DOES_NOT_SUPPORT_IMAGES` 不可读。
- 本次续接的两个专项只读子代理均因运行时 `PI_AI_ERROR` 中断，未产生可采信结论；主会话已用源码/状态证据替代其审计，不把失败当作通过。
- 立绘专项子代理（portrait-life / portrait-motion / portrait-layout / portrait-lips）全部因运行时错误 `PI_AI_ERROR` 中断，未产出可采信结论；`E:\Codes\_tmp\20261227-portrait-*` 下没有可用证据。其未完成状态不等于通过，也不等于失败。

## 4. 下一步立刻执行
1. 由用户在 Edge 可读截图环境或 360–430px 真机完成四项目测/手感验收：构图遮挡、角色生命感、场景融合、稳定性；本会话不能用坐标数据顶替。
2. 用户已确认卧室素材允许随项目再分发，因此 `bedroom.mp4` / `bedroom.webp` 与已引用的 Live2D 源码、后端管理文件属于交付范围；`seascape.svg` 仍是未引用待排除项；不要顺手把 `apps/world` 的大量删除一起提交。
3. 手机真机 360–430px 复查长消息、短消息与语音转写，并确认键盘弹起时人物不跳动、气泡不压脸。
4. 需要跑 `typecheck` / `test` / `test:e2e` 时先向用户明确请求授权，只跑指定项并如实报告结果。
5. 四项验收通过即封版：不再追加动作系统、换装、天气等新功能。

## 5. 关键约束与已排雷事项
- 不重复启动第二个 `npm run dev`；开发服务监听 `0.0.0.0:4311`，应保持运行。
- 不修改卧室背景素材、背景播放逻辑和 Live2D stage 协议。
- 不为语音通话 clip 新增不存在的 transcript 字段；普通语音消息的转写来自 `Message.content`。
- 不回滚工作区既有改动：`apps/world/**` 的大量删除、`docs/plugin-authoring.md`、`eslint.config.mjs`、`package.json`、`scripts/*.mjs`、`tests/e2e/chat.spec.ts` 等均非本任务产生。
- 工作区存在未跟踪的 `.dsh/` 目录，提交前先确认其用途，不要盲目入库。
- 平台在本会话中途把模型从 `priten2/gpt-6.3-astra` 切换为 `custom-777/deepseek-v4.1-flash-1214`（非主动切换），仅作如实记录；后续会话请勿再中途切换模型。
- 本环境 CUA 截图不可读（`MODEL_DOES_NOT_SUPPORT_IMAGES`），只能读无障碍树与尺寸数据。
 - `HANDOFF.md` 不含密钥、Token、密码或个人隐私。

## 6. 本次提交与推送
- 用户已确认提交当前工作区全部改动（不含未跟踪的 `.dsh/`）。
- 提交：`4d9aae148e62d4adfe43cff04335c5626af3a61a`（`feat: ship immersive Live2D chat and remove world bundle`）。
- 分支：`main`；已推送到 `origin/main`，远端 ref 已核对为同一哈希。
- 未运行 build、typecheck、测试、lint 或格式检查；本次只完成提交与推送。
- 当前工作区仅保留未跟踪的 `.dsh/`，按用户选择未纳入提交。
