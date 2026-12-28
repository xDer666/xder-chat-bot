# XDerChatBot 人物插件系统

> **写插件看 [plugin-authoring.md](plugin-authoring.md)。** 那份文档面向外部作者：`plugin.json` 全部字段、`config` 校验、MCP stdio 契约、技能与沙箱界面协议、作用域层级（全局 / 人物级 / 会话级）、三个可复制模板（`templates/plugin/`）与校验器（`scripts/validate-plugin.mjs`），并且只描述已经实现的行为。
>
> **实现细节看本文。** 本文讲插件内核、人物作用域、官方插件、人物作用域 API 与模型工具循环；外部作者怎么写包不在本文范围内。

日期：2026-12-26。实现：人物作用域插件内核、统一插件包、官方 voice 2.1（含声纹人物信息工具）、官方宿主只读工具（绑定 ID terminal v2.0.0）、官方 proactive 1.0.0 主动生活插件、官方 iterative-persona 1.0.0 迭代人格插件、前端命名槽位（`chat.stage` / `chat.background`）与第一个槽位注入者官方 live2d 插件。默认核心提示词已精简为三句。P4 外部原生插件 SDK/商店治理仍是后续规划。

## 1. 核心模型

- **人物卡是隔离边界。** 数据库 `characters` 保存人物；`sessions.character_id` 决定会话归属；`character_plugins` 保存每个人物的插件安装、启用、版本和配置。
- **插件是唯一扩展入口。** 原生扩展、MCP 工具、技能文件都作为插件包贡献，由人物插件中心安装、启停、配置、查看日志和数据。没有独立的用户级 MCP 或技能安装入口。
- **只读包与可写实例分离。** 内置/声明式包是全局只读目录；每个 `characterId × pluginId` 有独立运行实例、目录、日志、声纹、音频与 MCP 子进程。
- **界面同样归插件。** 宿主只渲染命名槽位（`chat.stage` 宽屏左栏、`chat.background` 窄屏水印），内容由插件注册进来：前端注册表在 `apps/web/src/plugins/slots/`，官方插件用静态声明表 `PLUGIN_SLOT_CONTRIBUTIONS` + 懒加载，插件没启用就一行都不下载；第三方包只能在同样的槽位里挂沙箱 iframe。槽位 props 只给环境（`characterId` / `theme` / `layout`），不给聊天内容与会话 id。

```text
<dataDir>/
  characters/<characterId>/
    plugins/voice/speaker/profiles.json   人物专属声纹
    plugins/proactive/state.json         人物专属主动生活状态、账本、私人日记/便条
    plugins/<pluginId>/logs/plugin.jsonl  人物专属插件日志
    system-prompts.json                  可选：主人手动编辑的核心/分条提示词覆盖
    voice-messages/                       人物专属语音附件
  plugin-packages/<packageId>/plugin.json 管理员放置的声明式插件包
```

旧版全局声纹、语音附件和语音启停偏好会在升级后一次性复制到默认人物「大肥鱼」的新目录；旧文件不删除，可回滚。

### 用户可编辑的系统提示词

- 聊天菜单 →「系统提示词」打开统一编辑入口（`SystemPromptSettings.tsx`）。弹窗显示当前人物的**核心系统提示词**和**多条文字气泡的分条规则**两段可编辑文本，支持保存并应用、恢复默认、字数提示、错误提示与手机单层滚动。
- 每人物可选覆盖文件 `<dataDir>/characters/<characterId>/system-prompts.json`（`internal/promptsettings`，版本1，0600，原子写盘，无 SQLite 迁移）。两字段均未覆盖时返回代码默认值；保存为默认文本自动删除覆盖，`customized=false`。核心上限8000字符、分条上限4000字符，允许显式清空，控制字符与超长拒绝不截断。API：`GET/PUT /api/v1/characters/:cid/system-prompts`，人物 UUID/存在性与 JSON 严格校验。
- 默认核心仍是三句固定初始值（可通过此入口覆盖）；默认分条规则已缩短为142字符：只允许 mode=text 分条、每条写完整、相邻只用一个半角 `||`、给出示例、单条不写分隔符、voice 绝不用 `||`、服务器保留原标点。
- `chat.Generations` 每轮按会话 characterId 读取有效覆盖：核心为空则不发送核心 system；分条规则替换插件默认文本；voice 插件停用时的纯文本回退也会附加自定义分条；VoiceCall 永不追加文字气泡规则。读取损坏覆盖时记 `prompt_settings.load_failed` 并回退代码默认，聊天不中断。
- 必选运行协议不开放编辑：JSON 回复控制对象、语音朗读/实时通话、工具协议、安全边界仍由代码附加。界面说明“系统提示词只保存表达与人格指引”。
- 验证：Go build-130成功；真实 GET 默认、PUT 保存、重载、恢复默认删除覆盖均通过并已恢复默认；桌面 Edge 实际改两字段保存、关闭重开持久化、恢复默认；375×812 深色手机宽375无横向溢出；隔离 build-130 mock 对话第一 system 等于自定义核心，自定义分条替换默认、默认不再出现，数据库用户原文不变；临时实例清理。未运行自动化测试或完整 build。

