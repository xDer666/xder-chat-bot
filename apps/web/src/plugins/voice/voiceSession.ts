// 麦克风会话：语音条和实时通话共用同一条采集链路。
//
// 两者的差别只有一处——谁决定关麦：
//   · 语音条：按钮按下开、松开关，整段一起送识别；
//   · 实时通话：麦克风一直开着，靠停顿（默认 1 秒）切句，切出来就送识别。
//
// 采集、连续时间轴、能量门限、丢帧统计、音频编码都不该各写一遍：
// 写两遍就会出现「语音条听得清、通话听不清」这种只在一端出现的问题。

import {
  buildCaptureConstraints,
  ContinuousAudioTimeline,
  EnergyVad,
  readCaptureMessage,
  voicePeakDb,
  voiceVadConfig,
  type VoiceMicOptions,
  type VoiceTimelineStats,
} from "./voiceCapture";

/** 谁来决定关麦。 */
export type VoiceSessionMode =
  /** 按钮：开麦到关麦之间的音频整段提交。 */
  | "push"
  /** 自动：靠停顿切句，每切出一句就提交。 */
  | "auto";

export interface VoiceSessionOptions {
  mode: VoiceSessionMode;
  mic: VoiceMicOptions;
  /** 停顿多久算一句说完（毫秒），只在 auto 模式生效。 */
  silenceMs: number;
  /** 额外的采集约束：通话要强制打开回声消除与降噪，语音条则跟随面板设置。 */
  overrides?: MediaTrackConstraints;
  /** 每一帧原始音频，用于打断判断之类的即时逻辑。 */
  onFrame?: (samples: Float32Array) => void;
  /** auto 模式切出一句时回调；提交时机仍由调用方决定，见 flushPending。 */
  onSegment?: () => void;
}

/** 一次提交需要的音频与统计。 */
export interface VoiceTake {
  samples: Float32Array;
  stats: VoiceTimelineStats;
  /** 这一段里是否确认过有人说话。 */
  voiced: boolean;
  /** 峰值电平（dBFS），用来判断是不是整段静音。 */
  peakDb: number;
}

export class VoiceSession {
  private readonly timeline = new ContinuousAudioTimeline();
  private readonly vad: EnergyVad;
  private pending: { start: number; end: number } | null = null;
  private segmentStart = 0;
  /** 判定器重置过几次之后，它报的偏移要加回这个基准才对得上时间轴。 */
  private vadBase = 0;
  /** 通话静音时不记录、也不切句：静音期间的音频不该出现在任何一次提交里。 */
  private muted = false;
  private voiced = false;
  private closed = false;

  private constructor(
    private readonly options: VoiceSessionOptions,
    private readonly stream: MediaStream,
    private readonly context: AudioContext,
    private readonly source: MediaStreamAudioSourceNode,
    private readonly node: AudioWorkletNode,
    private readonly sink: GainNode,
    /** 浏览器实际是否启用了回声消除。外放时用它判断能不能让她自己被打断。 */
    readonly echoCancellation: boolean,
  ) {
    this.vad = new EnergyVad(
      {
        onSpeechConfirmed: () => {
          this.voiced = true;
        },
        onSegmentStart: (startSample) => {
          this.segmentStart = this.vadBase + startSample;
        },
      },
      { dispatchSilenceMs: options.silenceMs },
    );
    node.port.onmessage = (event: MessageEvent<unknown>) => {
      const message = readCaptureMessage(event.data);
      if (message) this.handleFrame(message.samples, message.frame);
    };
    source.connect(node);
    node.connect(sink);
    sink.connect(context.destination);
  }

