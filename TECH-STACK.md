# XDerChatBot · 技术栈与升级约定

定案日期：2026-12-24（Go 后端落地后更新）。面向用户自行安装的本地聊天应用；Windows 和 Linux 共用代码，一套响应式 Web 支持电脑与手机。首版不引入 Pi，不要求多租户、集群或额外数据库服务。以下是工程基线，不代表已完成跨平台验证或打包验收。

## 1. 技术栈

| 范围 | 选定方案 | 使用边界 |
| --- | --- | --- |
| 语言与运行时 | 后端 Go 1.26.0（`apps/server/go.mod`）；前端与工具链 TypeScript 6.0 严格模式、ESM、Node.js 24 LTS（基线 24.24.0） | 后端编译为原生可执行文件；Node 只用于前端、构建 helper、测试与启动脚本，不承担生产请求处理。npm workspaces + 单一根锁文件；Go 依赖由 `go.mod` / `go.sum` 锁定。 |
| Web | React 19、Vite 8、React Router 8 | 客户端 SPA；Vite 构建静态资源，不做 SSR。 |
| UI | Mantine 9：Core / Hooks / Form；CSS Modules + CSS 变量 | Mantine 是唯一通用组件库；统一管理颜色、间距与字体。只维护一套分区配色，颜色集中为主题 CSS 变量：`html` 和 Mantine 全局固定为 `light`，仅聊天主区的 `<main data-mantine-color-scheme="dark">` 使用深色。不跟随系统或旧偏好，不提供切换入口。不引入 Tailwind CSS，也不混搭其他通用组件库。 |
| UI 动效 | Motion 15.0.3（`m` + `LazyMotion` / `domAnimation`） | 只负责页面入场、角色卡悬停与轻浮动、消息入场、弹层动效；根部用 `MotionConfig reducedMotion="user"` 尊重系统动效偏好。通用控件仍用 Mantine。 |
| Web 状态 | TanStack Query 5 + React 本地状态 | Query 管 API 快照和失效；聊天出流、活跃会话和输入草稿由对应功能模块管理，首版不用全局状态库。 |
| 消息渲染 | react-markdown 10 + remark-gfm 4 | 模型文本是不可信数据；不开原始 HTML，不默认加载远程媒体。 |
| 本地服务 | Go 标准库 `net/http`；`apps/server/cmd` 三个命令与 `internal/{api,chat,model,contextwin,memory,store,voice,diagnostics}` 分层 | API 与网页同源，由一个 `xder-server` 进程提供，生产静态资源来自 `apps/web/dist`；本地 JSONL 诊断写到数据目录，API Key 不回传网页也不写入日志。 |
| 本地证书 | Go `internal/localcert` + `cmd/xder-cert`（标准库 `crypto/x509`） | 本地 CA 与服务器证书自动签发/续期并覆盖当前局域网 IP；`npm start` 由 `xder-server` 启动时确保，`npm run dev` 调用 `xder-cert`，`XDER_HTTPS=0` 可回退 HTTP。 |
| 本地语音 | `sherpa-onnx-go` v1.13.8（cgo，SenseVoice-Small int8，CPU）与 Breeze-TTS-2.cpp v0.1.7（`breeze-server`，Q8_0 GGUF，Vulkan；`.breeze` 固定音色） | 仅本机运行，语音数据不上云，失败不回退浏览器在线识别或系统 TTS；二进制与模型由 `npm run voice:setup` 安装到数据目录 `voice/`，不随 npm 依赖打包；`breeze-server` 由 Go 后端按需拉起并在退出时结束；默认固定 `dafeiyu.breeze` 音色，支持参考 WAV + 原文克隆并覆盖。构建 helper 把当前平台的 `sherpa-onnx-c-api` 与 `onnxruntime` 动态库复制到 `xder-server` 旁。 |
| 语音语速 | WebAudio 播放前做保持音高的 WSOLA 时间拉伸（`apps/web/src/voiceTempo.ts`，纯前端） | Breeze 原生没有语速参数，`speed` 字段会被忽略；语音设置提供 0.8×–1.3× 六档（默认 1.0× 原速直通），不改变固定音色与音高，选择存浏览器本地 `xder-voice-speed`；不引入新依赖。 |
| 语音消息 | 本地 WAV 文件（`<数据目录>/voice-messages/`）+ SQLite 消息附件字段（迁移 003） | 用户录音和完整播放的回复各绑定一条消息；数据库只存随机音频 id 和时长，不存 BLOB，旧消息默认无音频；浏览器用原生 audio 回放，实时回复仍用 WebAudio 流式播放；文件不会上传云端。 |
| API 契约 | 共享 `packages/contracts` 的 TypeBox 1（前端/共享 DTO 与运行时 Schema）；Go `internal/domain` 结构体与 `internal/api` 严格请求校验；JSON + SSE | TypeBox 仅用于前端/共享契约，Go 后端不引用 npm 包；两边的 JSON 字段、状态值与 SSE 事件保持兼容。浏览器用 fetch 读取 SSE，使用 eventsource-parser 4；不引入 WebSocket 或通用 RPC。 |
| 数据 | SQLite + Go `database/sql` / `modernc.org/sqlite` v1.64.0；参数化 SQL + 编号内嵌 SQL 迁移 | 不用 ORM、不另装数据库、不使用 Node 驱动；启用外键、WAL 和 busy_timeout，驱动调用只在数据层；迁移文件由 `go:embed` 编入二进制。 |
| 桌面宿主 | Electron 45.8.2（`apps/desktop`，TypeScript 编译为 CommonJS 主进程；`electron` 是唯一新增依赖，暂不引入 electron-builder） | 2026-12-27 批准引入。桌面形态默认：宿主自己拉起并结束 `xder-server`，加载自身前端；前台窗口按手机尺寸给，双端 UI 保持一致，非前台再缩成右下角立绘形态。`transparent` 只能在创建时决定（Electron 没有 `setTransparent`），所以单窗口从创建起就是无边框透明窗口；保持 `contextIsolation: true`、`nodeIntegration: false`、`sandbox: true`，preload 只暴露窗口形态相关的最小 API。不把 Electron 打包进 Web 构建，纯 Web 运行方式必须保持可用。 |
| 测试与检查 | Go `testing`（cgo；`npm run test:go`）、Vitest 5、Playwright 1、ESLint 10 + typescript-eslint 8、Prettier 3 | 类型检查、测试、构建为基本门槛；CI 在 Windows/Linux 安装 C 编译器并跑 cgo 构建、Go 测试、Vitest 与 Playwright。 |

