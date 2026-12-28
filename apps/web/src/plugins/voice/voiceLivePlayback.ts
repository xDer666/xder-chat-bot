import { useSyncExternalStore } from "react";

/**
 * 流式朗读的音频出口：先攒一小段缓冲，再背靠背排程出声。
 *
 * 文字回复以前是「整段合成 → 整段 WAV → 再从头上播」：合成慢只是等得久，不会卡。
 * 改成边合成边播之后，每块 PCM 一到就接在上一块的尾巴后面，而这一层是拿
 * Math.max(nextTime, currentTime) 硬接的——一旦这块来晚了，它就从「现在」开始放，
 * 中间那段变成静音。真机上合成速度一掉（引擎进程泄漏时 RTF 能掉到 0.25，比实时慢
 * 4 倍），每块音频都比上一块播完更晚到，播放器只能一块一块地断，用户听到的就是
 * 「一卡一卡」。是流式播放把「慢」翻译成了「碎」。
 *
 * 这里加一层抖动缓冲，把「慢」重新翻译成「等」：
 * 1. 起播前先攒够 targetSeconds（初始 800 ms），攒下的块一次背靠背排出去；
 * 2. 播放中发现时间轴已经落后于 context.currentTime（供不上了），不再用 Math.max
 *    硬接（那等于在句子中间塞静音），而是停止排程、记一次欠载、把目标缓冲翻倍，
 *    等重新攒够再起播；听感从「一连串碎响」变成「短暂停顿后接着念」；
 * 3. 每轮结束打一行 [voice-live] JSON 日志，真机上照这行数字判断是引擎慢还是
 *    浏览器调度问题。
 *
 * 缓冲只吸收「平均供得上、偶尔晚一拍」的抖动。合成速率持续低于实时时，任何固定
 * 缓冲都会被耗干，那是引擎侧的问题（该看 estRtf 去查引擎），不是播放器能掩盖的。
 */

/** 每块音频提前多少秒排进 WebAudio：留一点调度余量，免得第一句被切头。 */
const leadSeconds = 0.06;

/**
 * 起播前先攒多少音频。
 *
 * 选 800 ms 的依据：中文 TTS 大约每秒 4–6 个字，800 ms 差不多是半句话的声音，
 * 攒这么一段才开口，用户听感上仍然是「回答立刻开始」，却足够吸收正常抖动（一两块
 * 音频晚到几十到几百毫秒）——不攒这一下，每个晚到的块都会在句子里留一个缺口。
 * 再往上加就接近 1 秒，开始像「语音助手在思考」，首字延迟的代价超过它吸收抖动的
 * 好处。这个代价每轮只付一次：起播后缓冲靠后续音频自己续上。
 */
const startBufferMs = 800;

/**
 * 目标缓冲的封顶值：欠载后一路翻倍，最多到这里（800 → 1600 → 3200 三步）。
 *
 * 3200 ms 约 15–20 个汉字的语音，已经是「一整句话」的量级；再大就从「顿一下」
 * 变成「等了很久才开口」。合成速率持续低于实时（RTF < 1）时，无论缓冲多大都会
 * 被耗干——要完全不断只能攒完整段再播，那是退化回改造前的行为；到这一步该查的是
 * 引擎（看日志里的 estRtf），不是继续加大缓冲。
 */
const maxBufferMs = 3_200;

/** 判断「这一轮没有更多音频了」的静默窗口：下限 / 上限，实际值按实测块间隔自适应。 */
const idleFloorMs = 350;
const idleCeilMs = 2_000;

let liveSpeechRms = 0;
const speechRmsListeners = new Set<() => void>();

function notifySpeechRms() {
  for (const listener of speechRmsListeners) listener();
}

function setLiveSpeechRms(rms: number) {
  const next = Number.isFinite(rms) ? Math.min(1, Math.max(0, rms)) : 0;
  if (liveSpeechRms === next) return;
  liveSpeechRms = next;
  notifySpeechRms();
}

/** 清除当前 PCM 音量；没有 PCM 时始终保持 0，不用定时器伪造嘴型。 */
export function resetLiveSpeechRms() {
  setLiveSpeechRms(0);
}

function readSpeechRms(samples: Float32Array) {
  let sum = 0;
  for (const sample of samples) sum += sample * sample;
  const rms = Math.sqrt(sum / Math.max(1, samples.length));
  // PCM RMS is usually far below 1. Map the speech band to 0..1 so quiet but
  // audible TTS still produces a visible mouth movement without changing audio.
  const floor = 0.025;
  const ceiling = 0.18;
  return Math.min(1, Math.max(0, (rms - floor) / (ceiling - floor)));
}

