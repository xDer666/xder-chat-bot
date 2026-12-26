# XDerChatBot Go 后端架构契约

本文件说明最终 Go 后端的模块边界与实现约束。共享 DTO 以 `apps/server/internal/domain/types.go` 和前端 `packages/contracts/src/index.ts` 为准；Go 的 JSON 字段名、状态值、错误响应和 SSE 事件必须与前端完全兼容。

## 顶层约定

- Go 模块根目录：`apps/server`，模块名 `xder-chat-bot/server`，Go 1.26.0。依赖：`modernc.org/sqlite v1.64.0`、`github.com/k2-fsa/sherpa-onnx-go v1.13.8`；`go.mod` / `go.sum` 一并提交。
- 命令入口：`cmd/xder-server`（HTTP/HTTPS 服务与静态前端）、`cmd/xder-cert`（本地证书 CLI）、`cmd/xder-diagnostics`（只读诊断日志 CLI）。
- 后端代码按 `internal/{api,chat,config,contextwin,diagnostics,domain,history,localcert,memory,model,persona,replyfmt,store,voice}` 分层；路由、业务、数据、语音和诊断各有独立包。
- Go 测试用标准 `testing` 写成同包 `_test.go`，由根命令 `npm run test:go` 以 `CGO_ENABLED=1 go -C apps/server test ./...` 运行；测试代码不改变运行接口。
- 所有持久化时间使用 UTC RFC3339 毫秒字符串（如 `2026-12-24T06:18:27.528Z`）。
- SQLite 已有数据目录 `chat.sqlite` 必须原地兼容；迁移 `001`–`006` 已原样内嵌在 `internal/store/migrations`，已发布迁移不得改写。
- 除 `internal/voice` 对 `sherpa-onnx-go` 的 cgo 绑定外，其余包保持纯 Go、可跨 Windows/Linux 编译。运行 `xder-server` 需要与二进制同目录的 sherpa/onnxruntime 原生库；由根构建 helper 复制（见末节）。

## 包与接口

### `internal/config`（基础层）

`ModelConfig{Mode, BaseURL, Endpoint, Model, APIKey}`；主要入口 `ReadDataDir`、`ReadPort`、`ReadLANEnabled`、`ReadListenHost`、`HTTPSDisabled`、`HTTPSForced`、`CertificateDirectory`、`ReadHTTPSOptions`、`ReadModelConfig`、`ResolveModelConfig`、`ToModelSettingsRequest`、`PublicModelSettings`、`DefaultVoiceRoot`。

- `XDER_DATA_DIR` 必须为绝对路径；默认 Windows `%LOCALAPPDATA%/XDerChatBot`、macOS `Application Support/XDerChatBot`、Linux `$XDG_DATA_HOME/xder-chat-bot`。
- `XDER_PORT` 为 1–65535，默认 4310；默认监听 `0.0.0.0`，`XDER_LAN=0/false` 仅监听 `127.0.0.1`。
- `XDER_HTTPS=0/false` 禁用 HTTPS；`XDER_HTTPS=1/true` 要求证书缺失即失败；`XDER_TLS_DIR` 覆盖证书目录。模型模式默认 `mock`，OpenAI 模式 endpoint 为 `<base>/chat/completions`；base URL 禁止凭据/query/fragment，非环回只允许 HTTPS；API Key 去除空白并校验可作 HTTP header。
- `XDER_VOICE_DIR` 优先于 `<dataDir>/voice`。

### `internal/store`（基础层）

`Open(dataDir) (*Store, error)` / `Close()` 管理会话、消息、模型设置、会话上下文设置与摘要、生成落库和音频替换；`ListSessions`、`GetSession`、`GetSessionWithPositions`、`CreateSession`、`SaveSessionSettings`、`GetContextSummary`、`SaveContextSummary`、`GetModelSettings`、`SaveModelSettings`、`StartGeneration`、`FinishGeneration`、`GetMessageRecord`、`ReplaceMessageAudio` 等保持领域接口。

- 使用 `database/sql` + `modernc.org/sqlite`（纯 Go 驱动）；`SQLite` 启用 `foreign_keys`、`busy_timeout=5000`、`journal_mode=WAL`。
- 迁移从内嵌的 `internal/store/migrations/001..006_*.sql` 读取，按编号连续校验并以 `schema_migrations` 记账；已有库升级前生成备份；失败迁移整体回滚；`PRAGMA quick_check` 与空间检查在打开流程内完成；空库首次建库无需备份。
- 启动后把遗留 `streaming` 消息标记为 `failed`；会话、消息列表返回非 nil 空切片（JSON 为 `[]`）；标题前 60 个 Unicode 字符；`FinishGeneration` 只更新仍在 `streaming` 的首条 assistant，额外 assistant 消息插入，失败整体回滚。
- 会话设置与滚动摘要、模型设置均持久化于 SQLite；`SaveContextSummary` 仅在边界推进时写入并报告是否更新。

