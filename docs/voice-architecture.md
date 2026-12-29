# 语音插件架构

> 这份文档是语音插件的现状基线，重构时随手改这里。
>
> 总览思维导图：`docs/voice-architecture.png`（改图就改 `scripts/voice-architecture-mindmap.py` 里的文字后重跑，输出同名 PNG）。
> 下面的细分流程图用 Mermaid 画，GitHub 和 VSCode 都能直接看。
>
> 相关文档：docs/prompt-cost.md（提示词成本）、docs/plugin-system.md（插件体系）。

## 1. 一张图看全貌

![语音插件架构思维导图](voice-architecture.png)

```mermaid
flowchart LR
  subgraph BROWSER["浏览器 · React"]
    direction TB
    CAP["voiceCapture<br/>麦克风采集 16 kHz · 能量 VAD 切句"]
    SES["VoiceSession<br/>攒段 / 取段 / 回放带"]
    STATE["VoiceCall（实时通话）<br/>useVoiceChat（语音条）<br/>状态机 · 字幕 · 打断"]
    CHAT["流式聊天客户端<br/>SSE /chat"]
    TTS["VoiceStreamClient<br/>WebSocket 流式合成"]
    PLAY["WebAudio 播放<br/>voiceLivePlayback · 变速"]
    CAP --> SES --> STATE
    STATE --> CHAT
    CHAT --> STATE
    STATE --> TTS --> PLAY
  end
  subgraph SERVER["本地服务 · Go"]
    direction TB
    ROUTE["voiceplugin 路由<br/>/api/v1/voice/*"]
    ASR["voice.AsrService<br/>SenseVoice 整段识别"]
    SPK["voice.SpeakerProfiles<br/>声纹档案"]
    WAKE["voice.Wake<br/>唤醒词（未接入界面）"]
    PIPE["聊天管线<br/>提示词 · 模型 · 工具"]
    RELAY["speech_stream<br/>BreezeRelay 透传"]
    ENG["voice.Breeze<br/>引擎进程管理"]
    ROUTE --> ASR
    ROUTE --> SPK
    ROUTE --> WAKE
    ROUTE --> RELAY --> ENG
    PIPE --> RELAY
  end
  subgraph ENGINE["本地引擎与模型"]
    SV["SenseVoice onnx<br/>16 kHz 中文识别"]
    BZ["Breeze-TTS<br/>24 kHz 流式合成"]
  end
  subgraph STORE["存储"]
    DB[("chat.sqlite<br/>消息 · 通话 · 片段元数据")]
    FILES[("voice/ 目录<br/>模型 · 参考音频 · 音频文件")]
  end
  CAP -. WAV .-> ROUTE
  CHAT <--> PIPE
  TTS <--> RELAY
  ASR --> SV
  ENG --> BZ
  PIPE --> DB
  ROUTE --> DB
  ASR --> FILES
```

## 2. 一次实时通话怎么走

```mermaid
sequenceDiagram
  autonumber
  participant U as 主人
  participant B as 浏览器
  participant S as 本地服务
  participant M as 模型
  participant T as Breeze
  U->>B: 说话（麦克风一直开着）
  B->>B: 能量 VAD 切出一句
  B->>S: POST /voice/transcribe（WAV）
  S->>S: SenseVoice 整段识别 + 声纹 + 语气事件
  S-->>B: 文字 + 语气/声音标签
  B->>M: POST /chat（voice_call）
  M-->>B: SSE 流式正文（含 tone 事件）
  B->>T: WS /voice/stream：start → text → end
  T-->>B: PCM 音频流（边收边播）
  U->>B: 声音超过打断门槛
  B->>B: 停播放 · cancel 合成 · 停止生成
```

关键点：**打断靠音量门槛**（voiceVadConfig.thresholdDb + 10，持续 160 ms），**转写只在“聆听”状态提交**——这两条决定了现在还不是双工。详见第 6 节。

## 3. 流式合成协议

```mermaid
sequenceDiagram
  participant B as VoiceStreamClient
  participant R as speech_stream（Go）
  participant T as Breeze
  B->>R: WS 升级 /voice/stream?characterId=…
  B->>R: start{instruction, seed}
  R->>T: start{voice_id, instruction, split_chars, seed}
  T-->>R: ready{sample_rate} · started
  R-->>B: ready{sample_rate}
  B->>R: text{正文增量}
  R->>T: text（原样转发）
  loop 引擎按句子自己切
    T-->>R: 二进制 PCM
    R-->>B: 二进制 PCM
  end
  B->>R: end
  R->>T: end
  T-->>R: done
  R-->>B: done
```

**不要在前端自己切句**：Breeze 的 docs/websocket.md 写明，正文边流边原样送进去，它自己按句子边界切并连续出声；split_chars（我们用 300）由服务端设置。

## 4. 模块清单

### 4.1 前端 apps/web/src/plugins/voice/

