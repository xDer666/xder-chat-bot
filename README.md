# XDerChatBot

本地 AI 陪伴聊天应用：Windows/Linux 运行，桌面和手机共用响应式 Web，SQLite 保存会话和模型配置。默认使用模拟模型，无需 API Key。界面使用 Mantine 9，动效使用 Motion 15；系统开启“减少动态效果”时自动收敛。界面采用一套固定配色：聊天区（包括内联记录和当前会话全文）为沉浸式深色，首页、历史会话列表抽屉、菜单弹层和插件设置等其他区域为浅色。配色不随系统或旧偏好变化，也不提供主题开关。后端为 Go 1.26（标准库 `net/http`、`modernc.org/sqlite`、`sherpa-onnx-go` cgo 绑定），Node.js 24 只用于前端、构建、测试与工具脚本。

本项目以 [GNU Affero 通用公共许可证第 3 版（AGPL-3.0）](LICENSE)开源，Copyright (C) 2026 xDer666。本程序是自由软件：你可以依据自由软件基金会发布的 GNU Affero 通用公共许可证（第 3 版，或你选择的更高版本）条款再分发和/或修改它。本程序分发时希望它有用，但不作任何担保，甚至不包含适销性或特定用途适用性的默示担保。分发时请保留版权声明与许可证；完整条款见 [LICENSE](LICENSE) 或 <https://www.gnu.org/licenses/>。

## 快速开始

前置条件：

- **Node.js 24 LTS**（项目基线 24.24.0）及配套 npm：只用于前端、测试和工具脚本。
- **Go 1.26 或更高版本**（`apps/server/go.mod` 指定 1.26.0），`go` 需在 PATH 中。
- **C 编译器（cgo 必需）**：`sherpa-onnx-go` 通过 cgo 调用原生语音库。Windows 安装 MinGW-w64（例如 `choco install mingw -y` 或 MSYS2）并把包含 `gcc.exe` 的目录加入 PATH；Linux 安装 gcc / `build-essential`。构建 helper 强制 `CGO_ENABLED=1`；缺少可用 C 编译器时 `npm run build` / `npm run dev` 会失败并给出可操作的安装提示。

开发模式（Vite 4311 热更新，Go 后端在本机 HTTP 4310 并自动重建重启）：

```sh
npm ci
npm run dev
```

桌面联合开发（替代上面的 `npm run dev`，不需要打包）：

```sh
npm run dev:desktop
```

- 在仓库根目录运行。若已有开发服务或桌面实例，先在原终端按 `Ctrl+C` 停止服务、从托盘退出桌面应用，避免端口或单实例锁冲突。
- 命令启动同一套 Vite 和 Go 服务，通过 Vite 代理确认状态接口可用，并在桌面 TypeScript 编译成功后打开 Electron。默认使用 HTTPS，开发服务回退到 HTTP 时桌面端同步切换。
- 改 Web 界面走 Vite 热更新，改 Go 源码沿用后端自动重建。改 `apps/desktop/src/` 下的主进程、预加载脚本或托盘代码会增量编译；失败时保留原窗口，修复保存后自动重试。成功后会重启整个桌面应用，未发送的草稿等内存状态可能丢失。
- 终端按 `Ctrl+C` 或托盘点「退出」结束联合开发。点窗口关闭按钮只是收进托盘。已单独运行 `npm run dev` 时，仍可另开终端执行 `npm run desktop`，但该方式不监听桌面源码。

构建并启动完整应用（Go 后端同时提供页面与 API）：

```sh
npm run build
npm start
```

开发打开 <https://127.0.0.1:4311>，生产式启动打开 <https://127.0.0.1:4310>。首次需信任本地根证书，见下文。`npm start` 不会编译，缺少 `apps/server/bin/xder-server(.exe)` 时会提示先运行 `npm run build`。在 **Home** 点「大肥鱼」进入聊天。每张卡是一位陪伴伙伴，不是一个会话；点角色会继续最近的对话，聊天页右上角「···」菜单里只有聊天记录和插件管理；角色设置、系统提示词、模型配置在「插件管理 → 基础对话」里，语音设置在「插件管理 → 语音」里。演示模式发送 `/disconnect` 可验证生成失败后的恢复。开发网页使用 `4311`，API 使用 `4310`。
聊天框底部左侧的圆形麦克风键进入微信式语音模式：点一下大胶囊开始说话，再点一下停止，整段录音会识别后自动发送；大肥鱼自动整轮语音回复，完整生成后才出现一条带最终时长的语音条。详见下文「语音聊天（本地 Breeze-TTS + SenseVoice）」。

**局域网访问已默认开启，并且默认使用 HTTPS。** 同一 Wi-Fi 下的手机先在浏览器打开 `http://<电脑局域网IP>:4312/` 下载并信任本地根证书（见下文「本地 HTTPS 证书」），再打开终端显示的 Network 地址（例如 `https://192.168.5.168:4311`，以当前电脑的局域网 IP 为准）。`npm start` 的 4310 端口同样以 HTTPS 对局域网开放。需要仅本机时，在当前 PowerShell 先设置 `$env:XDER_LAN = '0'` 再启动。

本工作区 Windows 已安装 `E:/Env/node24`；如果默认 `node` 是 22，在当前 PowerShell 会话先运行：

```powershell
$env:Path = 'E:/Env/node24' + [IO.Path]::PathSeparator + $env:Path
$env:XDER_VITE_CACHE_DIR = 'E:/Env/cache/xder-chat-bot/vite'
```

## 基础聊天图片

聊天框支持用 **Ctrl+V 粘贴**、拖拽到输入区，或通过文件选择按钮一次选择多张图片。图片可以单独发送，也可以与文字混合发送；发送后仍可在会话历史中回看。

图片会在处理后按限制检查，必要时压缩常见栅格图片；限制针对处理后的图片：每条消息最多 4 张，每张不超过 1 MiB，合计不超过 3 MiB，单边不超过 4096 像素，单张不超过 12MP。最终只接受 PNG 或 JPEG 图片，不支持 SVG 或任意图片 URL。

需要使用支持图片输入的兼容视觉模型，具体能力以模型服务商为准。你主动添加的图片会随请求发送给配置的模型服务商，并保存在本机聊天历史中以便回看；请按对待其他私人聊天数据的方式保护这些图片。此功能不会自动读取屏幕、截图、录屏或在后台观察，只有你主动粘贴、拖拽或选择的图片才会进入聊天。

## 本地 HTTPS 证书（语音通信用）