/** 当前流式 PCM 的 RMS（0..1）；没有新 PCM 时自动回到 0。 */
export function getLiveSpeechRms() {
  return liveSpeechRms;
}

export function subscribeLiveSpeechRms(listener: () => void) {
  speechRmsListeners.add(listener);
  return () => {
    speechRmsListeners.delete(listener);
  };
}

/** 渲染层用：订阅流式 PCM RMS，直接映射到嘴型音量。 */
export function useLiveSpeechRms(): number {
  return useSyncExternalStore(
    subscribeLiveSpeechRms,
    getLiveSpeechRms,
    getLiveSpeechRms,
  );
}

/** 攒在缓冲里、还没排进 WebAudio 的音频。 */
interface PendingChunk {
  samples: Float32Array;
  sampleRate: number;
}

export class LiveSpeechPlayer {
  private context: AudioContext | null = null;
  /** 下一块 PCM 最早可以在什么时候起播（WebAudio 时钟）。 */
  private nextTime = 0;
  private readonly sources = new Set<AudioBufferSourceNode>();
  /**
   * 本轮已接收、并且一定会出声的块数（含还压在缓冲里等着起播的块）。
   * 缓冲期间也计数，调用方「scheduledBlocks === 0 才算一声没出」的判断才不会把
   * 「还在攒缓冲」误判成「没出声」而重复播放。
   */
  private audible = 0;
  /** 攒着还没排进队列的音频，起播时一次性背靠背排出去。 */
  private pending: PendingChunk[] = [];
  private pendingSeconds = 0;
  /** 本轮是否已起播；false 表示正在攒缓冲（或在等欠载后的重新起播）。 */
  private started = false;
  /** 起播阈值：攒够这么多音频才开口。欠载后翻倍，见 enterUnderrun()。 */
  private targetSeconds = startBufferMs / 1000;
  /** 本轮欠载次数。 */
  private underrunCount = 0;
  /** 本轮收到的块数 / 音频秒数 / 首末到达时刻，用来估算合成速率。 */
  private chunkCount = 0;
  private producedSeconds = 0;
  private firstChunkAt = 0;
  private lastChunkAt = 0;
  /** 相邻两块的平均到达间隔（指数平滑），用来判断「这一轮没有更多音频了」。 */
  private chunkGapMs: number | null = null;
  private idleTimer: number | null = null;
  /** 嘴型计时器按 WebAudio 的实际 when 排程，而不是按 PCM 到达时刻排程。 */
  private speechRmsTimers = new Set<number>();
  private speechRmsEpoch = 0;
  private speechRmsToken = 0;
  /** 第几轮：日志里带上一轮序号，方便和用户描述的那句话对上。 */
  private round = 0;

  get scheduledBlocks() {
    return this.audible;
  }

  /** 仍待播放的时长，已播放的部分不再计入字幕计时。 */
  get remainingMs() {
    const queued = this.context ? Math.max(0, this.nextTime - this.context.currentTime) : 0;
    return Math.ceil((queued + this.pendingSeconds) * 1000);
  }

  /** 本轮欠载次数：>0 说明这一轮被合成速度拖住过。 */
  get underruns() {
    return this.underrunCount;
  }

  /** 当前起播阈值（ms）：欠载后翻倍，每轮重置回 startBufferMs。 */
  get targetBufferMs() {
    return Math.round(this.targetSeconds * 1000);
  }

  /** 此刻还压在缓冲里、没排进队列的音频时长（ms）。 */
  get bufferedMs() {
    return Math.round(this.pendingSeconds * 1000);
  }

  /**
   * 估算合成速率：每秒墙钟合成出多少秒音频。
   * 1 = 刚好跟得上实时播放，0.25 = 比实时慢 4 倍（真机排查时说的 RTF 就是这个口径）。
   * 本轮只有一块音频时量不出跨度，返回 null。
   */
  get estRtf(): number | null {
    const wallSeconds = (this.lastChunkAt - this.firstChunkAt) / 1000;
    if (this.chunkCount < 2 || this.producedSeconds <= 0 || wallSeconds < 0.05)
      return null;
    return this.producedSeconds / wallSeconds;
  }