| 文件 | 职责 |
| --- | --- |
| VoiceCall.tsx | 实时通话：状态机、字幕、打断、片段落库 |
| useVoiceChat.ts | 语音条：按住录音、提交、播放、落库 |
| voiceSession.ts | 采集会话：VAD 切句、攒段、取段（两条线共用） |
| voiceCapture.ts | 麦克风与 AudioWorklet、VAD 配置与电平计算 |
| voiceStream.ts | TTS 的 WebSocket 客户端（start/text/end/cancel） |
| voiceStreamReply.ts | 流式朗读一轮回复：增量送字、边播边落库 |
| voiceLivePlayback.ts | 流式音频的连续排程播放 |
| voicePlayback.ts | 语音条整段播放 |
| voiceTempo.ts | 变速（WSOLA） |
| voiceText.ts | 可朗读化、字幕去标点 |
| voiceSound.ts | 语气/声音事件前缀（[声音:开心·笑]） |
| voiceReply.ts | 音色种子等共享参数 |
| voiceSettings.ts | 语气指令等本地设置 |
| voiceApi.ts | 所有 /voice/* 请求封装 |
| index.tsx · VoiceBar.tsx · ChatVoiceRows.tsx | 插件入口、语音条按钮、消息里的语音行 |

### 4.2 服务端 apps/server/internal/voiceplugin/

| 文件 | 职责 |
| --- | --- |
| plugin.go | 插件装配：配置、引擎预热、依赖 |
| routes.go | 路由注册与开关裁剪 |
| voice.go | 转写、合成、克隆、状态 |
| speech_stream.go | /voice/stream 的 WS 中继（BreezeRelay） |
| voice_calls.go | 通话记录、片段的增改 |
| audio.go · message_tool.go | 语音条音频与 voice_send_message 工具 |
| tone.go | 语气 → 合成指令的规划 |
| pool.go · config.go · validation.go | 引擎池、配置、校验 |
| speaker_tool.go | 声纹相关工具 |

### 4.3 服务端 apps/server/internal/voice/

| 文件 | 职责 |
| --- | --- |
| asr.go | SenseVoice 整段识别（离线模型） |
| breeze.go · breeze_log.go | Breeze 引擎进程与日志 |
| stream_normalizer.go | 引擎音频流的归一化 |
| speaker_profiles*.go | 声纹档案、主人识别 |
| wake.go | 唤醒词（KWS，已实现但未接入界面） |
| audio_store.go · wav.go · loudness.go | 音频存取、WAV、电平 |
| websocket.go · config.go · stats.go | WS 辅助、配置、统计 |

## 5. 接口

| 方法 | 路径 | 用途 |
| --- | --- | --- |
| GET | /voice/status | 引擎状态（Breeze / ASR） |
| POST | /voice/prepare | 预热引擎 |
| POST | /voice/transcribe | WAV → 文字 + 声纹 + 语气事件 |
| POST | /voice/tts | 整段合成（HTTP，按块返回 PCM） |
| GET | /voice/stream | 流式合成（WebSocket） |
| POST | /voice/voices | 克隆音色 |
| POST | /voice/calls · /voice/call-request · /voice/call-end | 通话生命周期 |
| POST | /voice/calls/{id}/status · /clips | 通话状态、片段元数据 |
| PUT | /voice/call-clips/{id}/audio | 上传通话片段音频 |
| GET | /voice/messages/{id} · PUT | 语音条音频 |

## 6. 现状与缺口（双工）

| 环节 | 现在 | 目标 |
| --- | --- | --- |
| 打断判定 | 峰值 > thresholdDb + 10 且持续 160 ms；说话中还必须 AEC 生效 | 听到人声就打断（VAD / 声纹） |
| 说话时转写 | phase 不是 listening 就不提交，音频先攒着 | 一直转写 |
| 说完判定 | 固定静音时长 | Smart Turn 类模型判断语义是否说完 |
| 识别方式 | SenseVoice 整段（OfflineRecognizer） | 流式（sherpa-onnx 有 OnlineRecognizer） |
| 回声消除 | 浏览器 echoCancellation（通话里强制开） | 待验证；不够则换 WebRTC 采集 |

验证回声消除用过的临时页面：apps/web/public/echo-test.html（用完即删）。

## 7. 已移除的设计（别再改回来）

| 已删 | 原因 |
| --- | --- |
| 前端 createSpeechChunker | 切句交给 Breeze 引擎，前端不该自己切 |
| 服务端 voice.Judge / gate.go | “这句话是不是跟她说的”整套判断随重构撤掉 |
| addressed / gateReason 字段 | 同上 |
| 提示词里的 silent 出口 | 同上 |

## 8. 修改这张图的约定

1. 改结构就改这里的图，图和代码在同一个提交里。
2. 新增模块先加进第 4 节表格，再画进图。
3. 第 6 节每完成一项，就把“现在”换成“目标”的内容。