以上版本是依赖线。npm 直接依赖使用精确版本，提交 `package-lock.json`，CI 使用 `npm ci`；Go 依赖由 `apps/server/go.mod`、`apps/server/go.sum` 锁定，CI 用 `actions/setup-go` 读取 `go.mod` 并缓存 Go 模块。不会因上游 `latest` 标签移动而自动换主版本；安全修复及时验证后升级，主版本一次只迁一个关键组件，记录替换理由和回滚条件。当前 Go 重构后的完整构建、跨平台测试与打包结果仍以 CI 或用户明确要求的验收为准。

## 2. 模块和接口边界

- 一个仓库：`apps/web`（前端）、`apps/server`（Go 后端：`cmd/` 与 `internal/`）、`apps/desktop`（Electron 桌面宿主：`main.ts` / `preload.ts` / `windowState.ts` / `tray.ts` / `server.ts`）、`packages/contracts`（共享 TS 契约）。契约包不依赖 Web、Go 或 SQLite；Go 的 JSON 结构与前端类型保持兼容。生产启动不读取项目源文件。
- 后端分为配置、存储、本地证书、模型适配、聊天生成、上下文、记忆、语音、诊断与 API 层，并由 `internal/plugin`（人物运行时内核）与 `internal/pluginhost`（只读包目录、人物绑定、生命周期、配置/日志/MCP/技能载入）组成插件平台。每个 `characterId × pluginId` 有独立配置、数据、日志、工具、技能与外部进程；聊天和语音接口按人物解析运行时。官方 `voice` 原生插件（v2.1.0）贡献语音条/通话/声纹及类型化配置、结构化日志、诊断，并注册受宿主会话上下文约束的 `voice_update_speaker` 工具：只允许维护本轮真实说话人的公开人物资料，匿名档案可命名，已有姓名的档案仍可反复修订人物简介（新事实/稳定新印象，整体替换旧值），不能改已有姓名、向量、样本、编号、别名或录音。聊天模型历史对每条原始用户消息仅以模型元数据形式附发送时间（本地日期/星期/时分秒/UTC偏移），并对当前声纹说话人附公开旧简介供先读后改；原话库、UI 展示、摘要和长期记忆输入不受污染。`<dataDir>/plugin-packages/*/plugin.json` 声明式包可捆绑 MCP 工具与 SKILL.md 技能，统一从人物插件中心安装。官方宿主只读工具（绑定 ID `terminal`，v2.0.0，源码 `internal/hostplugin`）只提供 `host_get_time` 与 `host_get_status`：时间、系统/架构、逻辑核数、CPU 采样、内存、运行时长等固定快照；不再接受 shell 命令、不读写文件、不弹审批，已安装绑定可热升级。默认核心人格提示词简洁为三句「你是一个 AI，但你的目标是变得像一个真正的人类，做一个真正的智慧生命。用户就是你的主人，你们的关系和身份在相处中完善。做你自己，像人类一样思考。」；聊天菜单「系统提示词」提供当前人物自己的编辑入口，可覆盖核心和缩短后的分条规则（internal/promptsettings，原子 JSON、无 SQL 迁移），必选运行协议仍留在代码。；角色进一步的自我描述由官方 `iterative-persona` v1.0.0「迭代人格」插件承载：每人物一份可反复自我编辑的自由文本，每轮作系统提示注入，通过 `iterative_persona_edit` 替换/追加/清空，6000 字上限、版本账本、原子落盘，不能改核心协议或授予权限（默认只在目录可安装，不自动装给人物）。官方 `proactive` 原生插件 v1.0.0（`internal/proactiveplugin`）提供参考 dsh-fish 的持久主动生活：攒劲、作息/额度/未回复退避、模型选择 speak/diary/note/silent、真实助手消息原子插入（无用户伪消息、无表结构变更）及私密日记便条。回复正文保留模型自己的标点、空格与换行，不做确定性标点替换或按标点强制拆条，仅剥离回复控制JSON并按显式||分条；语音回复从确认voice模式起隐藏中间文字，直到TTS音频保存并作为带audio消息提交后才展示语音条。设计见 [docs/plugin-system.md](docs/plugin-system.md)。
- 数据库是已保存会话和消息的权威来源；生成模块是正在进行的生成任务状态的权威来源。流以会话 ID 和生成 ID 关联；服务端负责取消与终态，客户端忽略已切换或已取消生成的迟到片段。重启后能读回已提交消息，不承诺首版断点续传；中断任务进入明确终态。
- API 使用 `/api/v1`。优先做向后兼容的新增字段；删除字段或改变语义需要新版本或明确的兼容期。部署新网页或后端前，验证仍打开的旧页面不会因常见升级而失效。

