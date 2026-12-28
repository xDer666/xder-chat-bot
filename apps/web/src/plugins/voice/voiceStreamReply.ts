import type { MessageAudio } from "@xder/contracts";
import type { SpokenReplyStream } from "../../useChat";
import { saveMessageAudio } from "./voiceApi";
import { encodeWavMono } from "./voiceCapture";
import {
  clearLiveSpokenReply,
  liveSpeechPlayer,
  markLiveSpokenReply,
} from "./voiceLivePlayback";
import {
  mergeSamples,
  readVoiceSeed,
  readVoiceSpeed,
  resolveVoiceInstruction,
  synthesizeSpeechWav,
} from "./voiceReply";
import { WsolaTimeStretcher } from "./voiceTempo";
import { toSpeakable } from "./voiceText";
import { VoiceStreamClient } from "./voiceStream";

/** 本地 WebSocket 正常几百毫秒就 ready，超过这个时间就当流式不可用。 */
const connectTimeoutMs = 8_000;
/** end 之后等引擎把这一轮合成完的上限；超时就先保存已经念出去的那一段。 */
const finishTimeoutMs = 12_000;
/** 连接失败后暂停多久再尝试流式，避免每条回复都白等一次连接超时。 */
const retryStreamAfterMs = 60_000;
/** 服务端拒收单段超过 2000 字的文本；留足余量按句末切段顺序发送。 */
const maxTextChunkLength = 1_200;

let streamUnavailableUntil = 0;

function markStreamAvailable() {
  streamUnavailableUntil = 0;
}

function markStreamUnavailable() {
  streamUnavailableUntil = Date.now() + retryStreamAfterMs;
}

/** 给一笔「有上限的等待」：连接和收尾都不能无限挂着，否则聊天层会一直转圈。 */
function withTimeout<T>(task: Promise<T>, ms: number, message: string) {
  return new Promise<T>((resolve, reject) => {
    const timer = window.setTimeout(() => reject(new Error(message)), ms);
    task.then(
      (value) => {
        window.clearTimeout(timer);
        resolve(value);
      },
      (error: unknown) => {
        window.clearTimeout(timer);
        reject(error);
      },
    );
  });
}

export interface SpokenReplyStreamOptions {
  /** 本轮语气描述；为空时用用户保存的设置。 */
  instruction?: string;
  messageId: string;
  /**
   * 这一轮一声都没出（连接失败，或 WebAudio 被自动播放策略挡住）时的补播回调。
   * 音频已经落库，交给语音条自己的播放入口补上，用户至少能听到这一段。
   */
  onSilent?: (audio: MessageAudio) => void;
}

/**
 * 边生成边合成边播放。
 *
 * 聊天层每收到一段正文就 push 一次累积全文，这里 diff 出还没念过的后缀送进
 * 实时合成会话；回来的 PCM 立刻排进 LiveSpeechPlayer（边到边响），同时留一份
 * 样本，收尾时整段编码成 WAV 落库成语音条。diff 的写法和通话模式的
 * pumpStreamSpeech 一致，区别只在这里还要负责落库。
 */
class StreamedSpokenReply implements SpokenReplyStream {
  private readonly client: VoiceStreamClient;
  private readonly options: SpokenReplyStreamOptions;
  private readonly instruction: string;
  private readonly seed: number;
  private readonly speed: number;
  private readonly opening: Promise<void>;
  private readonly chunks: Float32Array[] = [];
  private sampleRate = 0;
  private sampleCount = 0;
  private stretcher: WsolaTimeStretcher | null = null;
  /** 最近一次 push 进来的「完整可朗读正文」。 */
  private text = "";
  /** 已经送进合成的正文；只有和 text 对齐才算得出发给引擎的增量。 */
  private sent = "";
  private connected = false;
  /** 引擎报错或连接中断的原因；只用于判断还要不要兜底。 */
  private failure: string | null = null;
  /** 正文定稿：finish 之后不再接受 push，但收尾音频还要收。 */
  private sealed = false;
  /** 这一轮到此为止：之后迟到的音频一律丢弃。 */
  private closed = false;
  private finishing: Promise<MessageAudio | null> | null = null;