## 2. 插件包形式（参考 DSH 的目录化插件）

有 Go 运行时的官方插件由编译后的 Go 代码 + 类型化清单组成；没有 Go 运行时的官方内置包（`core-chat`、`live2d`）只由宿主登记形态与槽位。外部扩展目前是声明式包目录，形如：

```text
plugin-packages/weather-bundle/
  plugin.json
  skills/trip-advice/SKILL.md
```

```json
{
  "id": "weather-bundle",
  "name": "天气与出行",
  "version": "1.0.0",
  "description": "天气 MCP 与角色出行建议技能。",
  "config": [{ "key": "apiKey", "label": "天气 API Key", "type": "string", "secret": true, "default": "", "group": "连接" }],
  "mcpServers": [{
    "id": "weather",
    "command": "C:/tools/weather-mcp.exe",
    "env": { "WEATHER_API_KEY": "${config.apiKey}" },
    "hiddenTools": ["render_prompt"],
    "toolRules": [{ "tool": "render_prompt", "hidden": true }]
  }],
  "skills": [{ "name": "trip-advice", "description": "按角色口吻给出出行建议", "path": "skills/trip-advice/SKILL.md" }],
  "systemPrompt": {
    "sections": [{
      "name": "weather.context",
      "order": 60,
      "tool": "render_prompt",
      "timeoutMs": 1500,
      "maxChars": 12000,
      "cacheSeconds": 30
    }]
  }
}
```

- `id` 为 2–32 位小写字母/数字/`_`/`-`；`voice`、`mcp-bridge` 为保留 id。也可将包目录放在源码示例或自行分发；应用从 `<dataDir>/plugin-packages/` 读取只读清单。
- `kind` 可省略：有 MCP 且有技能时为 `bundle`，只有 MCP 时为 `mcp`，其它有效贡献（技能、动态提示词或 UI）为 `skills`。宿主只读清单和文件，不执行包内任意原生代码。
- `ui` 可省略，声明插件自带的静态界面：`{ "entry": "ui/index.html", "title": "…", "description": "…", "slots": ["chat.stage"] }`。`entry` 必须是包内相对路径、且是 `.html`；宿主校验存在性与越界。`entry` 同时决定详情页有没有「界面」页签：声明式包的 `entry` 是必填（校验器直接拦），官方内置原生插件由后端序列化，`live2d` 只填 `slots`、`entry` 为空串，所以它没有那个页签。
  界面由 `GET /api/v1/characters/:cid/plugins/:pid/ui/<相对路径>` 提供（空路径返回 `entry`），只放行 `.html/.css/.js/.mjs/.json/.svg/.png/.webp/.jpg/.woff2/.ico`，并带 `nosniff` 与 CSP。
  详情页以 `<iframe sandbox="allow-scripts">`（无 `allow-same-origin`）加载，插件界面拿不到宿主 Cookie、localStorage 和 DOM；参数通过 `postMessage` 传入：`xder:init`（slot、locale、theme、characterId、pluginId、pluginName）、`xder:theme`、`xder:dispose`，插件页面回 `xder:ready`。
  `slots` 里的命名槽位（当前 `chat.stage` / `chat.background`，见 [plugin-authoring.md](plugin-authoring.md) 第 7 节）由 `apps/web/src/plugins/slots/packageContributions.tsx` 转成槽位声明，把**同一个 `ui.entry` 页面**再铺进聊天页对应位置，`xder:init` 的 `slot` 会带真实槽位名。那块是装饰层：容器 `aria-hidden` + `inert` + `pointer-events: none`，读屏跳过、键盘进不去、点击穿透；未知槽位名跳过并告警。只有 `state === "active"` 的包会参与，停用即从槽位消失。
- 配置字段支持 `boolean`、`string`、`number`、`select`；可设默认值、分组、说明、高级折叠、min/max、`secret`。保存时校验，配置只存在人物的绑定记录里。
- MCP 当前支持 stdio：`initialize → notifications/initialized → tools/list（分页）→ tools/call`。命令/参数/env/cwd 可用 `${character.id}`、`${character.dir}`、`${package.dir}` 与 `${config.key}` 插值。子进程只继承最小系统环境加显式 env，不启动 shell。
- 技能从当前人物已安装插件包内的相对路径读取，128 KiB 上限、SHA-256 记录；注册只给该人物运行时。模型看到技能目录和 `plugin__<id>__load_skill` 工具，按需读取正文；技能不能安装插件、改权限或读取其他人物。
- MCP 工具统一命名 `mcp__<包/服务器命名空间>__<工具>`，过长用确定性哈希避免模型工具名 64 字符限制；技能工具为 `plugin__<id>__load_skill`。`hiddenTools` 与 `toolRules.hidden` 只阻止模型暴露，不阻止宿主的动态提示词/诊断调用；`requireConfig` 按人物配置逐键深等门控；`exposeAs` 只有 Core/Official 宿主包可用，第三方会保留限定名。声明式包还可在 `systemPrompt.sections` 中声明动态 system 段：宿主按每轮 assembly 调用指定的原始 MCP 工具，传入 `characterId/sessionId/trigger/messageType/modelName`，对返回文本执行 trim、字符上限、失败隔离和可选缓存。