### `internal/localcert` + `cmd/xder-cert`（基础层）

`Ensure(force, quiet bool) (Set, error)`；`Set` 给出目录、`ca.crt` / `ca.key` / `xder-local-ca.cer` / `server.crt` / `server.key` / `server-info.json`、DNS/IP SAN、指纹与有效期等。

- 标准库 `crypto/x509` 实现 RSA 3072 本地 CA（10 年）和 RSA 2048 服务器证书（365 天）；SAN 含 localhost、主机名、127.0.0.1、::1 与所有非回环 IPv4；私钥权限 0600。
- CA 可用时复用，仅重签过期（剩余 <7 天）、SAN 变化或公私钥不匹配的叶子；CA 变化才重建设备信任。
- `xder-cert` 支持 `--force`、`--quiet`，失败输出中文错误并以非零退出；不调用 PowerShell、OpenSSL 或 Node 证书脚本。

### `internal/replyfmt`、`internal/history`、`internal/persona`（规则层）

- `replyfmt.SplitReplySegments`、`SplitLongSpacedReplies`、`FormatDailyChatReplies`、`LongReplyThreshold = 20`：保留代码围栏/行内代码保护、`||` / `｜｜`、小数与英文缩写保护、Markdown 放行及 Unicode 计数。
- `history.BuildConversationHistory(messages, joiner)`：用户消息带 `[用户一（姓名）]` 前缀；跳过空/失败 assistant；连续 assistant 用 joiner 合并。
- `persona.CompanionPersona`、`persona.VoiceCallGuidance`：固定陪伴人设与语音通话指引，不写入消息历史。

### `internal/contextwin`（规则层）

`DeriveBudget(requestedWindowTokens)` 按窗口百分比推导预算（输出预留 8%、压缩触发 80%、压后目标 60%、最近原文 45%、摘要上限 8%、记忆召回 2%、压缩块 15%）；`EstimateTokens`、`ClipToTokenBudget`、`FitHistoryToBudget`、`GroupContextTurns`、`FormatContextSummary` 提供保守 token 估算、裁剪、按轮分组和摘要格式化。

`NewCompactor(store, options)` 以单会话单飞执行后台滚动摘要：90 秒超时；失败、取消或边界未推进不写入新边界；成功后以 `CompactionEvent` 通知 started/finished/failed（含 boundary、summaryTokens、reason 等）。观察器 panic 不影响压缩；`Shutdown` 等待进行中的任务。

### `internal/memory`（记忆）

`ReadSettings(dataDir) Settings`、`NewClient(settings, logf) *Client`；`Client` 满足 `domain.MemoryService`（含详细 Recall/Remember、Status、Shutdown）。

- 读取 `<dataDir>/memory-settings.json` 并接受 `XDER_MEMORY_ENABLED` / `XDER_MEMORY_URL` 覆盖；仅接受环回 HTTP origin；召回走 MCP JSON-RPC `/mcp` 的 `tools/call memory_search`（hybrid、会话标签、limit、max_response_chars）；写回 `/api/memories`。
- 详细召回状态包括 disabled、empty-query、cooldown、empty、hit、failed，并记录耗时、HTTP 状态与错误；调用方取消失败不当熔断；15 秒熔断、30 秒限频日志、5 秒写超时与 `Shutdown` 等待 pending 写回。
- 记忆服务不可用时生成降级为无记忆，不阻断回复；每个会话使用独立标签 `xder:session:<会话ID>`。

### `internal/model`（聊天核心）

`New(cfg config.ModelConfig, mockDelay time.Duration) domain.ModelStream`、`Probe(ctx, cfg) error`。

- mock 模式按三段延迟出流，支持 `/disconnect`；OpenAI 模式请求 Chat Completions SSE，固定 `reasoning_effort: low`，上游 400/422 时去掉该字段重试；`Probe` 不带思考等级且要求非空文本。
- 校验 `text/event-stream`、逐事件解析并必须收到 `[DONE]`；禁止重定向；非 2xx/非 SSE 返回带状态、MediaType、截断 BodyExcerpt 的结构化错误；取消透传。
- 每次上游尝试通过 `domain.ModelObserver` 报告 `upstream_attempt`（attempt、reasoningEffort、durationMs、status、ok、mediaType、hasBody、error 等）；观察器 panic 隔离；错误支持 `domain.DiagnosticError`。

### `internal/chat`（聊天核心）

`NewGenerations(store, audio, memory, compactor, speakers, diagnostics)`；`Generations.Prepare`、`Stop`、`Shutdown`；`PreparedGeneration.Run(emit)` 与 `Disconnect()`。

