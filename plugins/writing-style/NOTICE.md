# NOTICE — 第三方数据与许可

本插件的代码以 AGPL-3.0 授权（随本仓库协议）。它运行时下载的两份语料属于第三方，各自的许可如下。

## 1. 中文网络梗词库 chinese-meme-dict

- 来源：https://github.com/re-skylar/chinese-meme-dict
- 许可：**CC BY 4.0**
- 作者：sky（出品/出力）、楠（Token 赞助）
- 规模：10808 条
- 要求：使用时须署名，见仓库 attribution.required_notice。

## 2. CPED 中文个性化情绪对话语料

- 来源：https://github.com/scutcyr/CPED
- 许可：**Apache-2.0**
- 出品：华南理工大学
- 用途：本插件只取其中真实对话原句作为语气参考样本。

## 说明

语料由插件在运行时从上述 GitHub 仓库拉取并缓存在本机，不随插件包分发。
如果上游仓库变更或删除，插件会保留本机已有缓存并继续工作。