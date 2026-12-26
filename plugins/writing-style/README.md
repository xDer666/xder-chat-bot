# 文笔与网感（writing-style）

给大肥鱼用的文笔插件：让她说话像真人，而不是像模型。

## 它做了什么

- **两个技能**（作为提示词注入，模型可随时加载全文）
  - `human-tone`：句子、标点、真人接话方式、必须避免的模型腔
  - `meme-usage`：热梗什么时候用、什么时候别用、频率上限
- **一个 MCP 语料服务**（stdio）
  - `search_meme` 检索热梗（含释义、出处、情绪标签）
  - `random_memes` 随机刷一批梗
  - `tone_examples` 取真实对话原句，感受真人语气
  - `corpus_status` 看语料库状态
  - `refresh_corpus` 立即从 GitHub 拉最新数据

## 自带界面

插件包声明了 `ui`，详情页会多一个「界面」页签，在无同源权限的沙箱 iframe 里加载 `ui/index.html`，用来说明语料库状态与工具用法。

## 语料来源

| 语料 | 来源 | 许可 | 规模 |
| --- | --- | --- | --- |
| 中文网络热梗 | [chinese-meme-dict](https://github.com/re-skylar/chinese-meme-dict) | CC BY 4.0 | 10808 条 |
| 真实对话语气 | [CPED](https://github.com/scutcyr/CPED) | Apache-2.0 | 取原句样本 |

语料**不随插件包分发**，由插件在运行时下载并缓存在本机，默认每 24 小时检查一次更新。离线时继续用已有缓存。

## 安装

```sh
node scripts/install-writing-style.mjs
```

脚本会把 `plugins/writing-style` 复制到数据目录的 `plugin-packages/writing-style`，
并生成带绝对路径的 `plugin.json`（宿主不执行 `npm install`，也不解析相对路径）。

然后在应用里打开 **人物插件中心**，找到「文笔与网感」安装并启用即可。

## 缓存位置

`<dataDir>/writing-style/cache/`（`memes.json`、`tone.json`、`meta.json`）。
删掉这个目录会重新下载。

## 许可

插件代码 AGPL-3.0（随本仓库协议）。第三方语料许可见 [NOTICE.md](NOTICE.md)。