  /**
   * 惰性建 AudioContext，没在运行时尝试 resume。
   *
   * 浏览器只允许「创建 / resume 发生在用户手势里」的上下文出声，所以点发送时的
   * prime() 会先调一次这里；之后合成回来的音频才不会被自动播放策略拦住。
   */
  ensure(): AudioContext | null {
    let context = this.context;
    if (!context || context.state === "closed") {
      try {
        context = new AudioContext();
      } catch {
        // 浏览器没有 WebAudio：这一轮不出声，但音频仍然会落库成语音条。
        return null;
      }
      this.context = context;
      this.nextTime = 0;
      // 新上下文等于时间轴归零：缓冲里的音频要重新攒够再起播。
      this.started = false;
    }
    // Safari 还会出现 "interrupted"（来电、切后台之后），一并尝试恢复。
    if (context.state !== "running")
      void context.resume().catch(() => undefined);
    return context;
  }

  /**
   * 收一块 PCM：攒够缓冲就排进队列，返回这块是否被收下（会出声）。
   * 上下文没跑起来（自动播放策略或没有 WebAudio）时返回 false，调用方照样把
   * PCM 攒起来落库——放不出声不代表要丢音频。
   */
  schedule(samples: Float32Array, sampleRate: number): boolean {
    if (samples.length === 0 || !(sampleRate > 0)) {
      this.clearPlaybackSpeechRms();
      return false;
    }
    const context = this.ensure();
    // state 不是 running 时排进去也不会出声，攒在队列里只会让声音越拖越晚。
    if (!context || context.state !== "running") {
      this.clearPlaybackSpeechRms();
      return false;
    }

    this.noteChunk(samples.length / sampleRate);

    // 播放中已经落后于时间轴：上一块播完了，这一块才到，中间那段就是用户听到的
    // 「卡」。这里不再用 Math.max 硬接（那等于把缺口摊成一整段里反复出现的静音），
    // 而是退回攒缓冲状态重新起播——听感变成一次短暂停顿。
    if (this.started && this.nextTime < context.currentTime) {
      this.enterUnderrun();
    }

    // 这一块已经收下了：要么马上排进队列，要么先压在缓冲里等着一起起播。
    this.audible += 1;

    if (!this.started) {
      this.hold(samples, sampleRate);
      if (this.pendingSeconds >= this.targetSeconds) {
        this.startBuffered(context);
      } else {
        // 整轮音频可能本来就不够阈值：静默一会儿就当作这一轮说完了，立刻放，
        // 不让短回复陪着缓冲一起等。
        this.armIdleFlush();
      }
      return true;
    }

    if (!this.enqueue(context, samples, sampleRate)) {
      this.audible -= 1;
      return false;
    }
    return true;
  }

  /** 新的一轮开始：一条回复一个播放通道，先清掉上一轮还没播完的尾巴。 */
  startReply() {
    this.stop();
    resetLiveSpeechRms();
    this.round += 1;
    this.audible = 0;
  }

  /** 立刻静音：停掉所有已排程的块、丢掉缓冲，并把这一轮的统计打一行再归零。 */
  stop() {
    this.clearPlaybackSpeechRms();
    this.clearIdleFlush();
    for (const source of this.sources) {
      source.onended = null;
      try {
        source.stop();
      } catch {
        // 还没 start 就被停掉。
      }
      try {
        source.disconnect();
      } catch {
        // 已经断开。
      }
    }
    this.sources.clear();
    this.nextTime = 0;
    this.reportAndReset();
  }

  /** 插件关闭或运行时卸载：停声并关掉 AudioContext。 */
  dispose() {
    this.stop();
    this.audible = 0;
    const context = this.context;
    this.context = null;
    if (context) void context.close().catch(() => undefined);
  }

  /** 把一块音频压进缓冲。复制一份样本：缓冲可能压上几秒，不依赖调用方数组的生命周期。 */
  private hold(samples: Float32Array, sampleRate: number) {
    this.pending.push({ samples: samples.slice(), sampleRate });
    this.pendingSeconds += samples.length / sampleRate;
  }

  /**
   * 进入欠载状态：记一次、把目标缓冲翻倍、时间轴归零回到「攒缓冲」。
   * 翻倍是为了给下一段留更多余量，避免一整段回复里反复欠载；有上限，否则一次
   * 欠载就会让后半句等上十几秒。
   */
  private enterUnderrun() {
    this.underrunCount += 1;
    this.targetSeconds = Math.min(this.targetSeconds * 2, maxBufferMs / 1000);
    this.started = false;
    this.nextTime = 0;
    this.clearPlaybackSpeechRms();
  }