  constructor(options: SpokenReplyStreamOptions) {
    this.options = options;
    this.instruction = resolveVoiceInstruction(options.instruction);
    this.seed = readVoiceSeed();
    this.speed = readVoiceSpeed();
    // 一轮语音回复一个会话：连接、合成、落库都在这一条流里，结束就关掉，
    // 不把 Breeze 会话挂在后台空等。
    this.client = new VoiceStreamClient({
      onAudio: (samples, sampleRate) => this.receive(samples, sampleRate),
      onError: (message) => {
        // 引擎报错：不再期待后续音频，已经排上的声音让它放完，收尾时保存这一段。
        this.failure = message;
      },
      onUnexpectedClose: () => {
        this.failure = "实时语音连接已中断。";
        markStreamUnavailable();
      },
    });
    // 新的一轮先清掉上一轮可能还在播的尾巴，再登记「这条消息正在朗读」。
    liveSpeechPlayer.startReply();
    liveSpeechPlayer.ensure();
    markLiveSpokenReply(options.messageId);
    this.opening = this.open();
  }

  private async open() {
    try {
      await withTimeout(
        this.client.connect(this.instruction, this.seed),
        connectTimeoutMs,
        "实时语音连接超时。",
      );
      if (this.closed) {
        this.client.close();
        return;
      }
      this.connected = true;
      markStreamAvailable();
      // 连接期间收到的正文在这一刻一次补发（push 时还没连上，flush 会直接返回）。
      this.flush();
    } catch {
      if (this.closed) return;
      // 连不上不弹错：整段兜底仍然能念出这条回复，只是没有边生成边响。
      markStreamUnavailable();
    }
  }

  push(fullText: string) {
    if (this.sealed || this.closed) return;
    this.text = toSpeakable(fullText);
    this.flush();
  }

  get remainingMs() {
    // 未排入 WebAudio 时走整段补播，按保存的音频时长计。
    return liveSpeechPlayer.scheduledBlocks ? liveSpeechPlayer.remainingMs : undefined;
  }

  finish(messageId: string): Promise<MessageAudio | null> {
    // 幂等：聊天层在停止/失败路径上可能再收一次尾，不要合成第二遍。
    this.finishing ??= this.settle(messageId);
    return this.finishing;
  }

  cancel() {
    if (this.closed) {
      // 已经收尾过了，但聊天层不一定会走到 commit：换会话、被新任务顶掉、
      // 组件卸载都会在这之后中止。settle 成功时故意把标记留给「音频到位」那一步清，
      // 所以这里必须兜一次，否则那条消息会永远停在「正在朗读」。
      // clearLiveSpokenReply 只对当前标记生效，重复调用无副作用。
      clearLiveSpokenReply(this.options.messageId);
      return;
    }
    this.closed = true;
    this.sealed = true;
    // 让引擎丢掉还没合成的部分，并把已经排进队列的声音立刻停掉。
    this.client.cancelTurn();
    this.client.close();
    liveSpeechPlayer.stop();
    clearLiveSpokenReply(this.options.messageId);
  }

  /** 把「还没念过的后缀」送进合成。 */
  private flush() {
    if (!this.connected || this.sealed || this.closed) return;
    const text = this.text;
    if (!text || text === this.sent) return;
    if (!text.startsWith(this.sent)) {
      // 新全文不是「已发文本的延长」：服务端修订正文、或 markdown 在流中收敛
      // （例如代码块补上结束围栏后，同一段文字的可朗读版本会整体变短）都会这样。
      // 猜增量会把半句错话念出去，所以这一轮不发，只把游标挪到新全文上：
      // 后面新增的文字会在下一次 push 时重新对齐、接着念。
      this.sent = text;
      return;
    }
    const suffix = text.slice(this.sent.length);
    this.sent = text;
    // 只有空白/标点的增量不值得单独送一句，游标已经前进，不必发。
    if (suffix.trim()) this.sendText(suffix);
  }

  /**
   * 把一段正文送给引擎；长尾巴在句末切成几段顺序发。
   * 服务端对单段文本有 2000 字上限，整段超限会被拒收，那样这一轮就只剩
   * 前面已经合成出来的音频，后面的字全丢。
   */
  private sendText(text: string) {
    let rest = text;
    while (rest.length > maxTextChunkLength) {
      const window = rest.slice(0, maxTextChunkLength);
      const boundary = Math.max(
        window.lastIndexOf("。"),
        window.lastIndexOf("！"),
        window.lastIndexOf("？"),
        window.lastIndexOf("，"),
        window.lastIndexOf("\n"),
      );
      const end = boundary > 0 ? boundary + 1 : maxTextChunkLength;
      this.client.sendText(rest.slice(0, end));
      rest = rest.slice(end);
    }
    if (rest.trim()) this.client.sendText(rest);
  }