浏览器只允许在安全页面（HTTPS，或 `127.0.0.1` 上的 HTTP）使用麦克风，所以手机经局域网访问必须走 HTTPS。开发和生产的页面默认都使用本地自建 CA（根证书）签发的服务器证书；证书由 Go 的 `internal/localcert` 与 `xder-cert` 使用标准库 `crypto/x509` 生成和续期（不联网申请，不依赖 PowerShell/.NET、OpenSSL 或 mkcert）。

- **自动签发与续期**：`npm run dev` 调用 Go `xder-cert`（优先已构建的 bin，否则 `go -C apps/server run ./cmd/xder-cert`），`npm start` 由 `xder-server` 启动时自动确保；两者都会覆盖当前局域网 IP。`npm run cert:setup` 可手动执行并透传 `--force` / `--quiet`（例如 `npm run cert:setup -- --force`）。服务器证书有效期 365 天；IP 变化后只重签服务器证书，CA 不变，设备无需重装根证书。证书准备失败时，dev 回退 HTTP 并警告；生产在未设置 `XDER_HTTPS=1` 时也回退 HTTP。
- **证书位置**：Windows 为 `%LOCALAPPDATA%\XDerChatBot\certs`，Linux 为 `$XDG_DATA_HOME/xder-chat-bot/certs`（缺省 `~/.local/share/xder-chat-bot/certs`）；可用 `XDER_TLS_DIR` 覆盖。`xder-local-ca.cer` / `xder-local-ca.crt` 是给设备安装的根证书（`.cer` 为 DER 格式），`server.crt` / `server.key` 是服务器证书，`ca.key` 是本地 CA 私钥，**只留在本机、不要外传**。
- **开发时的证书安装引导页**：`npm run dev` 会在 `4312` 端口额外开一个仅提供根证书下载和安装步骤的 HTTP 小页面（不含任何聊天/数据接口）。电脑打开 <http://127.0.0.1:4312/>；同一 Wi-Fi 的手机打开 `http://<电脑局域网IP>:4312/`。
- **每台设备信任一次根证书**：
  - **Windows（Edge / Chrome）**：下载或双击 `xder-local-ca.cer` → 安装证书 → 当前用户 → 将所有的证书都放入下列存储 → 受信任的根证书颁发机构 → 完成，然后重启浏览器。
  - **安卓**：在设置里搜索「安装证书」或「CA 证书」（常见路径 安全 → 加密与凭据），选择这个 `.cer` 安装；不同品牌菜单名略有不同。
  - **iPhone**：用 Safari 打开安装引导页下载 → 设置 → 已下载描述文件 → 安装；再到 设置 → 通用 → 关于本机 → 证书信任设置，为 `XDerChatBot Local CA` 打开完全信任。
- **访问地址**：开发页面 `https://127.0.0.1:4311`（手机 `https://<电脑局域网IP>:4311`）；`npm start` 的页面和 API 都直接用 `https://…:4310`。开发模式下 API 4310 仍在 Vite 后面经本机 HTTP 通信，手机浏览器只访问 4311；生产模式由服务端自己提供 HTTPS。
- **回退/重置**：设置 `XDER_HTTPS=0`（PowerShell：`$env:XDER_HTTPS = '0'`）可恢复纯 HTTP，但此时手机无法使用麦克风。删除整个 `certs` 目录会连 CA 一起重建，已安装的设备需要重新信任新根证书。

## 语音聊天（本地 Breeze-TTS + SenseVoice）

语音聊天直接在聊天框里进行，**全程本地**：说话用 Breeze-TTS-2.cpp（`breeze-server`，Q8_0 GGUF + Vulkan，24 kHz 裸 PCM），听话用 Go 后端的 `sherpa-onnx-go` v1.13.8 cgo 绑定（SenseVoice-Small int8；整句 WAV 一次 POST 到本机）。语音不上云；本地引擎失败时只提示错误，**不会回退**到浏览器在线识别或系统 TTS。

**聊天框里的语音消息**

- 默认是文字输入框，左侧圆形麦克风键切换到微信式语音模式：底部一行是左圆键盘键、中央大胶囊和右下角常驻加号（底部栏不设设置齿轮）；大肥鱼回复期间在加号左侧额外出现一个「打断」圆键。**点一下「点按 说话」开始录音，再点一下「点按 停止」结束输入并自动发送**；录音中间的停顿只用于切分有效语音，不会自动结束或提交。录音期间右侧没有麦克风静音开关或设置按钮，停止录音只通过中央胶囊的「点按 停止」。停止后整段 WAV 与识别文字一起作为你的消息，大肥鱼开始正常生成回复。文字输入模式下右下角同样是圆形加号（输入为空且空闲时显示；输入文字后该位置变成发送，生成/停止时变成停止）。点加号会在输入栏下方滑出微信式底部抽屉，里面是「语音通话」——点开立即进入全屏微信式通话界面并响铃等待大肥鱼自己决定接不接（模型根据此刻心情与聊天上下文生成接听/拒接，不新增聊天气泡）；接听后她用带自己语气的语音先打招呼再进入聆听，拒接/没接通显示对应画面；首次说话时会自动创建会话。点输入框、抽屉外、按 Esc 或开始输入都会收起抽屉。
- 你发语音时，大肥鱼自动用语音回复。聊天窗与 Go 后端维持一条长连接语音会话：LLM 一边流式出字，可朗读文本就一边送进同一个 Breeze 会话，流式归一化后的 PCM 到达就边收边播，不再等整轮 TTS 全部生成。完整回复播完、合并并保存整条 WAV 后才把最终语音条写入聊天；播放期间不显示增长中的临时语音条，插话打断则不保存半截语音条。持久连接不可用时自动退回整轮 HTTP 合成，此时完整语音条写入聊天后才由语音条自身播放并显示状态。播放完成后不会自动重播第二遍，语音条保留下来可手动回放。一轮回复仍只有一条 assistant 语音消息。
- 每个可回放的语音条都带时长和**可直接点按、拖动的波形**，没有独立的播放按钮：轻点波形从头开始播放，播放中再点一次即停止并把进度归零；在波形区域按住左右滑（或聚焦后用方向键）选择播放位置，已选中部分波形会加深，没有额外的底部进度条，松开后从所选位置开始播放；播放中按住拖动不会打断播放，松开后继续从新位置播放（键盘聚焦时方向键选位，空格或回车播放/停止）。语音条不展示识别文字，也不提供文字展开入口；语音消息和普通文字消息共用同一会话历史，文字照常进入模型上下文。
- 语音模式替换文字输入行。大肥鱼生成或播放回复期间不显示“正在输入”，中央胶囊仍然可点并显示「点按 插话」：点一下立即停止当前 LLM/TTS 或自动朗读，并马上开始录下一段（再点一下「点按 停止」结束并发送）；麦克风不会因环境声自动打断回复。右侧圆形停止键只做「打断」，不开始新录音。左侧圆形键盘键只关闭语音输入并切回文字输入，已经停止录音并发送的请求不会取消，大肥鱼仍会完成回复并保存完整语音条。没有关闭回复语音的开关，语音设置统一放在「插件管理 → 语音」的插件面板里（可调整停顿、语速、语气、seed 和克隆固定音色），底部语音栏不再有设置按钮。
- 音频存在数据目录的 `voice-messages/<uuid>.wav`（用户 16 kHz、回复 24 kHz 单声道 16-bit PCM WAV）；SQLite 的 `messages` 只通过 003 迁移增加 `audio_id` / `audio_duration_ms`，不保存 BLOB，旧消息保持纯文字。