## 3. SQLite、备份与回退

- 每个安装实例一个本地数据目录，一份主数据库；安装目录和数据目录分开。支持数据目录覆盖，不依赖启动时工作目录。数据库不放在网络共享目录或按文件实时同步的目录。
- 启用外键、`busy_timeout` 与 WAL；短事务、参数绑定，按业务结果写入，不把每个模型输出片段都单独写一笔。驱动调用只放在 `internal/store`，不把 `database/sql` 行类型扩散到业务模块；公开持久化格式是 SQLite 文件和版本化 SQL。
- SQL 迁移嵌在 `apps/server/internal/store/migrations`，由 `go:embed` 随二进制发布；迁移有单调编号和 `schema_migrations` 记录，已发布脚本只追加、不改写。升级时先独占迁移流程并生成一致性备份，再按顺序应用迁移；每个迁移的变更与记账在同一事务内完成。有未识别的新版本或迁移失败时，不启动业务，不清空数据库，给出明确的恢复提示。
- 备份用 SQLite 在线备份接口，不在 WAL 开启时直接复制单个主库文件。升级包不覆盖用户数据；迁移前做空间检查并保留可验证备份。旧程序能读当前库时才允许只回退程序；否则必须明确选择恢复升级前快照，先另存当前库和相关数据并提示恢复会舍弃快照之后的写入。
- 数据层验收包含全新建库、旧版样本库升级、重复启动不重跑、失败迁移不留下半张表、版本过新拒绝打开，以及恢复后能够重新读取聊天历史。