  private receive(samples: Float32Array, sampleRate: number) {
    if (this.closed || samples.length === 0) return;
    if (this.sampleRate === 0) {
      this.sampleRate = sampleRate;
      this.stretcher =
        this.speed === 1
          ? null
          : new WsolaTimeStretcher(this.speed, sampleRate);
    }
    // 引擎中途换采样率：宁可少念一段，也不要按错误的速率出声。
    if (this.sampleRate !== sampleRate) return;
    const stretched = this.stretcher ? this.stretcher.push(samples) : samples;
    if (stretched.length === 0) return;
    this.record(stretched);
  }

  /** 落库和播放用同一份样本（变速之后的），听到什么就存什么。 */
  private record(samples: Float32Array) {
    this.chunks.push(samples.slice());
    this.sampleCount += samples.length;
    liveSpeechPlayer.schedule(samples, this.sampleRate);
  }

  /** 还没念过的尾巴；前缀对不上时整段不发，宁可少念也不念半句错话。 */
  private remaining() {
    const text = this.text;
    if (!text.startsWith(this.sent)) return "";
    return text.slice(this.sent.length).trim();
  }

  private flushStretcher() {
    const stretcher = this.stretcher;
    this.stretcher = null;
    if (!stretcher || this.closed) return;
    const tail = stretcher.flush();
    if (tail.length > 0) this.record(tail);
  }

  private async settle(messageId: string): Promise<MessageAudio | null> {
    if (this.closed) return null;
    this.sealed = true;
    let saved = false;
    try {
      await this.opening;
      if (this.closed) return null;
      if (!this.text) {
        // 全文没有可朗读的文字：这一轮没有音频可存，让引擎把这一轮丢掉。
        this.client.cancelTurn();
        return null;
      }
      let audio: MessageAudio | null;
      if (!this.connected || (this.failure !== null && this.sampleCount === 0)) {
        // 流式这一轮没出声：退回整段合成，行为与以前的整段路径完全一致，
        // 用户仍然拿到一条带时长的语音条。
        audio = await this.synthesizeWholeTurn(messageId);
      } else {
        audio = await this.streamAndSave(messageId);
      }
      if (audio === null) return null;
      saved = true;
      if (liveSpeechPlayer.scheduledBlocks === 0) {
        // 音频攒下来了却一声没出（WebAudio 被自动播放策略挡住）：交给语音条
        // 自己的播放入口补播，别让用户以为这条回复是纯文字。
        this.options.onSilent?.(audio);
      }
      return audio;
    } finally {
      this.closed = true;
      this.client.close();
      // 成功落库时标记留到「音频到位」那一步再清（见 ChatVoiceRows），
      // 否则聊天层换上新语音条之前会先露出一帧文字气泡。
      if (!saved) clearLiveSpokenReply(messageId);
    }
  }

  private async streamAndSave(messageId: string): Promise<MessageAudio | null> {
    const remainder = this.remaining();
    this.sent = this.text;
    // end 里带上剩余正文，引擎合成完这一轮就回 done。
    // 收尾失败/超时不拦落库：声音已经出去了，没有语音条反而更奇怪。
    await withTimeout(
      this.client.endTurn(remainder),
      finishTimeoutMs,
      "语音合成收尾超时。",
    ).catch(() => undefined);
    this.flushStretcher();
    if (this.sampleCount === 0) return null;
    const wav = encodeWavMono(
      mergeSamples(this.chunks, this.sampleCount),
      this.sampleRate,
    );
    return saveMessageAudio(messageId, new Blob([wav], { type: "audio/wav" }));
  }

  /** 整段兜底：流式不可用时走原来的「一次到底」路径，顺带把整段音频交给播放器。 */
  private async synthesizeWholeTurn(
    messageId: string,
  ): Promise<MessageAudio | null> {
    const text = this.text;
    if (!text) return null;
    const { wav, samples, sampleRate } = await synthesizeSpeechWav({
      text,
      instruction: this.instruction,
      seed: this.seed,
      speed: this.speed,
    });
    if (this.closed) return null;
    this.sampleRate = sampleRate;
    liveSpeechPlayer.schedule(samples, sampleRate);
    return saveMessageAudio(messageId, new Blob([wav], { type: "audio/wav" }));
  }
}

/**
 * 聊天层的流式朗读入口。
 *
 * 返回 null 表示这一轮不做流式：最近连接失败过（一分钟内）、或浏览器没有
 * WebSocket，就让聊天层照旧走整段 synthesize，不为一条注定的失败去等超时。
 * 返回句柄后即使连接在途中失败，finish 内部也会退回整段合成，不会丢语音。
 */
export function createSpokenReplyStream(
  options: SpokenReplyStreamOptions,
): SpokenReplyStream | null {
  if (typeof WebSocket === "undefined") return null;
  if (Date.now() < streamUnavailableUntil) return null;
  return new StreamedSpokenReply(options);
}
