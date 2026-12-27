# XDerChatBot 插件体系外挂化 · 交接单

> 当前状态：A/B/C 已完成；C 阶段窄测试已通过。最终测试、提交与推送由当前会话执行；未执行 npm build/lint/test:e2e。

## 1. 任务目标与验收口径

- 目标：把插件体系收敛为「默认外挂，原生是例外」；宿主只保留进程/生命周期、配置/权限、提示词/工具/路由注册、UI 槽位与沙箱，插件负责功能。
- 验收：iterative-persona 作为宿主内置、随宿主发布的声明式 MCP 包；Core 生命周期保持；旧 Go 实现删除；行为等价、文档与测试同步。

## 2. 已完成改动

### A：Native / Kind / Core 语义
- `apps/server/internal/pluginhost/packages.go`：`Native` 只表示编译进宿主的 Go 运行时；`core-chat`/`live2d` 为 `Kind=builtin` 且不设 Native；voice/terminal/proactive 保持 `Kind=native` + `Native=true`。
- `apps/server/internal/pluginhost/manager.go`、`apps/web/src/plugins/PluginSettings.tsx`：UI/运行时不再把 Native 当作 official/core 或 iframe 判据。
- `apps/server/internal/api/core_plugins_test.go`、`apps/server/internal/pluginhost/packages_test.go`：补充核心包形态与槽位断言。

### B：声明式动态提示词与扩展
- `apps/server/internal/pluginhost/declarative.go`、`declarative_extensions.go`、`packages.go`：支持 `systemPrompt.sections`、hiddenTools、toolRules、变量展开、诊断工具、缓存、失败隔离与请求取消。
- `apps/server/internal/api/declarative_prompt_test.go`、`apps/server/internal/pluginhost/declarative_system_prompt_test.go`、`apps/server/internal/pluginhost/testdata/`：覆盖动态 system 段和 API 上游 system 段。
- `docs/plugin-authoring.md`、`docs/plugin-system.md`、`scripts/validate-plugin.mjs`：同步声明式包契约。

### C：iterative-persona 外挂化
- `apps/server/internal/pluginhost/builtin.go`：`//go:embed` 内嵌 `builtin/iterative-persona`，启动时释放到 `<dataDir>/builtin-plugins/iterative-persona/`；覆盖前拒绝 symlink/non-directory 路径；强制 `Official=true`、`Core=true`、`Native=false`、`Kind=mcp`。
- `apps/server/internal/pluginhost/builtin/iterative-persona/`：新增 `plugin.json` 与 Node MCP `server.mjs`、`state.mjs`、`prompt.mjs`、`tools.mjs`，保留状态文件、提示词、工具 schema、诊断和原子写行为。
- `apps/server/internal/pluginhost/declarative.go`、`declarative_extensions.go`、`apps/server/internal/mcpbridge/client.go`：MCP 运行时接线；单请求超时只取消请求，不杀共享进程；Stop/Close 负责进程回收。
- 删除 `apps/server/internal/iterativepersona/` 下旧 Go 实现与测试；`apps/server/internal/chat/generations.go`、`voice_call.go` 改为通过插件 runtime/resolver 获取能力。
- 新增 `apps/server/internal/pluginhost/builtin_test.go`、`iterative_persona_test.go`，并更新 `core_plugins_test.go`；文档同步 iterative-persona 的声明式归属和测试路径。

## 3. 已验证状态

- Node24：`E:\Env\node24\node.exe --test apps/server/internal/pluginhost/builtin/iterative-persona/mcp/state.test.mjs apps/server/internal/pluginhost/builtin/iterative-persona/mcp/stdio.test.mjs`：4 pass / 0 fail。
- Go（从 `apps/server`，PATH 前置 `apps/server/bin`，`CGO_ENABLED=1`）：`go test ./internal/pluginhost ./internal/api -run 'Declarative|Builtin|Package|Iterative|Core' -count=1 -v`：pluginhost 与 api 全部通过；C 集成、资源释放、核心生命周期、动态提示词断言均通过。
- `git diff --check`：无空白错误（Git 仅提示 Windows 工作树 LF/CRLF 转换警告）。
- 未运行：`npm run build`、`npm run lint`、`npm run test:e2e`、完整 `go test ./...`、浏览器实机验收。

## 4. 下一步立刻执行

1. 当前 C 目标已完成；本次用户已要求执行最终测试、提交并推送。
2. 若用户要求首版全量验收，再按 AGENTS.md 另行明确授权运行完整 Go/前端/浏览器验收；不要把当前窄测试扩大成默认全量验证。

## 5. 关键约束与已排雷事项

- 不要恢复或重新引入 `apps/server/internal/iterativepersona/`；PersonaPanel 继续读取现有 diagnostics 字段和 `iterative_persona_edit` 工具名。
- 不要改 `apps/desktop`，不改已发布 SQL 迁移；不要覆盖工作区已有 A/B 改动。
- 第三方磁盘包不能声明 Core；`Core` 由宿主设置。官方 iterative-persona 资源内嵌但走统一 MCP 声明式运行路径。
- Node 使用 Node24；Go 窄测试在 Windows 需要先把 `apps/server/bin` 放到 PATH 并设置 `CGO_ENABLED=1`。