  /** 从「现在」之后一点开始，把缓冲里的块背靠背排出去。 */
  private startBuffered(context: AudioContext) {
    const buffered = this.pending;
    this.pending = [];
    this.pendingSeconds = 0;
    this.clearIdleFlush();
    // 首播和欠载后的重新起播都从「现在 + 一点余量」开始，不去接已经过去的时间轴。
    this.nextTime = context.currentTime + leadSeconds;
    this.started = true;
    for (const chunk of buffered) {
      // 单块失败就跳过：后面还有音频，不能因为一块坏掉让整轮静音。
      if (!this.enqueue(context, chunk.samples, chunk.sampleRate)) {
        this.audible -= 1;
      }
    }
  }

  /** 排一块音频到时间轴上的下一格，返回是否真的排进了队列。 */
  private enqueue(
    context: AudioContext,
    samples: Float32Array,
    sampleRate: number,
  ): boolean {
    let buffer: AudioBuffer;
    try {
      buffer = context.createBuffer(1, samples.length, sampleRate);
    } catch {
      return false;
    }
    buffer.getChannelData(0).set(samples);
    const source = context.createBufferSource();
    source.buffer = buffer;
    source.connect(context.destination);
    // 紧接上一块的尾巴：缓冲攒过的部分因此是无缝的，缺口只在真正欠载时出现一次。
    const when = this.nextTime;
    this.nextTime = when + buffer.duration;
    this.sources.add(source);
    source.onended = () => {
      // 播完才断开：提前 disconnect 会把还在出的声音掐掉。
      if (!this.sources.delete(source)) return;
      try {
        source.disconnect();
      } catch {
        // 已经断开。
      }
    };
    try {
      source.start(when);
    } catch {
      this.sources.delete(source);
      // 这块没排上：把时间轴退回原处，别让下一块接在一段空白后面。
      this.nextTime = when;
      try {
        source.disconnect();
      } catch {
        // 已经断开。
      }
      return false;
    }
    this.schedulePlaybackSpeechRms(context, samples, when, buffer.duration);
    return true;
  }

  /**
   * 让嘴型跟随真正开始播放的 PCM。schedule() 可能提前数百毫秒收到块，
   * 因此不能在收到块时更新 RMS，否则缓冲期会出现「嘴先动、声音后到」。
   */
  private schedulePlaybackSpeechRms(
    context: AudioContext,
    samples: Float32Array,
    when: number,
    duration: number,
  ) {
    const epoch = this.speechRmsEpoch;
    const token = ++this.speechRmsToken;
    const level = readSpeechRms(samples);
    let startTimer = 0;
    const start = () => {
      this.speechRmsTimers.delete(startTimer);
      if (epoch !== this.speechRmsEpoch) return;
      setLiveSpeechRms(level);
      const endTimer = window.setTimeout(() => {
        this.speechRmsTimers.delete(endTimer);
        if (epoch === this.speechRmsEpoch && token === this.speechRmsToken)
          setLiveSpeechRms(0);
      }, Math.max(0, duration * 1000));
      this.speechRmsTimers.add(endTimer);
    };
    startTimer = window.setTimeout(
      start,
      Math.max(0, (when - context.currentTime) * 1000),
    );
    this.speechRmsTimers.add(startTimer);
  }

  private clearPlaybackSpeechRms() {
    this.speechRmsEpoch += 1;
    this.speechRmsToken += 1;
    for (const timer of this.speechRmsTimers) window.clearTimeout(timer);
    this.speechRmsTimers.clear();
    setLiveSpeechRms(0);
  }

  /** 记录这一块的到达时刻和时长：块间隔用来定静默窗口，总量用来估合成速率。 */
  private noteChunk(seconds: number) {
    const now = performance.now();
    if (this.lastChunkAt > 0) {
      const gap = now - this.lastChunkAt;
      // 指数平滑：单块尖峰（引擎刚换句、正文还在流）不该把静默窗口一下子拉长。
      this.chunkGapMs =
        this.chunkGapMs === null ? gap : this.chunkGapMs * 0.7 + gap * 0.3;
    } else {
      this.firstChunkAt = now;
    }
    this.lastChunkAt = now;
    this.chunkCount += 1;
    this.producedSeconds += seconds;
  }

  /**
   * 装一个静默计时器：调用方只在收尾时把 PCM 送完，之后不会再有「这一轮说完了」的
   * 回调给到播放器，所以用「一段时间没有新音频」判断流已经停了。窗口按实测块间隔
   * 自适应，慢引擎不会被误判；每来一块就重新计时。
   */
  private armIdleFlush() {
    this.clearIdleFlush();
    this.idleTimer = window.setTimeout(() => {
      this.idleTimer = null;
      this.flushOnIdle();
    }, this.idleWindowMs());
  }