- 准备阶段校验会话、单会话单一活动生成、generationId 唯一，去空白，处理声纹姓名学习与语音附件存储；运行阶段依次写 start 事件、召回记忆、按预算构造历史、调用模型、切分/格式化回复、以事务写入最终消息并发出 end；空白/错误变成明确的 `complete`/`stopped`/`failed` 终态。
- 人设、语音指引、记忆块、摘要和裁剪后的历史按预算拼装；停止、客户端断开与 Shutdown 区分取消原因并等待落库；`Shutdown` 同时等待后台记忆写回与压缩。
- 每轮诊断：`BeginTurn` 后写 `turn_started`，记录 `memory.recall`、每次 `model.upstream_attempt`、完成后的 `turn_snapshot`（请求 messages 全文、预算、记忆注入、摘要边界、上游尝试耗时、输出与错误），再异步追加 `memory.write` / `memory_write`、`compaction` 与 runtime 日志；写诊断失败绝不影响生成或落库。

### `internal/diagnostics` + `cmd/xder-diagnostics`（诊断，F17/Q21）

`New(dataDir) *Diagnostics` / `NewWithOptions`；`RegisterSecret`、`Debug/Info/Warn/Error`、`BeginTurn`、`TurnJournal.Append`、`DescribeError`。

- 日志位于 `<dataDir>/logs/runtime/YYYY-MM-DD.jsonl` 与 `<dataDir>/logs/turns/YYYY-MM-DD/<generationId>.jsonl`（按本地日期、版本 v=1、每行一条 JSON、UTC 毫秒 ts）；generationId 文件段不匹配安全模式时编码成 `invalid-<hex>`。
- 默认保留 30 天，`XDER_LOG_RETENTION_DAYS` 只接受 1–3650 整数；文件 0600、目录 0700；写入失败只限频写 stderr，从不 panic/阻断业务。
- 脱敏敏感键名与已注册 secret（序列化字符串中替换 `[REDACTED]`）；循环错误标 `[Circular]`；非有限数、bigint 等安全序列化；并发写加锁。
- `xder-diagnostics` 只读提供 `list [--limit N]`、`latest [--full] [--json]`、`show <generationId> [--full] [--json]`、`runtime [--limit N] [--level warn|error] [--grep 文本] [--json]`；支持 `--opt=value`、`--help/-h`、`XDER_DATA_DIR` 校验；坏行跳过；未知命令打印 usage 并以 1 退出。

### `internal/voice`（语音层）

`ResolveActiveVoiceID`、`ResolvePaths`、`DecodePCM16WAV`、`NewAudioStore`（SaveWAV/Read/Remove）、`NewSpeakerProfiles`（Identify/LearnName/DisplayName）、`NewAsrService`（Status/Load/Transcribe）、`NewBreezeService`（Status/BaseURL/Prepare/Shutdown）；`Defaults` / `DefaultVoiceID` 保留固定音色默认值。

- WAV 支持 16000/24000 Hz 单声道 16-bit PCM；音频存 `<dataDir>/voice-messages/<uuid>.wav`（原子写）；声纹阈值 0.55/0.62、加权更新、原子 JSON 持久化与姓名正则。
- SenseVoice ASR 与 CAM++ 声纹使用 `github.com/k2-fsa/sherpa-onnx-go/sherpa_onnx`，依赖 cgo；Breeze 由后端按需启动 `breeze-server`（自由端口、`--host 127.0.0.1`、`--voices-dir`），健康/加载轮询最长 120 秒、退出监控、关闭时终止子进程；Windows 隐藏窗口由 `_windows.go` 构建标签处理。
- 模型和 `breeze-server` 由 `npm run voice:setup` 安装到数据目录 `voice/`，不随程序打包。`sherpa-onnx-go v1.13.8` 运行时需要 `sherpa-onnx-c-api` 与 `onnxruntime` 动态库；Windows 用 `x86_64-pc-windows-gnu` 等目录的 DLL，Linux 用对应架构的 SO，由构建 helper 复制到二进制旁（见末节）。

### `internal/api`（协议层）

`Options{DataDir, InitialModel, MockDelay, AllowLAN, WebRoot, VoiceRoot, Memory, DisableMemory, Diagnostics}`；`New(options) (*Server, error)`、`(*Server).Handler() http.Handler`、`(*Server).Close() error`。