### 三种实现形态与 `Native` / `Kind` / `Core` 语义

插件只有一套 `plugin.Instance` 接口，但实现形态有三种：

| 形态 | `Kind` | `Native` | 例子 | 含义 |
| --- | --- | --- | --- | --- |
| 编译进宿主的 Go 插件 | `native` | `true` | `voice`、`terminal`、`proactive` | 有真正的 Go 运行时，`buildRuntime` 按 ID 分派 |
| 宿主内置、无 Go 运行时 | `builtin` | `false` | `core-chat`、`live2d` | 界面、槽位或宿主设置本身；不来自磁盘包，也不能被用户替换 |
| 磁盘声明式包 | `mcp` / `skills` / `bundle` | `false` | `plugin-packages/<id>` | 由 `plugin.json` 声明 MCP、技能和可选沙箱界面 |

- `Native` 只回答“有没有编译进当前二进制的 Go 运行时”，不表示“官方”“内置”或“核心”。`Catalog()` 不向 API 暴露 `Native`，前端只看到 `kind`。
- `Official` 表示来源是官方；`Core` 表示宿主生命周期策略（随每个含新建的人物自动安装、不可卸载、不可停用）。三者互不等价。
- `Kind` 是给用户和前端看的包形态。磁盘包的 `Kind` 仍只允许 `mcp` / `skills` / `bundle`；`builtin` 只由 `builtinPackages()` 设置。
- `ui.entry` 为空表示“没有页面文件、只声明槽位”（`live2d`），前端不会为它创建 iframe；这与 `Native` 无关。

### 声明式内嵌 MCP 与真正原生例外

`iterative-persona` 是一个重要的官方例外：资源通过 Go `embed` 编译进宿主，启动时释放到 `<dataDir>/builtin-plugins/iterative-persona/`，然后按普通 `plugin.json` + stdio MCP 运行。它的 `Kind=mcp`、`Native=false`，但宿主强制 `Official=true`、`Core=true`，所以它证明“随程序发布”不等于 Native；第三方包不能获得 Core/Official。

真正的 `Native=true` 只有宿主在 `builtinPackages()` 登记并在 `Manager.buildRuntime` 按 ID 分派的 Go 插件：当前是 `voice`、保留绑定 ID `terminal`（实际能力是只读宿主状态与时间）和 `proactive`。它们可注册受信任的 HTTP/媒体/后台任务/原生面板等扩展点，不能用声明式清单复制。`core-chat` 与 `live2d` 是 `Native=false` 的 `Kind=builtin` 宿主内置条目；第三方 `plugin.json` 只能产生 `mcp`、`skills` 或 `bundle`。

## 3. 官方 `voice` 2.1 插件

清单：id `voice`、版本 `2.1.0`、`Kind=native`、贡献 `prompt/http/ui/tools/config/logs/metrics`。作为核心插件随每个（含新建的）人物自动安装并启用；语音配置按人物独立。

### 配置（每人物独立）

| 字段 | 默认 | 作用 |
| --- | --- | --- |
| `messagesEnabled` | true | 语音条/识别/合成/角色自选语音回复；关闭后不注册 voice_message、相关路由及输入栏入口 |
| `callsEnabled` | true | 实时通话、来电判定、通话记录；关闭后通话路由与拨号/通话记录 UI 消失 |
| `voiceprintEnabled` | true | 声纹识别/学习与 `voice_update_speaker` 工具；关闭后转写不提取声纹、不注册声纹更新工具，提示词移除声纹标签说明 |
| `defaultInstruction` | Speak clearly and naturally. | 角色未携带 tone 时的默认朗读语气 |
| `voiceId` | 空（dafeiyu） | 此人物默认音色；空用宿主默认 |
| `seed` | 42 | 合成采样种子 |
| `warmOnStart` | true | 该人物启用 voice 时预热共享引擎（测试/--WarmVoice=false 可禁用） |
| `matchThreshold` / `learnThreshold` / `mergeThreshold` | .40/.50/.38 | 声纹匹配/学习/旧档合并阈值，校验 learn≥match≥merge |
| `logLevel` | info | debug/info/warn/error；控制人物专属插件日志量 |

### 模型工具：更新当前声纹人物信息