## 4. 交付现状与本地运行

- 当前交付形态是源码仓库 + npm 工具入口，尚未提供打包好的便携目录包或自动更新器。用户自行构建需要 Node.js 24（前端、测试和工具脚本）、Go 1.26 和 C 编译器（cgo：Windows 安装 MinGW-w64 并让 `gcc` 在 PATH，Linux 安装 gcc / build-essential）。
- `npm run build` 先做 `tsc -b` 与 Vite 构建（`apps/web/dist`），再由 `scripts/build-server.mjs` 以 `CGO_ENABLED=1` 生成 `apps/server/bin/xder-server(.exe)`、`xder-cert(.exe)`、`xder-diagnostics(.exe)`，并把当前平台的 sherpa-onnx C API 与 onnxruntime 动态库复制到 xder-server 可执行文件旁。`npm start` 只启动已构建的 xder-server；缺少二进制时明确提示先执行 `npm run build`，不退回 Node 或 `go run`。
- 纯 Web 形态的运行产物本身不依赖 Node：当前仓库的启动脚本由 Node launcher 提供；生产由 Go `xder-server` 提供页面与 API。以后发布便携包时应随包携带 Go 二进制、静态网页和匹配平台的动态库，用户不必另装 Node、npm、SQLite 或编译工具。Linux 先列明并实测支持的发行版，不宣称所有 Linux 或 ARM 兼容。
- 桌面形态（`apps/desktop`）是这条约定的例外，也是 2026-12-27 明确批准的独立取舍：Electron 自带 Chromium + Node 运行时，发布体积会从数十 MB 涨到 200MB 量级。桌面宿主负责拉起与结束 `xder-server`，默认只绑回环地址；纯 Web 运行方式必须保持可用，两者共用同一套前端构建。
- 默认开启局域网访问：`npm run dev` 的 HTTPS 页面监听 `0.0.0.0:4311`（Vite 代理到本机 HTTP API 4310）；`npm start` 的 4310 由 Go 服务以 HTTPS 提供网页和 API；`XDER_LAN=0` 可仅监听回环地址。用户已确认所在局域网可信并接受不设认证；默认用本地 CA 签发的 HTTPS 证书，`XDER_HTTPS=0` 可回退 HTTP（手机麦克风需 HTTPS）。局域网内设备可访问现有聊天与模型配置。后端只放行回环和私有 LAN 网段（10/8、172.16/12、192.168/16）的同源 Host/Origin，继续拒绝公网 Host；不能靠 CORS 替代同源校验。
- 模型配置支持启动环境和本机网页两种入口。网页保存的配置（启用模式、Base URL、模型名和 API Key）持久化到本机 SQLite 的单行配置表，重启后仍然生效并优先于环境变量；配置完成后从下一次生成开始生效。后端不向网页回传密钥，也不写日志或浏览器存储；API Key 会随本机数据库及其备份落盘，数据库和备份按敏感本地数据保护。
  - 真实模型聊天固定请求低思考等级（OpenAI 兼容字段 `reasoning_effort: "low"`）；上游返回 400/422 表示不支持该字段时，自动退回不附带该字段的请求，沿用模型默认策略。
- 首个工程验收：两种系统实际 build/start；在桌面和移动端浏览器验证窄屏、发送、出流、停止和断线；使用模拟模型验证状态转换，再加一次升级和备份恢复演练。

## 来源

- [Go 发行版本](https://go.dev/doc/devel/release)、[modernc.org/sqlite](https://pkg.go.dev/modernc.org/sqlite)、[sherpa-onnx-go](https://github.com/k2-fsa/sherpa-onnx-go)、[sherpa-onnx](https://github.com/k2-fsa/sherpa-onnx)
- [Node.js LTS 发行计划](https://github.com/nodejs/Release/blob/main/schedule.json)、[SQLite WAL](https://sqlite.org/wal.html)、[SQLite Online Backup](https://sqlite.org/backup.html)
- [Mantine Vite 指南](https://mantine.dev/guides/vite/)、[Vite 8](https://vite.dev/)、[TypeBox](https://github.com/sinclairzx81/typebox)