- 路由覆盖 `/api/v1/status`、`/memory/status`、`/model-settings`（读取/保存/测试）、`/sessions`（列表、创建、详情、设置、生成与停止）、消息音频上传/回放，以及 `/voice/status|prepare|tts|voices|transcribe`；音频回放支持 `Accept-Ranges: bytes`、单区间 206/`Content-Range`、非法区间 416、无 Range 200。
- 严格 JSON 校验（拒绝未知字段、尾随内容、错误类型）；Host 校验与同源策略只允许回环和可信私有 LAN（`10/8`、`172.16/12`、`192.168/16`）；安全头、API no-store、SSE 流式响应；静态资源只从允许的 `WebRoot` 提供并防路径穿越。
- 角色立绘资产只读路由：`GET|HEAD /api/v1/live2d/<相对路径>` 把 `<DataDir>/live2d/`（Windows 为 `%LOCALAPPDATA%/XDerChatBot/live2d/`）映射成 HTTP，只放行 `.json .moc3 .png .webp .jpg .wav .mp3`，段级校验 + `path.Clean` + 绝对路径前缀校验 + `os.Root` 双重防越界，目录本身只回答 204（`packages/live2d-stage` 加载前会探测模型目录）；`GET /api/v1/live2d/descriptor` 返回当前模型描述文件并把 `rootPath` 改写成同源的 `/api/v1/live2d/models/<id>/`；三个运行时脚本（Cubism Core、pixi、pixi-live2d-display）走固定文件名白名单 `/api/v1/live2d/runtime/{live2dcubismcore.min.js,pixi.min.js,cubism4.min.js}`，`XDER_LIVE2D_MODEL` 可指定默认模型。模型与运行时脚本是使用者的本机资产，不入库；模型文件与运行时脚本按 `Cache-Control: public, max-age=31536000, immutable` 长缓存（路径即版本），`descriptor` 接口保持 `no-store`（它反映当前选中的模型）。
- `Close` 幂等：停止接收新请求，取消并等待活动生成（含落库、记忆回写与后台压缩），等待活动请求、关闭 Breeze、释放静态根与 SQLite。

### `cmd/xder-server`（装配与运行）

- 读取数据目录、端口、监听主机与 LAN 开关；未禁用的 HTTPS 由 `localcert.Ensure` 准备证书，准备失败时在 `XDER_HTTPS=1` 下报错，否则中文警告并回退 HTTP。
- 静态前端根按 `XDER_WEB_ROOT`、工作目录及可执行文件相对路径寻找含 `index.html` 的目录；`api.New` 装配存储、模型、语音、记忆和诊断。
- 使用 `net/http.Server`（`ReadHeaderTimeout` 10 秒）；监听失败关闭应用；SIGINT/SIGTERM 后在 30 秒上下文中优雅关闭 HTTP 与 `Server.Close`。

## 工具链与构建契约

- `scripts/build-server.mjs`：`CGO_ENABLED=1` 构建三个命令到 `apps/server/bin`（Windows 同样加 `.exe`），成功后为 `xder-server` 复制当前平台运行库；Go 编译器缺失或 cgo 缺 C 编译器时给出明确可操作提示。`npm run build` 先 `tsc -b` 与 Vite 构建，再调用它。
- `scripts/run-xder-go.mjs`：`start` 只启动已构建的 `xder-server`，缺二进制/运行库时会提示先 `npm run build`，不回退 `go run`；`cert` / `diagnostics` 优先已构建 bin，否则 `go -C apps/server run ./cmd/<name>`；`test` 执行 `CGO_ENABLED=1 go -C apps/server test ./...`；参数与退出码原样转发。
- `scripts/dev.mjs`：Vite 4311 热更新，Go 后端固定 HTTP 4310 由 Vite 代理，证书经 `xder-cert` 准备（失败回退 HTTP），保留 4312 证书安装页与可选记忆 sidecar；轮询 `apps/server` 下 `.go` / `.sql` / `go.mod` / `go.sum` 的 mtime/size，在 `os.tmpdir()`（或 `XDER_DEV_BUILD_DIR` 下）的本次运行目录构建 `xder-server` 并复制运行库，成功后重启后端；退出时结束进程树并清理临时目录，不污染仓库。
- 运行库来源与清单：`scripts/lib/go-toolchain.mjs` 用 Go 模块缓存定位平台绑定目录，Windows 复制 `sherpa-onnx-c-api.dll`、`onnxruntime.dll`，Linux 复制 `libsherpa-onnx-c-api.so`、`libonnxruntime.so`（另有对应 ARM64/Apple 映射）；启动时前置相应动态库搜索路径，Linux 构建额外加入 `$ORIGIN` rpath。`scripts/lib/paths.mjs` 统一数据目录/证书目录/LAN 地址的 Node 侧解析。
- CI（`.github/workflows/ci.yml`）在 `windows-latest` / `ubuntu-latest` 上通过 `actions/setup-go@v5` 读取 `apps/server/go.mod` 并缓存 `go.sum` 对应模块，安装 Node 24、Linux gcc / Windows MinGW-w64，再执行 `npm ci`、lint、build、全部测试与 Playwright。
- 旧的 TypeScript 后端与旧 Node 证书/诊断脚本已清理；`apps/server` 只参与 Go 模块，根 npm scripts 只面向 Go、前端与保留的 Node 工具脚本。命令与原生库使用细节以 README 为准。
