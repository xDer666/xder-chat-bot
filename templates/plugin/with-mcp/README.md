# 示例 MCP 工具包（with-mcp 模板）

最小可跑的「MCP 服务 + 技能」插件包。「最小」的意思是：不装依赖、不写构建、不联网，用 Node 内置模块手写 JSON-RPC。

```text
templates/plugin/with-mcp/
  plugin.json
  mcp/server.mjs
  skills/example/SKILL.md
  README.md
```

## 0. 前提

- 本机有 `node` 命令（Node 18 及以上）。宿主不执行任何安装/构建脚本，也不会 `npm install`，所以插件包必须自带可直接运行的文件。

## 1. 先复制到草稿目录

把 `templates/plugin/with-mcp` 整个目录复制为 `$HOME/my-echo`（示例，目标目录应不存在）。只编辑副本，确保 `plugin.json` 直接位于副本根目录。先别放进 `plugin-packages/`。

在副本的 `plugin.json` 中把顶层 `id` 从 `example-mcp` 改成 `my-echo`，再改 `name` 和 `description`。只改文件夹名不会创建新的插件身份。

`<dataDir>`：Windows 默认 `%LOCALAPPDATA%/XDerChatBot`，Linux 默认 `$XDG_DATA_HOME/xder-chat-bot`（未设置时 `~/.local/share/xder-chat-bot`），`XDER_DATA_DIR` 优先。

## 2. 替换工作目录和工具名

宿主不会把工作目录自动切到包目录。请把 `mcpServers[0].cwd` 中的 `__PACKAGE_DIR__` 换成**最终部署的包目录绝对路径**，不是草稿目录。以下仅示范数据目录为 `D:/XDerData` 时的写法：

```json
    {
      "id": "demo",
      "command": "node",
      "args": ["mcp/server.mjs"],
      "cwd": "D:/XDerData/plugin-packages/my-echo",
      "env": { "EXAMPLE_MCP_GREETING": "你好，这是宿主显式传进来的环境变量" }
    }
```

- 用**正斜杠**写路径（Windows 也认正斜杠），这样不用在 JSON 里转义反斜杠。
- `args` 里写相对路径是有意的：它相对 `cwd` 解析，只改一处就能落地。
- 想更稳就把 `command` 改成 node 的绝对路径（`node -p process.execPath` 可以查），这样不受 PATH 影响。

改包 `id` 或服务 `mcpServers[].id` 后，同步更新 `skills/example/SKILL.md` 中两个工具名的前缀。本例保留服务 id `demo`，把 `mcp__example-mcp__demo__` 换成 `mcp__my-echo__demo__`。工具实现在 `mcp/server.mjs`。

从仓库根目录校验副本（换成你的实际路径）：

```sh
node scripts/validate-plugin.mjs "$HOME/my-echo"
```

校验器不会启动进程或确认目标路径可用。`cwd` 占位符只会触发警告，必须替换后再部署；`args` 的相对路径应能从最终的 `cwd` 找到脚本。

## 3. 先手动验证服务能跑

以下是可选的手动调试，不属于只读校验：会直接运行草稿中的脚本，请先确认代码可信。用 PowerShell 执行：

```powershell
'{"jsonrpc":"2.0","id":1,"method":"tools/list","params":{}}' | node "$HOME/my-echo/mcp/server.mjs"
```

应当立刻输出一行 `{"jsonrpc":"2.0","id":1,"result":{"tools":[...]}}`。再试一次 `tools/call`：

```powershell
'{"jsonrpc":"2.0","id":2,"method":"tools/call","params":{"name":"echo_text","arguments":{"text":"ping"}}}' | node "$HOME/my-echo/mcp/server.mjs"
```

看到 `"content":[{"type":"text","text":"ping"}]` 就说明协议实现没问题。手动运行时 stderr 上的 `server.started` 也能看到；装进应用后宿主会丢弃 stderr。

## 4. 怎么安装启用

确认无错误、逐条检查警告后，把整个副本放到 `<dataDir>/plugin-packages/my-echo/`，不要覆盖已有包或与其他包重名。

1. 打开当前人物的插件中心，按你设置的 `name` 找到插件。
2. 类型显示为 bundle（既有 MCP 服务也有技能）。
3. 点「安装」，安装记录属于当前人物；装完默认启用，宿主会立即拉起 MCP 子进程。
4. 之后每次「启用」「停用」「保存配置」都会重建该人物的插件运行时：子进程会被关掉再重开。

## 5. 怎么验证成功

四处核对：

1. **插件中心**：状态 `active`。若为 `error`，状态里会给出 `MCP server demo: ...` 的具体原因（命令找不到、cwd 不存在、initialize 超时等）。
2. **接口**：`GET /api/v1/characters/<cid>/plugins` 里该条目的 `diagnostics` 应为 `skills: 1`、`mcpServers: 1`、`tools: 3`（2 个 MCP 工具 + 1 个加载技能工具）。
3. **日志**：插件中心的「日志」页会出现 `plugin.mcp_ready`（带 server 名与工具数）与 `plugin.skills_ready`。
4. **聊天**：发「用 echo_text 把这句原样返回：你好世界」。模型应调用 `mcp__my-echo__demo__echo_text` 并把 `你好世界` 回给你；问「工具服务版本是多少」应触发 `server_info`，回答里带着清单里配的那句问候语——这同时证明 `env` 传进去了。

## 6. 常见错误

| 现象 | 原因 |
| --- | --- |
| 状态 `error`，错误里有 `exec: "node": executable file not found` | `command` 不是 PATH 里的可执行名。改成 node 的绝对路径。 |
| 状态 `error`，错误里有 `chdir` / `no such file or directory` | `cwd` 的 `__PACKAGE_DIR__` 没换，或路径写错。 |
| 状态 `error`，`initialize` 超时 | 服务启动太慢（宿主给初始化 12 秒、启动加 `tools/list` 合计 20 秒），或 stdout 打了非协议文本导致解析失败。 |
| 工具调用一直失败，错误是 `MCP client is closed` | 子进程已经退出。宿主不会自动重启，重新「停用 → 启用」该插件即可。 |
| 工具结果只有 `[image content omitted]` 之类 | 宿主只把 `content[].type == "text"` 的文本交给模型；图片/资源类型不会转发。 |
| 模型不知道有这个工具 | 检查 `tools/list` 是否真的返回了它，以及工具名是否为空；宿主会跳过空名工具。 |

## 7. 安全边界（请读一遍）

`mcpServers` 里的命令会**以运行 XDerChatBot 的同一个操作系统账号启动**，不是沙箱：它可以读写本机文件、访问网络，和你在终端里手动运行它没有区别。宿主做的是下面这些「宿主侧」约束，不是操作系统隔离：

- 不经过 shell，直接 exec 声明的命令与参数；
- 子进程只继承最小环境变量白名单（PATH、SystemRoot、TEMP、USERPROFILE、APPDATA、LOCALAPPDATA 等）加上清单里显式声明的 `env`；
- 它的工具只能通过模型工具循环被调用，拿不到宿主路由、数据库或界面。

所以：不要把密钥写进 `args`（命令行会出现在本机进程清单里），需要密钥时用 `env` 或 `${config.<key>}` 插值到 `env`。