  private clearIdleFlush() {
    if (this.idleTimer === null) return;
    window.clearTimeout(this.idleTimer);
    this.idleTimer = null;
  }

  private flushOnIdle() {
    resetLiveSpeechRms();
    if (this.started || this.pendingSeconds <= 0) return;
    const context = this.ensure();
    // 上下文被挂起（切后台、自动播放策略）时先留着：下一块音频到了会再排一次。
    if (!context || context.state !== "running") return;
    // 静默窗口内没有新音频 = 这一轮就这么长：立刻放，短回复不陪着缓冲一起等。
    this.startBuffered(context);
  }

  /** 静默多久算「这一轮没有更多音频了」：2.5 个平均块间隔，再夹在上下限之间。 */
  private idleWindowMs() {
    const gap = this.chunkGapMs;
    if (gap === null) return idleFloorMs;
    return Math.min(idleCeilMs, Math.max(idleFloorMs, gap * 2.5 + 150));
  }

  /**
   * 一轮结束时把统计打成一行 JSON 再归零。
   * 一行结构化日志（和 [voice-capture] 一个格式）方便真机上直接截图 / 复制：
   * underruns > 0 且 estRtf < 1 就是引擎跟不上，underruns = 0 则说明这一轮是顺的。
   */
  private reportAndReset() {
    if (this.chunkCount > 0) {
      const rtf = this.estRtf;
      const summary = {
        round: this.round,
        bufferedMs: Math.round(this.targetSeconds * 1000),
        underruns: this.underrunCount,
        estRtf: rtf === null ? null : Math.round(rtf * 100) / 100,
        chunks: this.chunkCount,
        audioMs: Math.round(this.producedSeconds * 1000),
        pendingMs: Math.round(this.pendingSeconds * 1000),
      };
      console.info(`[voice-live] ${JSON.stringify(summary)}`);
    }
    this.underrunCount = 0;
    this.targetSeconds = startBufferMs / 1000;
    this.chunkCount = 0;
    this.producedSeconds = 0;
    this.firstChunkAt = 0;
    this.lastChunkAt = 0;
    this.chunkGapMs = null;
    this.pending = [];
    this.pendingSeconds = 0;
    this.started = false;
  }
}

/** 一次只念一条回复：共用同一个 AudioContext，手势里的预热才对后续回复都有效。 */
export const liveSpeechPlayer = new LiveSpeechPlayer();

/** 在用户手势（点发送）里调用：先把 AudioContext 建好并 resume，别让流式音频被拦。 */
export function primeLiveSpeechAudio() {
  liveSpeechPlayer.ensure();
}

/** 语音插件关闭时收掉 AudioContext，不要留一条静音的音频上下文。 */
export function releaseLiveSpeechAudio() {
  liveSpeechPlayer.dispose();
}

// 「正在流式朗读」的消息标记。语音条要「时长后置」：整段音频真正落库之前只显示
// 跳动的波形和「正在朗读」，落库之后才换成带时长、可拖动的语音条。写标记的一方
// （语音合成流）和读的一方（消息列表的 renderMessage）在不同的组件树里，所以用
// 一个外部 store 而不是 React state。
let liveReplyId: string | null = null;
const liveListeners = new Set<() => void>();

function notifyLive() {
  for (const listener of liveListeners) listener();
}

/** 开始流式朗读这条消息。 */
export function markLiveSpokenReply(messageId: string) {
  if (liveReplyId === messageId) return;
  liveReplyId = messageId;
  notifyLive();
}

/** 收尾 / 取消 / 音频到位：只允许当前那条清掉，免得晚到的回调擦掉新的标记。 */
export function clearLiveSpokenReply(messageId: string) {
  if (liveReplyId !== messageId) return;
  liveReplyId = null;
  notifyLive();
}

export function subscribeLiveSpokenReply(listener: () => void) {
  liveListeners.add(listener);
  return () => {
    liveListeners.delete(listener);
  };
}

export function getLiveSpokenReply() {
  return liveReplyId;
}

/** 渲染层用：当前正在流式朗读的消息 id（没有就是 null）。 */
export function useLiveSpokenReplyId(): string | null {
  return useSyncExternalStore(
    subscribeLiveSpokenReply,
    getLiveSpokenReply,
    getLiveSpokenReply,
  );
}