**安装（约 3.7GB，一次性）**

```sh
npm run voice:setup
```

脚本下载到语音目录（默认 `<数据目录>/voice`，Windows 为 `%LOCALAPPDATA%\XDerChatBot\voice`）并校验：

- Breeze-TTS-2.cpp v0.1.7 x64 Vulkan 包（Windows zip 做 sha256 校验；Linux 用同版本 Linux 包），解压到 `breeze/server`；
- `breeze-tts-2-q8_0.gguf`（约 3.4GB，sha256 校验）放到 `breeze/models`；
- SenseVoice int8（2025-09-09，`model.int8.onnx` + `tokens.txt`）解压到 `asr/sherpa-onnx-sense-voice-zh-en-ja-ko-yue-int8-2025-09-09`；
- `breeze/voices/dafeiyu.breeze`：默认固定音色（用文字描述 + seed 42 生成 7.2 秒参考音频后保存；已存在则跳过）。

下载默认走 `gh-proxy.com` 与 `hf-mirror.com`，可用 `XDER_GITHUB_MIRROR` / `XDER_HF_MIRROR` 覆盖；模型和二进制来自 [Breeze-TTS-2.cpp](https://github.com/HoppouAI/Breeze-TTS-2.cpp)（Apache-2.0）与 [sherpa-onnx](https://github.com/k2-fsa/sherpa-onnx)。Breeze 与 SenseVoice 在后端启动时由 `/api/v1/voice/prepare` 同一套流程在后台预热，并常驻到服务退出；刷新网页或退出语音模式不会卸载模型。页面打开时也会再触发一次幂等预热作兜底。

**语音怎么走**

- 两端引擎在后端启动时就于后台预热（Breeze 加载 + 预热约 10–20 秒，SenseVoice 约 1 秒），常驻后点圆形麦克风进入语音模式即可直接说话；仅在刚启动、模型仍在加载或预热失败重试时，中央胶囊才显示“正在准备语音…”，左键盘键可退出。若引擎曾异常退出，再次进入语音模式会重新预热（`GET /voice/status` 为 `stopped`/`error` 时前端调用 `POST /voice/prepare`）。原全屏 VoiceCall 页的 settingsOnly 分支已无入口（语音设置归「插件管理 → 语音」的插件面板，全屏页只承担完整通话）；聊天窗右下角加号抽屉里的「语音通话」打开完整全屏通话：进入即响铃（WebAudio 合成回铃音约 3 声，可随时点「取消」），同时调用不落库的 `POST /api/v1/voice/call-request` 让模型决定接听/拒接；接听后自动接通并由她的语音先开口打招呼，拒接显示「对方已拒绝」及她的理由，模型超时/失败显示「暂时无法接通」；新对话首次说话时自动建会话；通话中挂断会在停麦、停播、终止本轮生成并上报挂断后自动关闭全屏通话层，直接回到未卸载的底下聊天页（不刷新，保留会话、草稿和滚动位置），不再停留“通话结束”页或要求再点返回；取消拨号同样直接关闭。拒接仍显示她的拒绝理由、未接/接通失败仍显示暂时无法接通，由用户点返回聊天离开。挂断/取消/拒接/未接通时前端调用 `POST /api/v1/voice/call-end` 上报终止原因。
- 浏览器 `getUserMedia` 采集 16 kHz 单声道 PCM（开启回声消除/降噪，**关闭自动增益**）→ AudioWorklet → 能量 VAD：默认高灵敏拾音 `thresholdDb -38 dB`、`minSpeechMs 160 ms`、`preRollMs 400 ms`（在 `apps/web/src/voiceCapture.ts` 里可调）；`dispatchSilenceMs` 默认 **1000 ms**，可在「插件管理 → 语音」里切换 0.6 / 0.8 / 1.0 / 1.2 / 1.5 / 2.0 秒。更轻/更小的声音也尽量能触发；噪声环境仍可能误触发，音量不能可靠判断距离，身份仍靠下面的声纹。点按开始录音才打开麦克风，停顿处切出的有效片段只在前端累计；第二次点按停止时立刻释放麦克风，才把整段录音（含 400ms 预卷）编码成一个 WAV，**一次 POST** `/api/v1/voice/transcribe` 交给本机 SenseVoice，识别成功后把同一份 WAV 的 base64 随生成请求发出。识别、等回复、合成和播放期间不占用麦克风。
- 回复仍走现有流式生成。每次生成都用统一的 `messageType` 明确告诉模型消息类型：`text` 文字消息（`persona.TextMessageGuidance`：主人用文字发来，她可自选文字回复，或调用插件提供的 `voice_send_message` 工具用语音条回复，不是语音条也不是通话）、`voice_message` 语音条（`persona.VoiceMessageGuidance`：现在收到的是异步语音消息，不是实时通话，主人可能过一会儿才点开，她可自选文字或语音条回复）、`voice_call` 全屏语音通话（`persona.VoiceCallGuidance`：正在进行实时语音通话，对方在线听、可随时打断）。对应提示只在本轮 system 消息里追加、不落库；后端以本轮是否调用 `voice_send_message` 决定回复形态与语气（实时通话仍读首行 JSON 控制对象）。旧字段 voice/voiceMode 只在 API 解码层兼容映射到 messageType。进入语音模式且引擎就绪后，浏览器连接同源 `GET /api/v1/voice/stream`（WebSocket；开发经 Vite WSS 代理，生产由 Go 提供），Go 只为该连接建立一次 Breeze WebSocket，并在 `start` 固定 `voice_id`、`seed`、`split_chars: 300`，`instruction` 用浏览器送来的默认语气指令；`cfg_scale` 不再固定 1——`1.0` 在 Breeze 里等于关闭引导（语气指令与内联标签只是建议），所以默认行为改成「带情绪的一轮才打开引导」：这一轮用配置里的「情绪合成强度」（`cfgScale`，默认 2.5，官方可用区间 1.0–3.0），普通中性句子仍回落到 `1.0`，既不粗糙也不多花一倍的合成时间。`cfg_scale` 只在 `start` 帧里被读取，要换强度就在本轮还没开口、引擎空闲时重发一次 `start`（会话与音色不变），其余情况用官方 `instruction` 帧改这一句之后的表演。前端把 LLM 增量清洗为可朗读文本后逐段作为 `text` 送入同一会话，`end` 结束本轮但不关闭；下一轮继续用同一会话，离开语音模式、切换会话或连接异常才关闭。每轮她自带的语气由浏览器用 `instruction_set` 控制帧在首个 `text` 前送入同一会话，不重连、不新建 Breeze 会话（`instruction_set` 只是浏览器→Go 的协议名，Go 再翻成 Breeze 认的 `instruction` 帧；原样转发会被引擎当未知帧丢掉）；缺失时回退到设置里的语气描述/默认中性指令。插话发送 `cancel`，会话保持。Go 将 Breeze 二进制 PCM 送入会话级 `StreamingSpeechNormalizer`：前约 250ms 有效语音定标到 `-18 dBFS` RMS，之后用约 600ms 时间常数缓慢跟随，始终沿用同一增益状态，超过软膝的峰值用 `tanh` 限制在 `-1 dBFS` 内；浏览器继续做可选 WSOLA 语速处理，收到音频立即用 WebAudio 调度播放并累计实际播放的同一份采样。流式通路失败时回退到 `POST /api/v1/voice/tts` 的整轮 HTTP 合成与归一化兜底。
- **聊天窗语音条**：用户消息在第二次点按停止、识别完成并真正提交后，于生成 `start` 事件到达时立刻从文字记录变成可播放语音条（录音中的停顿不会触发）。大肥鱼的回复不显示任何增长中的临时条；实时流式音频播完且整轮采样齐全后，才上传 `PUT /api/v1/messages/:id/audio` 并把带最终时长的完整语音条写入聊天；刚刚实时播放过的音频不会再次自动播放，语音条保留下来可手动回放。HTTP 兜底路径则在完整条写入后用共享 HTMLAudioElement 播放。语音回复只保存一条 assistant 消息；`GET /api/v1/voice/messages/:audioId` 支持 `Accept-Ranges: bytes` 与单段 `Range`（返回 206 + Content-Range），越界范围返回 416。旧文字聊天仍按多气泡规则运行。
- **自动说话人标签**：`npm run voice:setup` 安装约 28MB 的本地 CAM++ 中文说话人向量模型（`<数据目录>/voice/speaker/`）。每次语音识别成功后，服务端用同一份 16 kHz 音频提取向量，与本机 `profiles.json` 中已有匿名声纹比较余弦相似度：≥0.40 视为同一声音并沿用档案，≥0.50 才缓慢更新声纹中心（避免被偶发混入的声音带偏），否则新建 `user-1/user-2…`。启动时会把余弦≥0.38 的相似旧档案按样本数加权合并到最早的规范档案（当前实测把 user-2…user-5 合并进 user-1，共 16 样本），合并前先在声纹目录写 `profiles-before-merge-*.json` 原样备份，并把旧档案 ID 持久化为 `mergedFrom`；服务启动时幂等改写历史消息和通话语音条里的声纹归属。编号只用于内部稳定标识，不叫「主人」也不直接展示；语音里明确说“我叫/叫我某名字”时，`SpeakerProfiles.learnName` 把姓名写到规范声纹档案，后续界面显示姓名；已匹配的匿名老档案显示「熟悉的声音」，只有刚创建、尚未认识的档案显示「陌生的声音」（都不加底色或胶囊，助手语音条不加标签）。此标签同时用于普通用户语音条的气泡外上方、全屏通话中的用户字幕以及通话详情语音条的说话人；`VoiceTranscription.speakerName` 携带这个显示标签，普通消息与通话轮次仍保存 `speaker_id/speaker_name`，通话语音条由迁移 008 增加 `speaker_id/speaker_name` 快照。`GET /sessions/:id` 返回前还会用当前声纹档案里的已学姓名覆盖同 speakerId 的历史消息与通话语音条显示（没有姓名时保留熟悉/陌生兜底），所以名字学会后旧语音条也会立刻从「陌生的声音/熟悉的声音」替换成姓名。模型侧新增 `persona.VoiceprintGuidance`，追加到 TextMessageGuidance / VoiceMessageGuidance / VoiceCallGuidance：它只看到消息前缀标签与姓名，不认识原始向量、相似度、档案总数，也没有声纹查询工具；问“认得我的声音吗/我是谁”时按标签如实回答（姓名可称呼，熟悉但匿名则说记得声音但不知名字，陌生则坦诚认不出），不自行猜名。SQLite 迁移 004/006 写消息说话人快照，历史与长期记忆用 `[用户一（姓名）]` 或 `[用户一]` 标签。没有姓名线索时不会猜测真实姓名，也不是人脸/身份证明。
- **她自带的语气（每轮，语音条走工具参数、通话走 JSON 控制）**：所有语音回复（聊天窗语音、保存的语音条、全屏通话的每轮回答及接听开场白）由大肥鱼自己决定语气并带出。语音条的 `tone` 是 `voice_send_message` 的工具参数，实时通话的 `tone` 来自首行 JSON 控制对象（Go `chat/reply_mode.go` 校验），两条路径都在正文第一个 delta 之前通过 SSE `{type:"tone", instruction}` 发给前端；`tone` 只用于合成，不进入正文、聊天记录或语音条文字。全屏来电判定本身也是 JSON，响应里的 `tone` 供接听开场白使用。前端：聊天窗的持久 WS 每轮在首段 `text` 前发 `instruction_set`；整轮 HTTP 兜底与全屏通话的 TTS 队列每项各带本轮语气；没有 tone 时回退「插件管理 → 语音」里的语气描述（默认中性）。语气里带笑、叹气、哭腔这类发声事件时，Go 会在送进引擎的首段文本前插一个内联标签（英文正文用 `(laugh)` / `(sigh)` 这类写法，中文正文优先用 `[笑]` / `[叹气]`），这类标签一般要 `cfg_scale` 2–3 才真的发出声音（配置低于 2 而这一轮要出标签时会抬到官方事件下限 2.0）；标签只加在上行文本里，不回写聊天记录、语音条文字或通话字幕。
- **回复形态由大肥鱼自己选，语音条走插件工具**：对于 `text`（文字消息）和 `voice_message`（语音条）输入，想用语音条回复时模型先调用语音插件的 `voice_send_message`（可选 `tone`），工具返回「已切换到语音条模式」并要求它接着用口语直接写正文；不想用语音就正常写正文，不再需要任何控制头。`chat/tools.go` 的工具循环把本轮送过的工具名、每次调用的参数（脱敏后）、耗时、成败与返回长度记进本轮快照；`chat/generations.go` 在正文第一包 delta 之前通过 SSE 发 `replyMode:"voice"` 和 `tone`（顺序不能反：前端靠 `replyMode` 在第一个 delta 之前设好隐藏与朗读流）。工具表过态之后，本轮后续不再送工具，模型只能写正文，避免白跑一轮 upstream。全屏 `voice_call` 仍用首行 JSON 控制对象（`mode` 固定为 `voice`），`chat/reply_mode.go` 的解析一行没删：旧提示词、遗留 `【回复：…】`/`【语气：…】` 标签，以及不调工具直接写头的模型都还能工作，同一轮两者冲突时以工具为准。`buildModelHistory` 把这轮的消息类型指引（含 `voice_send_message` 指路）作为 system 消息放在记忆、摘要和更早对话之后、当前用户消息之前，避免真实模型在长历史里忽略靠前的格式要求；mock 仍回显最后一条非 system 消息。无有效形态信息时按输入类型兜底（文字→文字，语音条/通话→语音）。后端把文字回复保留为多气泡、语音回复收成一轮一条；普通文字聊天的 `useChat` 在 `replyMode:"voice"` 时先隐藏文字回退，整轮 HTTP TTS（`tone` 优先，缺失回退「插件管理 → 语音」里的默认语气；沿用可选 WSOLA 语速）生成 WAV、保存音频并挂成语音条后自动播放，合成失败才显示原文并提示；聊天窗语音模式的 `useVoiceChat` 在 `replyMode:"text"` 时关闭本轮 TTS、按文字消息提交并回到聆听。
- **语音状态与挂断终止事件**：全屏通话挂断/取消/拒接/未接通时 `POST /api/v1/voice/call-end` 把对应中文系统事件（如「主人挂断了刚才的语音通话，通话已经结束…」）按会话追加到 `<数据目录>/voice-call-events.json` 小队列（最多 8 条，无 SQLite 结构变更）；下一轮任何模型调用（文字聊天、语音消息回复或下一次来电判定）都会把待投递事件作为 system 消息注入历史，模型流成功后清除，不显示为聊天气泡、不写入消息表。现在每次拨号都会先确保已有会话（新对话会自动建立），所以取消、拒接、未接通也有会话可承载状态记录；仅在会话或记录创建失败时不会出现气泡。
- **语速**：Breeze 本身没有原生语速参数（OpenAI 兼容字段 `speed` 会被忽略，`instructions` 只能说“慢一点/快一点”且时长不稳定），所以语速由浏览器在合成阶段做**保持音高的 WSOLA 时间拉伸**（`apps/web/src/voiceTempo.ts`）。「插件管理 → 语音」提供 0.8× / 0.9× / 1.0× / 1.1× / 1.2× / 1.3×，默认 1.0× 直接走原速；非 1.0× 只改变节奏，不改固定音色与音高，选择存在 `localStorage` 的 `xder-voice-speed`，下次进入语音模式时生效。保存的是整轮完整、已按语速拉伸的音频，自动播放和回放保持相同语速。
- **固定音色与克隆**：默认已保存 `breeze/voices/dafeiyu.breeze`，以后每次合成都传 `voice: "dafeiyu"`，不再重新 voice design，所以音色稳定。固定音色下的默认指令为中性表达 `Speak clearly and naturally.`；浏览器里曾保存的旧“soft/youthful/shy”默认描述会自动迁移为中性指令，用户自行改过的自定义语气仍保留，作为大肥鱼未携带语气时的兜底指令并只影响表达方式，不改音色；语音回复中她自带的语气优先；`seed` 默认 42 存在浏览器本地。展开「克隆音色」可上传 5–20 秒清晰人声 WAV（≤8MB）并填写逐字原文，保存后覆盖当前固定音色（默认 `dafeiyu`；可用 `XDER_VOICE_ID` 换 id），下一句即生效；也可以用 Breeze CLI（`--ref-audio/--ref-text/--save-voice/--voices-dir`）生成。
- **打断与失败**：大肥鱼生成或自动朗读时不会显示“正在输入”。中央胶囊显示「点按 插话」并保持可点：点一下会停掉正在合成的 TTS / 自动播放，取消当前 LLM 生成（若还在生成），并立刻开始录下一段；右侧圆形停止键同样可停止当前回复，但不会自动开录。语音条只保存完整生成的一整轮音频；还没生成完就被打断的回复不显示半截语音条，只保留停止/失败状态或文字。若音频已经完整生成并写入语音条，仅自动播放被打断，完整语音条仍保留在聊天中。
- 语音请求失败时只提示错误，不回退云端。仍建议戴耳机：即使开了回声消除，外放仍可能影响语音识别。
- 相关接口：`GET /api/v1/voice/status`、`POST /api/v1/voice/prepare`、`POST /api/v1/voice/transcribe`（`audio/wav`）、`GET /api/v1/voice/stream`（WebSocket 持久语音会话：JSON 控制帧含 `start`/`instruction_set`/`text`/`end`/`cancel` + 归一化 s16le PCM 二进制帧）、`POST /api/v1/voice/tts`、`POST /api/v1/voice/call-request`（不落库的来电自决，返回 `{decision:"accept"|"reject", reply, tone?}`）、`POST /api/v1/voice/call-end`（上报挂断/取消/拒接/未接通终止原因 `{sessionId?, reason}`）（整轮 HTTP 兜底：接收整轮可朗读文本，返回整轮归一化 PCM；`X-Xder-Audio-*` 响应头记录增益/响度/峰值）、`POST /api/v1/voice/voices`（克隆固定音色）、`POST /api/v1/sessions/:id/generations`（可选 `audioBase64`）、`PUT /api/v1/messages/:id/audio`（`audio/wav`）、`GET /api/v1/voice/messages/:audioId`。麦克风仍要求 HTTPS（见上节）。
- **语音通话记录（一次拨号一条气泡）**：迁移 007 新增 `voice_calls` 与 `voice_call_clips`，并给 `messages` 增加可空 `call_id`。每次拨号（包括新对话）先创建会话与 `ringing` 记录，接通更新为 `active`，挂断为 `completed`（记录时长），取消/拒接/未接通分别记 `cancelled`/`declined`/`missed`；同一尝试始终只有一条记录，主聊天与普通消息按时间合并显示成一个居中的「语音通话」气泡，挂断自动收起通话层后立刻能看到最终状态。新的 `voice_call` 生成请求带 `callId`，原始文字轮次仍正常写入消息表供模型历史、记忆和压缩使用，但公开会话详情只返回普通消息与通话记录。接通后前端按时间顺序预留 `voice_call_clips`（开场白→用户→她的回复）：用户说话直接上传原始 16 kHz WAV，她的回复采集实际合成给本次通话的 PCM（含语速处理）封成 WAV 上传；尚未有音频的占位不展示。点接通气泡打开详情，按时间列出双方可播放的语音条、开场白标记、说话人和时长，复用共享播放器；已有旧通话文字全部保留原样，无法追溯补音频。入口：`apps/server/internal/store/migrations/007_voice_call_records.sql`、`store/voice_calls.go`、`api/voice_calls.go`、`apps/web/src/VoiceCall.tsx`、`ChatPane.tsx`、`voiceApi.ts`、`chatApi.ts`、`packages/contracts`。新增接口：`POST /api/v1/voice/calls`、`POST /api/v1/voice/calls/:id/status`、`POST /api/v1/voice/calls/:id/clips`、`PUT /api/v1/voice/call-clips/:id/audio`；会话详情新增 `calls`。本轮未运行自动化测试或真实双端语音回归。
- **语音条输入的状态提示**：实时 WebSocket 只是增强，无法建立时静默回退到整轮语音合成，不再在输入栏弹“实时语音未连接”之类的冗余告警；语音发送按钮仅在按住/录制期间用强调色，发送后的触摸残留悬停保持中性色，不会一直变绿。
- **已知限制**：Breeze 同时只跑一路（默认 `--parallel 1`），加载/预热约 10–20 秒并占用约 4GB 显存（后端启动时即在后台进行并常驻）；克隆参考音频目前只接受 WAV（≤8MB），覆盖固定音色后下一句生效；语音回复一轮一条完整语音条，不按文字多气泡拆分，未完整生成的音频不保存；多人同时通话、语音文件自动清理尚未实现；Linux 包与流程尚未在本机实测。

## 构建和验证

| 命令 | 用途 |
| --- | --- |
| `npm run build` | `tsc -b` + Vite 构建前端，再用 `scripts/build-server.mjs` 以 `CGO_ENABLED=1` 构建 `xder-server`、`xder-cert`、`xder-diagnostics` 到 `apps/server/bin/`，并复制 sherpa-onnx 运行库 |
| `npm start` | Node launcher 启动已构建的 `apps/server/bin/xder-server(.exe)`（不编译、不退回 `go run`）；证书由 Go 服务启动时确保，页面与 API 在 <https://127.0.0.1:4310> |
| `npm run dev` | 一键启动 Vite 4311（HMR）和 Go 后端 4310（固定 HTTP，`XDER_HTTPS=0`，Vite 代理）；轮询 Go/SQL 变更在临时目录重建并重启后端；准备证书和 4312 安装引导页；可选自动启动记忆 sidecar |
| `npm run dev:desktop` | 启动上述开发服务并监听桌面工程；增量编译通过后启动或重启 Electron，不打包 |
| `npm run desktop` | 连接已运行的开发服务，编译并单独启动一次 Electron |
| `npm run typecheck` | `tsc -b`（前端、`packages/contracts` 与测试配置） |
| `npm run test:go` | `CGO_ENABLED=1 go -C apps/server test ./...` |
| `npm test` | 依次运行 Go 测试、类型检查、Vitest |
| `npm run test:e2e` | 构建后运行桌面 Chromium 与手机尺寸 WebKit 测试；Playwright 通过 `scripts/run-xder-go.mjs start` 启动已构建 Go 后端；首次先安装浏览器 |
| `npm run cert:setup` | 调用 Go `xder-cert` 本地证书 CLI（优先 `apps/server/bin`，否则 `go -C apps/server run ./cmd/xder-cert`）；参数原样转发，如 `npm run cert:setup -- --force` |
| `npm run diagnostics` | 调用 Go `xder-diagnostics`（同样优先 bin，否则 go run）；原样保留 `-- list ...` 参数与退出码，见「诊断日志」 |
| `npm run lint` | ESLint 静态检查全部剩余 JS/TS |
| `npm run format:check` | Prettier 格式检查 |
| `npm run voice:setup` | 下载/校验 Breeze-TTS 与 SenseVoice 本地语音模型（约 3.7GB） |
| `npm run memory:setup` | 安装 SQLite 长期记忆服务到用户数据目录（独立 Python 依赖，不改系统环境） |
| `npm run memory:service` | 单独启动长期记忆服务（`npm run dev` 会自动尝试启动已安装的服务） |
| `npm run memory:backfill` | 预演把历史完整对话回填到记忆库；加 `-- --apply` 才写入 |

浏览器安装：`npx playwright install chromium webkit`；Linux 缺少系统浏览器依赖时可在 CI 使用 `npx playwright install --with-deps chromium webkit`。本工作区将 `PLAYWRIGHT_BROWSERS_PATH` 设为 `E:/Env/cache/ms-playwright`。

### 构建产物与原生库

- 产物：`apps/server/bin/xder-server(.exe)`、`xder-cert(.exe)`、`xder-diagnostics(.exe)`，以及 `apps/web/dist/`。`npm run build` 默认在 `apps/server/bin` 生成全部三个 Go 命令；`npm start` 只使用这些已构建产物。
- `xder-server` 的本地语音通过 `sherpa-onnx-go` v1.13.8 的 cgo 绑定链接原生库，因此构建时 **必须 `CGO_ENABLED=1` 且有 C 编译器**（构建 helper 已强制设置 `CGO_ENABLED=1`）。Windows 用 MinGW-w64 的 `gcc`，Linux 用发行版的 gcc；缺少编译器时 `npm run build` 会指出安装方法，不会静默退化。
- 构建 helper 按当前平台/架构从 Go 模块缓存复制运行库到 `xder-server` 旁：Windows 为 `sherpa-onnx-c-api.dll`、`onnxruntime.dll`；Linux 为 `libsherpa-onnx-c-api.so`、`libonnxruntime.so`（ARM64 同样映射）。这些是模块实际 LDFLAGS 直接链接的库；Linux 上还依赖系统的 `libstdc++.so.6` / `libgcc_s.so.1`（安装 `build-essential` 时已具备）。`scripts/run-xder-go.mjs` 启动时会把二进制目录前置到 `PATH` / `LD_LIBRARY_PATH`，Linux 构建同时嵌入 `$ORIGIN` rpath，所以 `npm start` 和 Playwright 不会因找不到 DLL/SO 失败。**不要只复制 exe**：手工分发时需带上同目录的运行库。
- `npm run dev` 把每代重建的 `xder-server` 与运行库放进 `os.tmpdir()` 下本次运行专属的临时目录（可用 `XDER_DEV_BUILD_DIR` 指定其父目录），不污染项目；新构建成功后才停止旧后端并启动新进程，后端构建失败时保留上一次成功启动的后端并在修复保存后重试。退出（含 Ctrl+C）会终止后端、Vite 和可选记忆 sidecar 的进程树并清理临时目录。
- `npm run test:go` 同样会从 Go 模块缓存定位当前平台的原生库目录并前置到 `PATH` / `LD_LIBRARY_PATH`，确保 `go test` 生成的临时测试二进制也能加载 DLL/SO。
- `npm run cert:setup` / `npm run diagnostics` 未构建时回退 `go -C apps/server run ./cmd/...`，参数与退出码原样转发；`npm start` 明确不回退。

## 模型与数据

- **Home → 模型配置**：选择 OpenAI 兼容模型，填供应商的 Base URL（例如 `https://api.openai.com/v1`，**不含** `/chat/completions`）、模型名和所需的 API Key，测试连接通过后点「保存并启用」。测试只发送固定的测试消息；聊天时，会将当前对话的上下文发送至配置的服务商。Base URL 使用 HTTPS，本机环回地址也可用 HTTP。
- 真实模型聊天固定请求低思考等级（OpenAI 兼容字段 `reasoning_effort: "low"`）；如果服务商不支持该字段并返回 400 或 422，会自动改用不附带该字段的请求，沿用该模型默认行为。连接测试不附带思考等级参数。
- 页面保存的模型配置（启用模式、Base URL、模型名和 API Key）写入本机数据目录的 SQLite，重启后仍然生效，并优先于环境变量启动配置；测试连接不会写入配置。后端不回传 API Key，也不把它写入日志或浏览器存储；数据库文件及相关备份包含该密钥，请按敏感数据保护。尚未在页面保存过配置时按环境变量启动：默认 `XDER_MODEL_MODE=mock`；也可启动前设置 `XDER_MODEL_MODE=openai`、`XDER_API_BASE`、`XDER_MODEL` 和服务商要求的 `XDER_API_KEY`。
- 默认数据库位于 Windows `%LOCALAPPDATA%/XDerChatBot` 或 Linux `$XDG_DATA_HOME/xder-chat-bot`（缺省 `~/.local/share/xder-chat-bot`）。用绝对路径 `XDER_DATA_DIR` 可指定独立数据目录。
- 默认对局域网开放且不设认证；页面与 API 默认使用本地 HTTPS 证书（见上文「本地 HTTPS 证书」），仅在你确认可信的局域网使用；同网设备可访问现有聊天、模型配置。要关闭局域网访问，设置 `XDER_LAN=0` 后重启。手机需与电脑在同一 Wi-Fi / 网段。

## 长期记忆（XDer Memory）

长期记忆由本机可选的 `mcp-memory-service` 14.0.0 提供，使用它的 **SQLite + `sqlite-vec` 后端**，不引入独立数据库服务。当前实现为第一阶段：

- 原始聊天仍以 `chat.sqlite` 的 `messages` 为永久证据母本，不因记忆功能修改或删除。
- 每轮完整回复（主人一句 + 大肥鱼完整回复）在回复完成后异步写入记忆服务，并带会话/消息 ID、发生时间、来源和说话人标签。**每个会话就是一个角色，使用独立作用域 `xder:session:<会话ID>`；不会跨会话读取或写入记忆。**
- 发送新请求前，用当前消息和最近一条主人消息做 **BM25 + 向量混合检索**，最多取 5 条，在 1800 字符预算内作为独立的 system 记忆段注入；记忆只是回忆材料，不会改写人设、不改写历史。
- 记忆服务不可达或超过 1.5 秒时本次自动跳过记忆，聊天照常进行；未写入的轮次仍保存在原话库，可重新回填。
- 自动整合/受控遗忘目前**未启用**（`MCP_CONSOLIDATION_ENABLED=false`）；先只做可追溯的对话记忆召回，不自动删除或改写记忆。

**安装与启动**

1. 需要 Python 3.11+（可用 `XDER_MEMORY_PYTHON` 指定解释器）。运行 `npm run memory:setup`：依赖装到数据目录下的 `memory-service/site-packages`，并生成 `memory-settings.json`；不会安装到全局 Python。
2. `npm run dev` 会自动尝试启动已安装的记忆服务；单独启动用 `npm run memory:service`。生产模式 `npm start` 前也需另开终端运行它。设置 `XDER_MEMORY_AUTOSTART=0` 可关闭 dev 自动启动。
3. 记忆服务只监听本机 `http://127.0.0.1:4313`（可用 `XDER_MEMORY_PORT` 改端口）。首次启动通过 `hf-mirror.com` 下载本地中文 ONNX 模型 `bge-small-zh-v1.5`（512 维、约 95MB 权重，缓存于用户目录 `.cache/mcp_memory/onnx_models/bge-small-zh-v1.5`）；可用 `XDER_HF_MIRROR` 换镜像。
4. 已有聊天记录可回填：先运行 `npm run memory:backfill` 预演，再运行 `npm run memory:backfill -- --apply`。按完整轮次写入并用标签去重，可重复执行。

**配置与数据**

- `memory-settings.json`（默认在 `%LOCALAPPDATA%/XDerChatBot/memory-settings.json`）保存 `enabled`、`url`、`maxResults`、`maxChars`、`timeoutMs`；服务地址仅接受本机环回 HTTP。也可用 `XDER_MEMORY_ENABLED=0/1`、`XDER_MEMORY_URL` 覆盖。
- 记忆库位于数据目录下的 `memory-service/data/memory.sqlite3`，`memory-service/backups` 为服务备份目录；依赖和数据库都在账号数据目录下，模型缓存另存于用户目录 `.cache/mcp_memory/onnx_models`。**记忆库包含私人对话明文**，备份与导出按敏感数据处理；不要把记忆服务或 Dashboard 暴露到局域网/公网。
- `/api/v1/memory/status` 返回 `{ enabled, available, url }` 便于自检；无记忆服务时该接口仍返回 `enabled:false` 或 `available:false`，不影响聊天。
- 尚未实现：事实卡片、实体关系图、自动反思/整合、记忆管理界面和星图；后续可在现有 SQLite 记忆库和来源元数据上继续加。

## 角色上下文与自动压缩

聊天页右上角菜单新增 **角色设置**，每个会话可单独配置上下文窗口（K tokens，默认 100K，范围 8K–2000K），保存后下一轮生效；所有压缩阈值按该窗口的百分比计算，不写死绝对 token：

| 预算 | 占窗口 | 100K 窗口时 |
|---|---:|---:|
| 回复输出预留 | 8% | 8K |
| 触发后台压缩 | 80% | 80K |
| 压缩后目标 | 60% | 60K |
| 最近对话保留原文 | 45% | 45K |
| 滚动摘要上限 | 8% | 8K |
| 长期记忆召回上限 | 2% | 2K |

- 达到触发线后，回复完成时后台调用当前聊天模型，把最旧的完整对话按约 15% 窗口的小块并入滚动摘要；不阻塞当前回复。只有达到阈值才触发，未达到时零额外模型调用。
- 摘要只作为独立 system 背景块，不写回人设、不替代原话；每块带压缩边界、模型名和提示词版本。压缩失败、超时或回复被打断时不推进边界，下次重试。
- 生成前仍按当前 `session_settings` 重新核算：摘要＋最近原文＋记忆召回＋人设若超过输入硬上限（窗口－8% 输出预留），临时丢弃最旧对话消息作为应急保护，不修改原话库。
- 数据为纯增量：`session_settings` 存每会话上下文窗口，`session_context_summaries` 存派生滚动摘要；`messages` 原话永久保留。候选接口：`GET/PUT /api/v1/sessions/:id/settings`，请求/响应 `{ contextWindowTokens }`。
- 说明：tokens 为保守估算（非 ASCII 字符按 1、ASCII 按约 4 字符 1 token，另加消息开销）；实际计数以模型服务商为准。

## 诊断日志（本机）

从本功能启用起，服务会把排查所需的证据写到数据目录的 `logs/` 下（默认 Windows `%LOCALAPPDATA%\XDerChatBot\logs`，Linux `$XDG_DATA_HOME/xder-chat-bot/logs`），不改 SQLite 表结构，也不替代原话库：

- `logs/runtime/YYYY-MM-DD.jsonl`：应用运行日志。记录服务启动/就绪、模型配置切换（仅模式、模型名、地址、是否有 Key，不记录 Key）、API 请求方法/路径/状态码/耗时/请求 ID、模型连接测试、每次上游尝试（HTTP 状态、是否低思考回退、耗时或异常）、记忆召回/写入结果、摘要任务结果和生成最终状态/错误栈。
- `logs/turns/YYYY-MM-DD/<generationId>.jsonl`：每一轮生成一个追加式诊断文件。先写 `turn_started`，结束时写完整的 `turn_snapshot`，随后异步追加 `memory_write`（记忆写回回执）和 `compaction`（是否触发压缩、完成/失败、摘要边界）。

每轮 `turn_snapshot` 包含：

- 实际发给模型的最终 `messages` 原文（system 人设、可选语音提示、实际注入的记忆、实际使用的滚动摘要、模型历史原文和当前用户消息），以及模型模式/名称/Base URL（不包含 API Key）。
- 上下文预算、拟合前后的估算 token、应急裁剪丢了几条消息、本轮摘要边界与摘要版本。
- 记忆召回的查询、状态（hit/empty/cooldown/failed 等）、耗时、HTTP 状态、服务返回原文与截断提示；客户端裁剪前后的字符/token 数、`clippedByClient` 和最终真正放进 system 消息的 `injectedBlock`。
- 每次上游 HTTP 尝试（含 400/422 后去掉 `reasoning_effort` 的重试）、首 token/整轮耗时、分段数与最终落库消息 ID、`complete/stopped/failed` 状态、错误名称、调用栈、HTTP 状态和最多约 2KB 的上游错误响应摘要。

**查看**（只读本机文件，不新增网络接口）：

```powershell
npm run diagnostics -- list --limit 10
npm run diagnostics -- latest
npm run diagnostics -- latest --full
npm run diagnostics -- show <generationId> --json
npm run diagnostics -- runtime --limit 40 --level error
```

`npm run diagnostics` 由 Go 命令 `xder-diagnostics` 提供；`scripts/run-xder-go.mjs` 优先运行 `apps/server/bin/xder-diagnostics`，未构建时回退 `go -C apps/server run ./cmd/xder-diagnostics`，原样转发参数与退出码。

- `list` 看最近的轮次摘要；`show` 看单轮的记忆返回原文/注入块、预算、上游尝试、错误栈、写回与压缩回执，`--full` 可展开完整模型请求，`--json` 输出原始事件。`runtime` 可加 `--grep 文本` 筛选。
- 默认保留 **30 天**，每天按本地日期分文件，写日志时顺带清理过期文件；可用环境变量 `XDER_LOG_RETENTION_DAYS` 调整为 1–3650 天。
- 日志写入失败只会向标准错误输出一条限频提示，不会让聊天或生成失败。
- **隐私**：运行日志和每轮快照含对话/提示词/记忆明文，只保存在本机数据目录，请像保护原话库一样保护；日志不记录 Authorization 请求头，API Key 只以 `hasApiKey` 布尔值出现，并对已注册的真实 Key 字符串做二次抹除。
- **范围**：逐轮快照从本功能启用后开始积累，之前的轮次没有历史注入日志，只能像之前一样用原查询重放核对；`chat.sqlite` 原话仍永久保留，快照到期清理不会影响聊天记录。

## 文档

- 规范：[AGENTS.md](AGENTS.md)
- 技术选型、备份与升级：[TECH-STACK.md](TECH-STACK.md)
- Go 后端模块契约：[apps/server/ARCHITECTURE.md](apps/server/ARCHITECTURE.md)