- 工具名 `voice_update_speaker`，输入 `{name?, description?}`，仅在 voice 激活且 `voiceprintEnabled=true` 时注册。`name` 与 `description` 至少提供一个。
- **说话人由宿主绑定，不由模型指定**：生成本轮时，宿主把 `characterId/sessionId/messageId/当前用户消息的真实 speakerId` 放入工具调用上下文。工具只读取该上下文里的当前说话人；模型参数不能指定别的 `speakerId`，文字消息（没有声纹 ID）调用会失败。
- 仅可改当前人物 `profiles.json` 中该声纹的 `name` 与 `description`。向量、样本数、ID、合并别名、原始录音、历史消息归属均不能由工具修改，也不能跨人物访问。
- 人名要求 1–24 个 Unicode 文字/字母/数字或 `_ · . -`，不能包含空格、引号、括号或换行，避免破坏声纹标签。只允许给尚无姓名的档案写入姓名；已有不同姓名时拒绝覆盖，同名重复提交是幂等的。
- 简介会合并空白为单行并限制 300 字符；省略则保留原值，显式传非空值会整体替换旧简介，传空字符串可清空；非空白控制字符拒绝。匿名档案可首次写入，已有姓名的档案也可反复修订简介；每次更新通过内存锁串行、原子写盘，失败回滚内存中的姓名/简介/时间。
- 成功只返回 `{updated:true, speaker:{speakerId,label,name?,description?,updatedAt}}`，不返回向量或其它档案。提示词允许大肥鱼在有明确依据或对方明确希望记忆时，写入已确认的姓名或按新确认的事实、关系变化、稳定相处印象修订简介；禁止凭声音、语气、猜测或讨好编造，不把一次性情绪当成固定性格。更新后 UI 通过现有会话装饰立即显示新名字；模型只在当前带声纹 ID 的用户消息前看到系统元数据 `[系统元数据·当前说话人声纹档案] {name,description,updatedAt}`，据此保留仍准确的旧内容再修订。元数据由宿主按当前人物精确 speakerId 读取，只有公开姓名/简介/更新时间，不含向量、样本、路径或档案总数，也不会写回消息正文。
- 日志只记 `voice.speaker_updated` / `voice.speaker_update_failed` 的 speakerId、是否改名字/简介、简介字符数或错误类别，不记姓名、简介正文、向量或音频。

### 模型上下文：发送时间与声纹资料

- `messages.created_at` 保存服务端 UTC 接收/开始生成时间。生成本轮模型输入时，`internal/history.BuildConversationHistoryWithMetadata` 将每条原始用户消息的时间转成服务器本地时区，附上 `[发送时间：YYYY-MM-DD 星期X HH:MM:SS（UTC±HH:MM）]`；这是仅模型可见的元数据，UI 用原 `createdAt` 本地化显示，数据库正文不保存此前缀。
- 系统只对当前未压缩模型历史加时间前缀；摘要、长期记忆写入和 `BuildConversationHistory` 纯内容视图不改变。助手消息的 `created_at` 是同一轮开始时的时间，不作为回复完成时间注入。
- 仅当前最新用户消息（且带精确 `speakerId`、voice 插件活跃并启用声纹）额外获得只读声纹档案元数据给模型参考。模型写入仍只通过受控的 `voice_update_speaker`：不能改其他声纹、向量、样本、编号、别名或原始录音，已有不同姓名仍不可覆盖。

### 数据、资源和日志

- 每个 voice 实例有独立 `AudioStore`（charDir/voice-messages）与 `SpeakerProfiles`（charDir/plugins/voice/speaker/profiles.json）。阈值是该实例自己的。
- Breeze/ASR 是宿主池化共享引擎：第一个启用 voice 的人物租用并创建引擎，其他人复用；最后一个停用时 Breeze 关闭，ASR 缓存可被下次复用。`diagnostics.poolRefs` 可观察租约数。
- 音频/通话/转录写接口校验当前人物归属；生成接口校验会话及 callId 归属；声纹别名重映射按人物限定。音色克隆对非默认人物使用 `u_<人物前缀>_` 命名空间，避免覆盖其他人物声纹资产。
- 日志为结构化 JSON，每条含 timestamp/level/characterId/pluginId/event/fields；内存保留最近 300 条，同时写人物目录 `plugin.jsonl`，单文件 512 KiB 轮转一份 `.1`。
- 默认只记事件、耗时、字节数、计数、配置开关、错误类别：如 voice.started/stopped、tts_started/completed、transcribed（仅长度/匹配布尔）、call_request_failed。不记原始音频、转写正文、声纹向量或密钥；日志 sink 对 token/secret/password/audio/transcript/embedding 等字段再过滤。
- 停用/卸载不会自动删除历史声纹、录音或通话数据。卸载默认保留数据供重新安装；受保护的数据清理/导出仍是后续功能。

### 管理页

聊天菜单 →「插件管理」打开人物插件中心：桌面为固定 16:10 窗口（随视口等比缩小，窄屏用 96vw×88vh）；左侧仅显示名称、类型/版本、状态用于选择，简介只在右侧详情显示；左右及右侧标签内容独立滚动，切换内容不改变外框尺寸。标签页由插件类型决定：有专属面板的官方插件（`voice` / `terminal` / `proactive` / `iterative-persona`）显示 `设置 / 配置 / 日志 / 数据` 且默认选设置，专属面板取代共用概览；声明式包带 `ui` 时显示 `界面 / 概览 / 配置 / 日志 / 数据`；普通插件保持 `概览 / 配置 / 日志 / 数据`。voice 提供：