  /** 打开麦克风。中途被取消时立刻释放设备，不留下一个偷偷录音的句柄。 */
  static async open(
    options: VoiceSessionOptions,
    signal: AbortSignal,
  ): Promise<VoiceSession> {
    const stream = await navigator.mediaDevices.getUserMedia({
      audio: { ...buildCaptureConstraints(options.mic), ...options.overrides },
    });
    if (signal.aborted) {
      for (const track of stream.getTracks()) track.stop();
      throw new DOMException("已取消", "AbortError");
    }
    const context = new AudioContext({ sampleRate: 16000 });
    try {
      await context.audioWorklet.addModule("/voice-capture-worklet.js");
      await context.resume().catch(() => undefined);
      if (signal.aborted) throw new DOMException("已取消", "AbortError");
      const source = context.createMediaStreamSource(stream);
      const node = new AudioWorkletNode(context, "xder-voice-capture");
      const sink = context.createGain();
      sink.gain.value = 0;
      const enabled =
        stream.getAudioTracks()[0]?.getSettings().echoCancellation === true;
      return new VoiceSession(options, stream, context, source, node, sink, enabled);
    } catch (error) {
      for (const track of stream.getTracks()) track.stop();
      void context.close().catch(() => undefined);
      throw error;
    }
  }

  get durationSamples() {
    return this.timeline.length;
  }

  private handleFrame(samples: Float32Array, frame?: number) {
    if (this.closed || this.muted) return;
    this.options.onFrame?.(samples);
    this.timeline.push(samples, frame);
    if (this.options.mode !== "auto") return;
    // 切句靠 VAD；音频一律从连续时间轴取，段与段之间的停顿不会被挖空。
    if (this.vad.push(samples)) this.queueSegment();
  }

  private queueSegment() {
    const pending = this.pending;
    this.pending = {
      start: pending ? pending.start : this.segmentStart,
      end: this.timeline.length,
    };
    this.options.onSegment?.();
  }

  /**
   * auto 模式：把攒下的那句交出去。调用方在「她这边没在忙」时调用，
   * 避免她在说话途中被新的一句顶掉。
   */
  flushPending(): VoiceTake | null {
    const pending = this.pending;
    if (!pending) return null;
    this.pending = null;
    const take = this.collect(pending.start, pending.end);
    // 已提交的部分从时间轴裁掉，长时间通话不会无限增长。
    this.timeline.discardBefore(pending.end);
    return take;
  }

  /** push 模式：关麦时交回从开麦到现在的整段音频。 */
  takeAll(): VoiceTake {
    const take = this.collect(0, this.timeline.length);
    return take;
  }

  private collect(start: number, end: number): VoiceTake {
    // 丢帧统计要在时间轴被裁掉之前取出来，随音频一起进诊断日志。
    const stats: VoiceTimelineStats = {
      gapCount: this.timeline.gapCount,
      lostSamples: this.timeline.lostSamples,
      overflowed: this.timeline.overflowed,
    };
    const samples = this.timeline.slice(start, end);
    return {
      samples,
      stats,
      voiced: this.voiced,
      peakDb: voicePeakDb(samples),
    };
  }

  /** 这段音频够不够格送去识别（太短或整段没人说话）。 */
  usable(take: VoiceTake) {
    if (take.samples.length === 0) return false;
    return take.voiced || take.peakDb > voiceVadConfig.thresholdDb;
  }

  /** 静音开关：静音期间不记录音频，也不参与切句。 */
  setMuted(muted: boolean) {
    if (this.muted === muted) return;
    this.muted = muted;
    if (muted) this.discardPending();
  }

  /** 丢掉攒下的那句并重新开始判定切句（静音开关、重新聆听时用）。 */
  discardPending() {
    this.pending = null;
    this.vadBase = this.timeline.length;
    this.vad.reset();
  }

  /** 关麦并释放全部资源。可重复调用。 */
  close() {
    if (this.closed) return;
    this.closed = true;
    this.node.port.onmessage = null;
    for (const node of [this.node, this.source]) {
      try {
        node.disconnect();
      } catch {
        // 已经断开。
      }
    }
    for (const track of this.stream.getTracks()) track.stop();
    this.vad.reset();
    void this.context.close().catch(() => undefined);
  }
}