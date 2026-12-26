# Agent 工具运行时与沙箱调研

日期：2026-12-25（GitHub 当日快照）。这是桌面/源码调研，不在本机安装或运行候选沙箱；星数和默认分支会变化，实施时锁定版本与提交。

## 1. 结论

需要沙箱，但不能只装一个 shell 工具。成熟的 Agent 都把三件事分开：

1. **工具权限（能碰什么能力）**：工具白名单/拒绝名单、风险等级、会话范围。
2. **审批（何时必须问人）**：按次确认、会话授权、永久规则；模型不能批准自己的动作。
3. **执行隔离（真正做事的进程在哪跑）**：容器、OS 级沙箱或远程 VM，限制文件、网络、凭据和资源。

沙箱只是降低爆炸半径，不是完美安全边界；审批也不能阻止已批准命令造成的破坏。对外部内容（网页、MCP 工具描述、工具返回值、技能文件）一律视为不可信输入。

## 2. GitHub 案例

| 项目 | 做法与隔离边界 | 可借鉴 | 对我们的局限 |
| --- | --- | --- | --- |
| [OpenClaw](https://github.com/openclaw/openclaw) | 本地 Gateway + 多聊天渠道/原生客户端的个人助理。沙箱默认关闭；可设 off/non-main/all，作用域 agent/session/shared；默认 Docker，另有 Podman、SSH、OpenShell、Crabbox。exec、process、ls/read/write/edit/apply_patch 可进沙箱；Gateway、插件、MCP 工具默认仍在宿主；elevated 可绕出沙箱。 | 最像“大肥鱼”的完整脚手架：工具策略、执行审批、MCP、Skills、内存与多渠道。明确区分工具策略/沙箱/提权。 | 默认不沙箱，且 MCP/插件仍在宿主；不能照搬默认值。体量很大，不适合直接嵌入我们的 Go 后端。 |
| [OpenAI Codex](https://github.com/openai/codex) | 终端编码 Agent。权限配置含 ReadOnly / WorkspaceWrite / DangerFullAccess；执行策略有前缀规则，避免自动放行 shell、解释器等宽泛前缀；命令失败需审批。源码已有 Seatbelt、Linux seccomp、WindowsRestrictedToken、WindowsMxc 多种 SandboxType。 | 权限档位、execpolicy、危险命令识别、审批 UX、沙箱失败不降级到弱策略。 | 整个 Rust Agent 不适合嵌入；官方文档站本次抓取 403，结论来自仓库源码与 MXC 适配说明。 |
| [Anthropic sandbox-runtime (srt)](https://github.com/anthropics/sandbox-runtime) | Apache-2.0，轻量库/CLI。Linux 用 bubblewrap + 网络命名空间；macOS Seatbelt；Windows 用专用 srt-sandbox 本地账户、写入受限令牌、工作树 ACL、按账户 SID 的 WFP 出站围栏与代理域白名单。写默认拒绝、网络默认拒绝、读可 deny/allow。也可直接包裹 MCP server 命令。 | 最快给现有本地命令与 stdio MCP 加文件/网络围栏；支持每命令网络白名单、违规归因、控制通道更新网络规则。 | Beta research preview；Windows 安装需要管理员，机器级单账户/模式；Windows 有 Schannel、每用户工具、SMB/WSL 绕过等已记录限制，不能把它当绝对隔离。 |
| [Microsoft MXC](https://github.com/microsoft/mxc) | eXecution Container：把不可信模型输出/插件/工具放到策略驱动的容器。Windows 默认 ProcessContainer，另可 Windows Sandbox、WSLC、MicroVM；Linux bubblewrap/LXC；macOS Seatbelt。文件/网络/UI 策略，JSON 请求，Rust/.NET/Node SDK，也有独立执行器二进制。 | 长期最干净的跨平台统一隔离抽象；Codex 已在 Windows 接入 MXC，偏好选择严格、启动/创建失败不降级。 | 较新，Windows ProcessContainer 有 OS 版本要求；README 列举的是 Rust/.NET/Node SDK，没有官方 Go SDK；Windows 发布构建有遥测说明，需评估。 |
| [OpenHands](https://github.com/OpenHands/OpenHands) | MIT。默认本机启动但可连接多种 Agent 后端：每对话 Docker 容器、VM、云/企业基础设施；无沙箱仅开发选项；Windows 用 Docker Desktop 或 WSL2。工具体系与 MCP 完整。 | 每会话独立容器、Agent Server 与前端/网关解耦、工具可视化。 | Python/Node 大平台，直接复用成本高；我们应借鉴边界而非整体引入。 |
| [SWE-ReX](https://github.com/SWE-agent/SWE-ReX) | Python 运行时接口，统一本地、Docker、AWS、Modal 等沙箱；支持持续交互式 shell、多会话并行，把命令完成、退出码、输出返回 Agent。 | “执行器接口与 Agent 逻辑解耦”的抽象；未来可切远程后端。 | Python 依赖；不适合直接嵌入 Go，仅作为接口设计参考。 |
| [E2B](https://github.com/e2b-dev/E2B) / [Daytona](https://github.com/daytonaio/daytona) | 云端/弹性隔离环境跑 AI 生成代码，SDK 与管理能力完善。 | 将来需要云端并行或高风险计算时可作远程 Executor。 | 数据、代码、凭据会离开本机，和本地优先目标冲突；首版不选。 |

### 2.1 MCP 与技能不是沙箱

- [MCP 官方规范](https://github.com/modelcontextprotocol/modelcontextprotocol) 的 [Local Server Security](https://github.com/modelcontextprotocol/modelcontextprotocol/blob/main/docs/docs/2026-07-28/tutorials/security/local-server-security.mdx) 明确指出：本地 stdio server 是宿主启动的普通子进程，继承用户环境变量、文件与网络权限；客户端与 stdio server 默认是同一信任域，协议本身不是沙箱。应限制 server 来源与版本、隔离运行、隔离凭据、限制文件与出网，并把工具定义视为不可信输入。
- [MCP Security Best Practices](https://github.com/modelcontextprotocol/modelcontextprotocol/blob/main/docs/docs/2026-07-28/tutorials/security/security_best_practices.mdx) 还列出 confused deputy、token passthrough、SSRF、状态句柄劫持、本地 server 被攻陷后数据外泄/提权等风险。
- [OpenClaw MCP 文档](https://github.com/openclaw/openclaw/blob/main/docs/tools/mcp.md)：支持 Streamable HTTP、SSE、Stdio，MCP 工具遵循统一工具策略，不因接 MCP 绕过策略。
- [OpenClaw Skills 文档](https://github.com/openclaw/openclaw/blob/main/docs/tools/skills.md)：技能是带 YAML frontmatter 的 SKILL.md 指令文件，教 Agent 怎么用工具；有加载优先级、allowlist、gating、安全与 token 开销说明。技能不是执行权限。
- [MCP 官方 Go SDK](https://github.com/modelcontextprotocol/go-sdk)：提供 Go 客户端/服务器、auth、jsonrpc；README 当前列出 v1.7.0+ 支持 MCP 2026-07-28，并含 opt-in 的 skills 扩展。适合我们的 Go 后端，但必须锁版本并自行加策略与沙箱。

## 3. 推荐给 XDerChatBot 的脚手架

保持现有 Go 后端作为唯一执行宿主；Web/手机只发请求与审批。云端模型只产生工具调用意图，所有执行在本机后端完成。

    Go Agent 编排器（工具循环）
      ├─ 模型适配器：文本流 + 工具调用（provider-neutral ToolCall）
      ├─ Tool Registry：名称、JSON Schema、风险等级、作用域
      ├─ Policy & Approval：允许/要求批准/拒绝；由人批准
      ├─ Skill Loader：只读 SKILL.md 目录、白名单、版本/哈希
      ├─ MCP Client：官方 Go SDK；stdio 与远程 HTTP 分开治理
      ├─ Audit：复用 diagnostics JSONL；记录参数、审批、耗时、退出码
      └─ Sandbox Executor 接口
           ├─ ContainerExecutor：Docker/Podman Linux 容器（优先 PoC）
           ├─ WslExecutor：WSL2 内独立守护进程 + Linux 隔离
           ├─ WindowsExecutor：srt-win 或 MXC（后续原生 Windows）
           └─ RemoteExecutor：E2B/Daytona（后续可选）

### 3.1 先定接口，不先绑实现

建议后端定义 provider-neutral 的工具循环：模型流可返回普通文本增量或工具调用；编排器执行后把结构化结果作为工具消息还回模型，再继续生成。现有生成流程只处理文本增量，需要单独抽象，不要把任意 stdout 当自然语言拼进 system prompt。

执行器请求至少包含：命令 argv、工作目录、环境白名单、超时、输出字节上限、是否允许网络/目标域名、可读写挂载。结果包含退出码、stdout/stderr（有界/截断标记）、耗时、沙箱违规。平台执行器不可用时应拒绝执行，严禁悄悄回退到宿主直接运行——Codex 的 MXC 严格模式值得照此设计。

### 3.2 分级开放能力

- **L0 只读内置工具**：时间、计算、受控 workspace 内只读列目录/读文本/搜索。由 Go 直接实现，不启动 shell。
- **L1 受控写入**：仅在指定 workspace 根目录创建/编辑文件，路径规范化、防 symlink/junction 逃逸；保留 diff 与撤销。
- **L2 命令执行**：必须进沙箱；任意 shell/解释器属于高风险，需逐次批准；不要提供“永远允许 bash/cmd/powershell”这类宽泛持久授权。
- **L3 宿主管理/凭据/自动化**：安装软件、改系统设置、读密钥、永久任务/定时器，归用户独占，模型无权自批。

审批 UI 展示精确的可执行文件、参数、cwd、可能访问的目录、网络目标与超时。模型、工具返回值、网页、技能文件都不能批准自己。语音可以读摘要，但高风险批准建议在屏幕上明确点按，防止外放/误识别导致授权。

### 3.3 Linux/WSL 与 Windows 的分开策略

1. **Linux/WSL 先走容器**：Docker/Podman Linux 容器是当前最务实 MVP。每会话/每任务一个容器，非 root、只读根文件系统、仅挂载 workspace 双向读写、只读挂载技能；默认无网络，需联网走域名 allowlist 代理；禁挂 Docker socket，限制 CPU/内存/PID/时间；任务完销毁，workspace 保留。
2. WSL2 虽运行在轻量 VM，但 Windows 进程直接调用 wsl.exe 并不自动把其中的 Linux 命令变成宿主沙箱。若需要 WSL 的真实 Linux 工具链，在专用 WSL 发行版/容器内跑我们受控的 Agent 执行守护进程，只暴露 workspace；不要让模型直接用宿主权限反复调 wsl.exe。
3. **Windows 原生命令单独做后端实验**：不要把“容器沙箱”误用于 Windows 程序。后续用真实 Win11 机器做 srt-win 与 MXC 的 spike，再二选一：
   - srt：可最快做文件/网络围栏与审批；Apache-2.0；但 beta、Windows 管理员安装与专用本地账户，细粒度写权限有限，需验证 PowerShell/Git/Node 实际可用性。
   - MXC：隔离与跨平台抽象更强，Codex 已在 Windows 采用；但 Go 通过独立执行器 JSON 或 Node SDK 桥接，需处理 Windows 版本/PSEC/遥测与部署复杂度。
4. 原生 Windows shell 在第一轮沙箱验收通过前默认关闭；可用普通 Go 文件工具覆盖低风险需求。

### 3.4 MCP 与技能接入顺序

- 先只开放自研/内置工具，让工具循环、审批、审计稳定。
- 接入官方 Go MCP SDK做客户端。stdio MCP server 必须作为沙箱子进程运行（或装进同一容器），只透传最小环境和允许目录，默认禁网；不要把用户 API Key、系统环境整块传进去。
- 远程 MCP 用 HTTPS/Streamable HTTP，OAuth/令牌由宿主保管，服务来源白名单、超时、输出上限；远程 server 的工具结果仍不可信。
- 工具 discovery 只展示元数据；每次调用再按策略/审批执行。工具描述可能含提示注入，不能把它当系统指令。
- Skills 先内置并支持本地受信目录，固定格式与哈希；不自动安装远程 skill 包。按任务按需加载，限制长度，避免把整本服务说明常驻上下文。

## 4. 实施阶段与验收

- **P0 编排骨架**：工具调用数据结构、文本/工具混合流、结构化工具结果、前端行动卡片与审批卡；无真实宿主命令。验收：工具循环可取消/超时，模型无法伪造审批。
- **P1 只读内置工具**：workspace 列表/读取/搜索，输出上限与路径策略。验收：路径穿越/symlink 无法越界。
- **P2 Linux 容器 MVP**：每任务容器、工作区只读/读写范围、无网与 allowlist、资源限制、销毁与审计。验收：容器内写宿主家目录失败、外网被拒、可运行基础 bash。
- **P3 MCP stdio/远程**：官方 Go SDK、stdio 在 P2 沙箱中、远程 OAuth/allowlist。验收：恶意/超大输出不越界、不泄露环境变量。
- **P4 Skills**：受信目录、SKILL.md 校验、按需加载和版本记录。验收：技能无法自行扩权。
- **P5 Windows 原生**：srt/MXC 真实机器验证、显式启用；后台执行器不可用即拒绝。验收：只能在授权 cwd 读写，网络规则生效，无宿主回退。

## 5. 红线

- 不默认给宿主完全访问，不提供无声明的隐私读取；不把密钥放进模型上下文或沙箱环境。
- 不因沙箱启动失败而回退到宿主 shell；不把“审批点击”交给模型或 MCP 工具代点。
- 沙箱内输出、网页、MCP 描述、技能文件都不构成新授权。
- 不以音量、声纹标签或模型自称作为权限认证；本地桌面账户/用户显式操作才是授权来源。

（本报告是方案调研，不代表 Q36 工具能力已经实现；具体版本、平台支持和安全限制可能随上游更新。）