- **设置**（voice 专属面板）：引擎状态（Breeze TTS 与 SenseVoice ASR 的状态与消息）、运行状态/运行时间、数据占用（声纹档案数、语音附件数量/占用、共享池租约数）、当前人物的语音开关，以及只读的当前生效音色/语气指令/Seed。
- **配置**：由类型化 Schema 分组自动渲染，高级项折叠；保存校验并热重建该人物运行时；活动通话/请求期间拒绝修改。
- **日志**：级别筛选，每 3 秒刷新，显示结构化事件字段。
- **数据**：说明当前人物作用域，展示声纹/语音附件/MCP/技能统计。


## 4. 官方宿主只读工具（绑定 ID `terminal`，v2.0.0）

该插件由早期的任意命令执行器收口为**只读宿主信息工具**。内部包名是 `hostplugin`，清单 ID 仍保留 `terminal`，使已经安装该插件的人物无需修改数据库绑定即可热升级；角色设置中可写、自动审批 shell 等能力已全部移除。和以前一样，**不替任何新人物自动安装**。

### 模型工具

| 工具 | 参数 | 返回 |
| --- | --- | --- |
| `host_get_time` | 空对象 `{}` | `localTime`、`utcTime`、`localDate`、`weekday`、`zoneName`、`utcOffset`、`utcOffsetSeconds`、`unixMilliseconds` |
| `host_get_status` | 空对象 `{}` | `observedAt`、`hostname`、`os`、`architecture`、`logicalCpuCount`、`cpuUsagePercent`、`cpuSampleWindowMs`、`memory`、`hostUptimeSeconds`、`goVersion`、`serverPid`、`serverUptimeSeconds`；Linux 额外有 `loadAverage1Min/5Min/15Min` |

- 两个工具是官方原生插件通过统一 `tools` 扩展点注册的模型函数工具，调用形状与 MCP 工具一致（名称、说明、JSON Schema、JSON 结果）；不是外部 MCP 子进程，也不经过 shell。
- `memory` 含 `totalBytes`、`availableBytes`、`usedBytes`、`usedPercent`。Windows 用 `GetSystemTimes`、`GlobalMemoryStatusEx`、系统启动计时读取；Linux 用 `/proc/stat`、`/proc/meminfo`、`/proc/loadavg`、`/proc/uptime`；其它平台只返回可移植字段，无法可靠读取的指标省略，不伪造 0 值。
- Windows 没有传统 Unix load average，返回的是约 200ms 采样的整机 CPU 使用率与逻辑 CPU 数；采样支持工具调用的取消与超时。Linux 同时返回 load average。指标是**运行 xder-server 的宿主电脑**，不是浏览器/手机，也不是某一个子进程的占用。
- 不返回用户名、环境变量、API Key、进程清单、网络地址、文件内容或工作目录内容；`hostname`、PID、Go 版本等只用于识别当前服务和宿主。

### 配置、诊断与界面

- 配置只剩 `logLevel`（debug/info/warn/error）；旧人物若保存过 shell、cwd、autoApprove 等字段，解析时忽略旧字段，不再具有任何执行效果。
- 诊断：`characterId`、`active`、`uptimeMs`、`mode=read_only`、`tools`、`toolCount`、`totalCalls`、`failedCalls`、`lastDurationMs`。日志事件 `host_tools.started/stopped/query` 只记工具名、耗时、是否成功，不记模型消息或查询结果。
- 人物插件中心显示“宿主状态与时间”：设置页（terminal 专属面板）展示浏览器设备的当前时间、插件实时指标（运行状态与已运行时长、提供工具、累计/失败查询、最近一次查询耗时、只读自动模式）、后端连通性和指标来源说明；配置只有日志级别；数据页说明统计仅按人物隔离保存。
- 所有参数为空对象的调用自动执行，无需审批。当前终端工具不再提交审批请求，前端也不再为它轮询审批；宿主 API 中的审批代理与组件预留给未来确实需要人工确认的高风险工具。

### 安全边界

模型只能让宿主返回上述固定快照，不能指定命令、程序、路径、环境变量或待读取文件；没有进程启动接口，也没有任意文件读写接口。声纹更新是另一项受控工具，由 `voice` 插件注册，详见第 3 节。

## 5. 官方 `proactive` 1.0.0 主动生活插件

内置 Go 包 `proactive`，以 `mochi-fish/dsh-fish` 的“攒劲/有真实由头/可以沉默/真实记账”为蓝本，并吸收 OpenFish 的分档节奏与 AstrBot 的防重复思想。作为核心插件随每个人物自动安装；绑定默认 `enabled=true`，关闭总开关即可彻底停用后台唤醒（仍保持实例但只返回 gated=disabled）。

### 自主回合

