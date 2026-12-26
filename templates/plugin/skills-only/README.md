# 示例技能包（skills-only 模板）

最小可跑的声明式插件包：只有一份 `plugin.json` 和一份技能文件，不启动任何进程，不带界面。

```text
templates/plugin/skills-only/
  plugin.json
  skills/example/SKILL.md
  README.md
```

## 1. 先复制到草稿目录

把 `templates/plugin/skills-only` 整个目录复制为 `$HOME/my-notes`（示例，目标目录应不存在）。只编辑副本，确保 `plugin.json` 直接位于副本根目录。先别放进 `plugin-packages/`。

在副本的 `plugin.json` 中把顶层 `id` 从 `example-skills` 改成 `my-notes`，再改 `name` 和 `description`。只改文件夹名不会创建新的插件身份。

`<dataDir>` 是应用的数据目录：

| 平台 | 默认位置 |
| --- | --- |
| Windows | `%LOCALAPPDATA%/XDerChatBot` |
| Linux | `$XDG_DATA_HOME/xder-chat-bot`（未设置时 `~/.local/share/xder-chat-bot`） |
| 任意 | 环境变量 `XDER_DATA_DIR` 指定的目录优先 |

不需要重启：插件中心每次打开都会重新读取 `plugin-packages/`。重启应用也会重新读取。

## 2. 怎么改

- `id`：应全局唯一，匹配 `^[a-z][a-z0-9_-]{1,31}$`（2–32 位，首字符小写字母），不要占用内置包或宿主保留的 id。
- `name` / `description`：插件中心里的显示名与简介，不进入模型上下文。
- `version`：改成你自己的版本号。宿主只要求它是非空字符串，不解析语义化版本。
- `skills[]`：`name` 是模型看到的技能名（同一包内唯一），`description` 是它据以判断「要不要读」的摘要，`path` 是包内相对路径（用正斜杠）。
- 技能正文：直接改 `skills/example/SKILL.md`。可以加多个技能，每个一条 `skills[]` 记录加一个 `.md` 文件。

从仓库根目录校验副本（换成你的实际路径）：

```sh
node scripts/validate-plugin.mjs "$HOME/my-notes"
```

确认无错误、逐条检查警告后，把整个副本放到 `<dataDir>/plugin-packages/my-notes/`，不要覆盖已有包或与其他包重名。

## 3. 怎么安装启用

1. 打开聊天页右上角菜单 →「插件管理」，进入当前人物的插件中心。
2. 在列表里按你设置的 `name` 找到插件，打开详情。
3. 点「安装」。安装记录属于**当前人物**；换一个人物要再装一次，各自独立。
4. 安装后默认就是启用状态；之后可以在同一页停用/启用，配置与安装记录会保留。

## 4. 怎么验证成功

按顺序看三处，都成立才算装好了：

1. **插件中心**：该插件状态为已启用，详情页能看到技能。
2. **接口**：`GET /api/v1/characters/<cid>/plugins` 里该条目的 `state` 为 `active`，`diagnostics.skills` 为 `1`，`diagnostics.skillHashes.example` 是一串 SHA-256。
3. **聊天**：发一句「用 example 技能的要求，把这段话缩短：……」。包 id 为 `my-notes`、技能仍叫 `example` 时，模型应先调用 `plugin__my_notes__load_skill`（参数 `name: "example"`）再回答。

补充：插件中心的「日志」页在该插件启动成功后会有一条 `plugin.skills_ready`。

## 5. 常见错误

| 现象 | 原因 |
| --- | --- |
| 插件中心里根本看不到这个包 | 目录放错，或 `plugin.json` 有一处写错。**一个坏包会让整个插件目录加载失败**，应用启动时直接失败、运行中目录接口报错。先跑校验器。 |
| 安装失败，报 `config ... is required` | `config` 字段没有默认值。安装时会用空配置校验一遍，缺值就装不上（本模板没有 `config`，不受影响）。 |
| 状态 `error` | 技能文件不存在、路径越界，或正文超过 128 KiB。错误信息在插件中心该插件的状态里。 |
| 模型从不加载技能 | `description` 写得太抽象，模型看不出该什么时候用。写成「什么时候用 + 能得到什么」。 |