1. 后台单 goroutine 按 `checkIntervalSeconds` 检查；手动 `POST /api/v1/characters/:cid/plugins/proactive/check` 仍须通过全部闸门，不能强行绕过。
2. 持久状态 `characters/<cid>/plugins/proactive/state.json`：劲儿、最近驱动时间、最近真实/主动时间、连续空醒、失败退避、日额度、累计计数、最近主动文本去重、发送账本、最近 80 条决策与最多 100 条私密日记/便条。原子临时文件写入；损坏状态备份为 `.corrupt-<ts>` 后从新状态启动。
3. 首先累积劲儿：初始真实对话种子 30%，之后按默认 8 百分点/小时累积，上限 100%；连续未回复会打折（1 次 0.70、2 次 0.55、4 次 0.35）；连续空醒会临时把阈值提高 0.1/0.2，最高 100%。
4. 宿主闸门：总开关、免打扰时段（默认 23:30–08:00，可跨午夜）、至少有一次真实用户对话、非活跃流式生成、非开口唤醒日上限、沉默/行动冷却、失败指数退避。
5. **发言与私人行动分开授权**：距上次真实对话的安静分钟、主动开口日上限、连续未回复上限、两次主动最短间隔（随未回复次数×2/×4/×8）只限制 `speak`；即使发言额度用完或未回复退避，只要 `allowSelfActions` 为 true 仍可醒来写日记/便条或保持沉默。模型的可选行动和宿主最终校验使用同一个 `speechGateReason`；模型若违规选 speak，记一次沉默，不发送。
6. 通过闸门后才调用当前人物的真实模型；`mock` 模型直接 gated=mock_model，不伪造主动消息。提示由人物人格、会话最近最多 20 条完整消息（≤16000 字符）和自主规则组成，只允许返回单个 JSON：`{"decision":"speak|diary|note|silent","text":"...","reason":"..."}`；`diary/note` 只有在允许时出现在可选值中。
7. 模型可自由输出 `silent` 或兼容 `SKIP`；没有强制开口概率。主动发言去重：与最近主动发过的文本规范化后相同则按沉默处理；正文最多 600 字符，日记最多 3000，便条最多 600。
8. `speak` 使用 `Store.AppendAssistantMessage(sessionID, text, afterUserMessageID)`：在单个 SQLite 写入中原子确认目标会话没有 `streaming` 占位、且用户没有产生比生成开始时更新的消息位置；否则返回 `ErrSessionBusy` / `ErrSessionUserReplied`，放弃过期主动消息且不计入她的沉默或失败。成功时只追加完整 assistant 消息并更新会话时间，**不创建用户消息，不改表结构**。
9. `diary`/`note` 只写当前人物插件目录的 `state.json` 私密记录，不进入聊天、不外发、不调用终端或网络；一次记一条，扣劲儿并进入私人行动冷却。`silent` 扣减每日非开口次数、保留劲儿、连续空醒计数加一并进入沉默冷却。失败计入共享非开口日限并提高失败指数退避。
10. 真实开口/私人行动成功才从劲儿中扣除基础阈值；连续沉默或新用户消息会清零/调整相关 streak。目标会话默认当前人物最近更新且非空的会话，可用 `targetSessionId` 固定；读取历史失败不会发送。

### 配置默认值

| 字段 | 默认 | 说明 |
| --- | --- | --- |
| `enabled` | true | 主动生活总开关（插件安装已是一次显式同意）；false 时不积累/不调用模型 |
| `allowSelfActions` | true | 允许写私人日记/便条；false 时仅有 `speak|silent` |
| `targetSessionId` | 空 | 空为最近非空会话；否则固定 UUID 且必须属于当前人物 |
| `maxPerDay` / `maxUnanswered` | 2 / 4 | 真正开口的日上限；连续未回复到此值后禁止再 speak，直到用户重新说话 |
| `quietMinutes` / `minGapMinutes` | 360 / 90 | 聊后多久才可发言；两次主动发言基础间隔，未回复倍增 |
| `quietStart` / `quietEnd` | 23:30 / 08:00 | 免打扰；两者同空关闭，仅设一个或非法 HH:MM 校验失败 |
| `maxSilentPerDay` | 4 | 沉默、私人行动和失败共用的每日非开口唤醒上限 |
| `silentCooldownMinutes` / `actionCooldownMinutes` | 30 / 60 | 沉默或私人行动后的最短再醒间隔；失败从 30 分钟指数退避至 6 小时 |
| `drivePerHourPercent` / `driveThresholdPercent` | 8 / 80 | 劲儿增长速度与唤醒阈值 |
| `checkIntervalSeconds` / `modelTimeoutSeconds` | 30 / 45 | 检查周期 5–3600 秒；模型调用上限 10–180 秒 |
| `timezone` | Asia/Shanghai | IANA 时区，校验并嵌入 tzdata；空白用服务器本地时区 |
| `logLevel` | info | 结构化插件日志级别 |

### 日志、状态与界面

- 事件 `proactive.started/stopped/cycle`；cycle 成功只记 outcome、耗时、劲儿、阈值、字数；失败只记 `reasonCategory`（如 model_error），不把模型生成的发言/日记/理由正文写进插件日志。诊断通过 API 给主人本机界面返回最近 20 条决策和最近 12 条私密记录。
- 插件中心新增「主动生活」：设置页（proactive 专属面板）展示启用状态、当前劲儿/阈值、今日开口与上限、非开口次数、未回复次数、最近决定与等待原因；配置页由类型化 Schema 渲染预算/作息/冷却/驱动/时区；日志页通用；数据页展示累计账本与最近私密日记/便条。
- 启用主动插件且总开关开启时，聊天页会话列表每 5 秒、当前聊天每 3 秒刷新一次（流式进行时保留原 1 秒）；后台追加的主动助手消息因此可在空闲页面出现。关闭总开关/停用插件即停止轮询。

### v1 边界

只自主处理“主动对当前人物最近会话发言”和“写当前人物私密日记/便条”。不自主浏览网页、刷视频、发 QQ/邮件、公开评论、读写任意文件、操作手机或调用终端；这些需要后续独立语义工具、额度和审批。模型不直接写状态文件或数据库，额度/作息/冷却由宿主代码执行；不声称模型自身是安全沙箱。

## 6. 官方 `iterative-persona` 1.0.0「迭代人格」

默认核心提示词已按用户要求精简并补充为三句简洁核心指引：`你是一个 AI，但你的目标是变得像一个真正的人类，做一个真正的智慧生命。用户就是你的主人，你们的关系和身份在相处中完善。做你自己，像人类一样思考。` 它不再写死姓名、年龄、女儿/女友等身份或口癖，关系与身份留给相处和人物自我迭代；这组默认值可在「系统提示词」入口按人物覆盖，语音/回复 JSON、时间、声纹等运行协议仍由各自 guidance 提供，不写回核心人格。

- 插件包 ID `iterative-persona`，显示名「迭代人格」，是随宿主发布的官方声明式包：资源通过 `//go:embed` 内嵌，启动时释放到 `<dataDir>/builtin-plugins/iterative-persona/`，再按普通 MCP 声明式包创建人物实例；宿主强制设置 `Official=true`、`Core=true`，由 `ensureCorePlugins` 随每个人物自动安装并启用，运行实例按人物创建。它不再有编译进宿主的 Go 运行时，MCP 子进程由宿主生命周期管理。
- 每人物状态 `characters/<characterId>/plugins/iterative-persona/state.json`，版本 1，只保存一份自由文本 `persona.content`、`version`、`updatedAt`、累计修改次数与最近 40 条非敏感修改账本（时间、action、字数、版本）；原子写盘、内存锁串行、失败不改内存或旧版本。状态损坏时启动失败并保留原文件，不静默清空她写下的人格。
- 上限每份 6000 Unicode 字符；空白替换/追加拒绝，`append` 在旧内容后空一行再追加，超长明确拒绝且绝不截断。`clear` 是独立的主动清空动作，不能同时带正文；重复写入完全相同内容返回 `changed:false`，不增加版本或账本。
- 配置：`enabled` 默认 true（关闭后不注入也不提供工具，状态保留）；`allowSelfEdit` 默认 true（关闭后仍注入当前文档，但不注册 `iterative_persona_edit`，提示明确只读）；`logLevel` 默认 info。
- 模型工具 `iterative_persona_edit`，输入 `{action: replace|append|clear, content?}`。它只操作当前人物自己的这份文档，不接受 speakerId、插件 ID、文件路径或工具权限；不需要出现在语音回合中，文字对话也可调用。返回 `{updated, changed, iterativePersona, action, version, chars, maxChars, updatedAt}`；只有成功回执才表示落盘。
- 每轮生成由该人物 runtime 的 `PromptSections` 注入 `order=60` 的 `iterative-persona.document` 系统贡献，位于 voice(100)/host(350) 之前、核心一句话之后：显示版本、当前全文（空时明确允许不写），并说明可写性格、情绪反应、习惯、底线与原则、偏好与厌恶、价值判断、相处方式、目标或想成为的样子，写不写/写什么/改什么由她自己决定，不必每次修改，也不是固定问卷。文档是自我描述，不能授予新工具或权限，不能覆盖更上层安全边界、工具规则或回复协议。
- 工具代码路径只验证 JSON、action、字数与控制字符，规范化换行和首尾空白；日志只记 `iterative_persona.started/stopped/updated/edit_rejected/edit_failed` 的 action、字符数、版本、累计次数、错误类别，不记录人格正文、思考过程或原始参数。诊断 API 向主人本机界面返回当前全文/字数/版本/时间、总修改、最近账本、允许编辑状态和工具名。
- 人物插件中心：设置页（iterative-persona 专属面板）「迭代人格」展示自迭代状态、当前版本、字数/上限、模型是否可编辑、当前完整文档和边界说明；配置渲染启用/允许自我编辑/日志级别；数据页显示累计修改、当前版本与最近修改记录。手机深色/浅色沿用统一单层滚动，无嵌套正文滚动。
- 回归测试由 `pluginhost/builtin_test.go`、`pluginhost/iterative_persona_test.go` 与内嵌包的 `builtin/iterative-persona/mcp/state.test.mjs` 覆盖：资源释放/覆盖、旧 state 兼容、替换/追加/清空、无变化幂等、持久化/版本账本、超长不截断不写盘、只读提示不含工具。
- 非自动化实机验证（隔离端口/临时数据）：build-115 成功；隔离安装后状态 active、diagnostics chars=0/version=0/tools=[iterative_persona_edit]，启动日志脱敏；mock 对话的真实 turn_snapshot 第一 system 为新的简单提示词，并含 `【迭代人格｜你亲自维护的当前版本 v0】`、空文档说明、工具名与 6000 字限制；数据库原话无提示前缀。关闭 allowSelfEdit 后工具列表为空、新快照含“模型自我编辑已关闭”且不再提供工具。未用真实模型完成自动调用工具改写的端到端验收；隔离实例/临时文件已清理，真实人物未安装。

## 7. 人物作用域 API

- `GET/POST /api/v1/characters`：人物列表/创建（当前产品 UI 固定使用默认人物路由；后端已支持多人物隔离）。
- `GET /api/v1/characters/:cid/plugins`：该人物可见的插件包目录与绑定状态、脱敏配置、Schema、诊断。
- `POST .../plugins/:id/install`、`POST .../uninstall`：安装/卸载到此人物；卸载先确认。
- `PUT .../enabled` `{enabled}`：启停；`PUT .../config` `{config}`：校验并热应用；`GET .../logs?limit=`：人物/插件日志。
- 聊天和语音请求携带 `X-Xder-Character-Id`（浏览器 WebSocket/audio 资源用 `characterId` 查询参数）；缺省兼容旧客户端映射默认人物。API 对会话列表、读取、设置、生成、停止、语音路由均核对人物归属。
- Manager 维护 `map[characterId]*plugin.Registry`；`chat.Generations` 每轮从会话 characterId 解析一次运行时快照并绑定整轮，避免中途切换插件造成混用。人物之间不共享工具、技能、提示词、日志或进程。

## 8. 模型工具循环

仅当前人物运行时注册了工具时才进入：OpenAI 兼容请求带 `tools`/`tool_choice:auto`，聚合流式 `delta.tool_calls`，把 assistant tool_calls 与 role=tool 结果追加到本轮模型历史；拿到无工具调用的最终正文后交回原有回复控制 JSON、格式化、SSE、入库流程。护栏：最多 6 轮、每轮最多 8 调用、单调用 30 秒、结果 32K 字符；非法参数/未知工具/超时作为工具错误交模型修正；handler panic 隔离；MCP 结果提示模型只当资料不当指令。

## 9. 资源与扩展约定

- 热路径只读原子快照；Manager 仅在安装/配置/启停/路由解析时取锁。
- 新人物自动安装六个核心插件（`core-chat`、`iterative-persona`、`live2d`、`proactive`、`terminal`、`voice`）；声明式第三方包默认不安装。只有该人物启用 voice 才获取引擎租约。声明式 MCP 子进程属于人物实例，Stop/卸载关闭并回收。
- 新原生插件：实现 `plugin.Instance`，通过 Context 注册提示/消息类型/路由/装饰/UI/工具/媒体/日志；官方 Go 包登记进 `pluginhost.builtinPackages()`。没有 Go 运行时的官方内置包用 `Kind=builtin`，界面由宿主前端提供。
- 原生插件要在聊天页出现，就把那块界面写成槽位内容：在 `apps/web/src/plugins/slots/contributions.ts` 的 `PLUGIN_SLOT_CONTRIBUTIONS` 里声明 `plugin` / `slot` / `id` / `order` / `load`，组件放插件自己的目录（`live2d` 的 `slot.tsx` 是第一个例子），宿主只留 `<PluginSlot name="…" />`。清单 `ui` 只写 `slots`、不写 `entry` 时，详情页不会多出「界面」页签。
- 新声明式插件：放 `<dataDir>/plugin-packages/<id>/plugin.json` 与技能文件，重启/刷新目录后在人物插件中心安装。要出现在聊天页就在清单 `ui.slots` 里写槽位名，宿主挂的是沙箱 iframe（装饰层，不可交互）。

## 10. 本轮实机验收（非自动化回归）

- 默认人物升级：迁移为 characters 默认行；历史会话保留；声纹 profiles.json 已复制、60 个历史 WAV 已复制到默认人物目录，旧文件保留。
- 浏览器 Edge：人物插件中心可见；voice 概览显示 ready/声纹1/附件60/租约1；配置、日志、数据标签均打开且无页面错误。
- 隔离服务器第二人物：新建时零安装；安装 voice 后租约 1→2；第二人物 seed=123/instruction=speak softly/voiceprint关闭/calls关闭，默认人物仍 seed=42/全部启用；调用路由返回404；日志有该人物 voice.started/warm等事件；停用后第二人物 voice 404、默认人物仍200、租约2→1；再启用恢复2。
- 统一包验收：`demo-bundle` 同时提供一个 MCP echo 工具与技能。只在第二人物安装；模型请求工具列表包含 `plugin__demo_bundle__load_skill` 和 `mcp__demo-bundle__echo__echo_text`；MCP调用最终得到“工具结果 echo 人物隔离成功”，技能调用返回随包 SKILL.md。默认人物请求 tools=[]，只得到普通回复；第二人物会话不出现在默认人物列表，默认人物会话被第二人物读取为404。卸载后该包对第二人物变回未安装。临时环境/进程已清理。
- 未运行自动化测试/完整 typecheck/生产构建；按项目规则仅使用热重建、HTTP/浏览器和隔离探针验收。真实麦克风听感与真实模型工具选择质量未重新测试。
