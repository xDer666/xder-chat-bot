export const voiceCaptureSampleRate = 16000;

export interface VoiceVadConfig {
  thresholdDb: number;
  minSpeechMs: number;
  dispatchSilenceMs: number;
  preRollMs: number;
  maxUtteranceMs: number;
}

/** Reference VAD numbers with a forgiving endpoint: a short thinking pause must not split the user's turn. */
export const voiceVadConfig: VoiceVadConfig = {
  // Quiet/near-mic speech often sits below -30 dBFS. A -38 dB gate with a
  // shorter confirmation window and a longer pre-roll catches softer starts
  // while the 1 s silence endpoint still keeps one utterance together.
  thresholdDb: -38,
  minSpeechMs: 160,
  dispatchSilenceMs: 1000,
  preRollMs: 400,
  maxUtteranceMs: 30_000,
};

export const voiceSilenceOptions = [600, 800, 1000, 1200, 1500, 2000] as const;

/** 发送前归一化的目标峰值电平：留 3 dB 余量，避免削波。 */
export const voiceNormalizeTargetPeakDb = -3;
/** 归一化最多放大的倍数（dB）：纯噪声不会被抬成爆音。 */
export const voiceNormalizeMaxBoostDb = 20;
/** 连续时间轴的容量上限，超出后丢弃最旧的音频，让长时间通话仍能继续录制。 */
export const voiceTimelineMaxMs = 5 * 60 * 1000;

/** 低于该时长的录音不送识别（一次点击误触不应变成一次识别请求）。 */
export const voiceMinSubmitMs = 120;
/** 帧与帧之间真的丢了数据时，接缝两侧各做这么多毫秒的交叉淡化，避免咔哒声。 */
export const voiceJoinFadeMs = 2;

/** AudioWorklet 送来的消息：一块 PCM + 它在音频时钟上的绝对样本序号。 */
export interface VoiceCaptureMessage {
  samples: Float32Array;
  frame?: number;
}

/**
 * 解析 AudioWorklet 的消息。同时兼容旧的裸 Float32Array 形式（老页面缓存的
 * worklet 仍然会这样发），此时拿不到样本序号，也就无法判断有没有丢帧。
 */
export function readCaptureMessage(data: unknown): VoiceCaptureMessage | null {
  if (data instanceof Float32Array) return { samples: data };
  if (data && typeof data === "object") {
    const message = data as Partial<VoiceCaptureMessage>;
    if (message.samples instanceof Float32Array)
      return {
        samples: message.samples,
        frame:
          typeof message.frame === "number" && Number.isFinite(message.frame)
            ? message.frame
            : undefined,
      };
  }
  return null;
}

export interface VoiceVadCallbacks {
  /** Fires once enough voiced audio was collected to treat the speech as a real utterance. */
  onSpeechConfirmed?: () => void;
  /**
   * Fires when a new VAD segment opens, with the absolute sample offset of its
   * first sample on the continuous timeline (pre-roll included). The timeline
   * owns the audio; the VAD only reports where a segment starts.
   */
  onSegmentStart?: (startSample: number) => void;
}

function msToSamples(ms: number) {
  return Math.round((ms / 1000) * voiceCaptureSampleRate);
}

function concatChunks(chunks: readonly Float32Array[]) {
  let total = 0;
  for (const chunk of chunks) total += chunk.length;
  const result = new Float32Array(total);
  let offset = 0;
  for (const chunk of chunks) {
    result.set(chunk, offset);
    offset += chunk.length;
  }
  return result;
}

function frameLevelDb(frame: Float32Array) {
  let sum = 0;
  for (let index = 0; index < frame.length; index += 1) {
    const value = frame[index] ?? 0;
    sum += value * value;
  }
  const rms = Math.sqrt(sum / Math.max(1, frame.length));
  return 20 * Math.log10(Math.max(rms, 1e-7));
}

/** 峰值电平（dBFS）：整段里最大的绝对值。空数组或全零返回 -Infinity。 */
export function voicePeakDb(samples: Float32Array) {
  let peak = 0;
  for (let index = 0; index < samples.length; index += 1) {
    const value = Math.abs(samples[index] ?? 0);
    if (value > peak) peak = value;
  }
  return peak > 0 ? 20 * Math.log10(peak) : Number.NEGATIVE_INFINITY;
}

export interface VoiceNormalizeOptions {
  /** 目标峰值电平，默认 -3 dBFS。 */
  targetPeakDb?: number;
  /** 增益上限（dB），默认 +20 dB。 */
  maxBoostDb?: number;
}

export interface VoiceNormalizeResult {
  /** 归一化后的音频（新数组，原音频不被修改）。 */
  audio: Float32Array;
  /** 归一化前的峰值电平（dBFS）。 */
  peakDb: number;
  /** 实际施加的增益（dB），0 表示没有改动。 */
  gainDb: number;
}

/**
 * 峰值归一化：把整段录音的峰值对齐到 -3 dBFS，让每条录音的电平不再忽大忽小。
 * 增益最多放大 20 dB，所以只有纯噪声的录音不会被抬成爆音；本来就偏热的录音
 * 会被压回 -3 dBFS，留出编码和回声消除的余量。
 */
export function normalizeVoicePeak(
  samples: Float32Array,
  options: VoiceNormalizeOptions = {},
): VoiceNormalizeResult {
  const targetPeakDb = options.targetPeakDb ?? voiceNormalizeTargetPeakDb;
  const maxBoostDb = options.maxBoostDb ?? voiceNormalizeMaxBoostDb;
  const peakDb = voicePeakDb(samples);
  if (samples.length === 0 || !Number.isFinite(peakDb)) {
    return { audio: samples, peakDb, gainDb: 0 };
  }
  const needed = 10 ** (targetPeakDb / 20) / 10 ** (peakDb / 20);
  const gain = Math.min(needed, 10 ** (maxBoostDb / 20));
  if (Math.abs(gain - 1) < 1e-4) return { audio: samples, peakDb, gainDb: 0 };
  const audio = new Float32Array(samples.length);
  for (let index = 0; index < samples.length; index += 1) {
    const value = (samples[index] ?? 0) * gain;
    audio[index] = value > 1 ? 1 : value < -1 ? -1 : value;
  }
  return { audio, peakDb, gainDb: 20 * Math.log10(gain) };
}

/**
 * Energy-gate VAD: keeps a pre-roll ring buffer, waits for minSpeechMs of voiced
 * audio, then dispatches the whole utterance after dispatchSilenceMs of quiet.
 */
export class EnergyVad {
  private ring: Float32Array[] = [];
  private ringSamples = 0;
  private candidate: Float32Array[] = [];
  private candidateSamples = 0;
  private voicedSamples = 0;
  private silenceSamples = 0;
  private inSpeech = false;
  private confirmed = false;
  /** 自 reset 起送进来的样本总数，用来给片段标注时间轴上的绝对位置。 */
  private fedSamples = 0;
  private readonly config: VoiceVadConfig;

  constructor(
    private readonly callbacks: VoiceVadCallbacks = {},
    overrides: Partial<VoiceVadConfig> = {},
  ) {
    this.config = { ...voiceVadConfig, ...overrides };
  }

  reset() {
    this.ring = [];
    this.ringSamples = 0;
    this.fedSamples = 0;
    this.resetCandidate();
  }

  private resetCandidate() {
    this.candidate = [];
    this.candidateSamples = 0;
    this.voicedSamples = 0;
    this.silenceSamples = 0;
    this.inSpeech = false;
    this.confirmed = false;
  }

  private pushRing(frame: Float32Array) {
    if (frame.length === 0) return;
    this.ring.push(frame);
    this.ringSamples += frame.length;
    const limit = msToSamples(this.config.preRollMs);
    while (this.ringSamples > limit && this.ring.length > 0) {
      const first = this.ring[0];
      if (!first) break;
      const excess = this.ringSamples - limit;
      if (first.length <= excess) {
        this.ring.shift();
        this.ringSamples -= first.length;
      } else {
        this.ring[0] = first.slice(excess);
        this.ringSamples -= excess;
      }
    }
  }

  /** Feeds one 16 kHz mono frame; returns a complete utterance (with pre-roll) when dispatched. */
  push(frame: Float32Array): Float32Array | null {
    if (frame.length === 0) return null;
    const loud = frameLevelDb(frame) > this.config.thresholdDb;

    if (!this.inSpeech && loud) {
      this.inSpeech = true;
      this.confirmed = false;
      this.voicedSamples = 0;
      this.silenceSamples = 0;
      // 片段从环形预录缓冲的第一帧开始，用绝对样本序号告诉调用方它落在
      // 连续时间轴的什么位置；音频本身由时间轴保存，不再从切段里拼接。
      this.callbacks.onSegmentStart?.(this.fedSamples - this.ringSamples);
      this.candidate = [...this.ring];
      this.candidateSamples = this.ringSamples;
    }

    this.pushRing(frame);
    this.fedSamples += frame.length;
    if (!this.inSpeech) return null;

    this.candidate.push(frame);
    this.candidateSamples += frame.length;
    if (loud) {
      this.voicedSamples += frame.length;
      this.silenceSamples = 0;
    } else {
      this.silenceSamples += frame.length;
    }

    const minSpeech = msToSamples(this.config.minSpeechMs);
    if (!this.confirmed && this.voicedSamples >= minSpeech) {
      this.confirmed = true;
      this.callbacks.onSpeechConfirmed?.();
    }

    const silenceLimit = msToSamples(this.config.dispatchSilenceMs);
    if (this.silenceSamples >= silenceLimit) {
      const utterance = this.confirmed ? concatChunks(this.candidate) : null;
      this.resetCandidate();
      return utterance;
    }

    if (this.candidateSamples >= msToSamples(this.config.maxUtteranceMs)) {
      const utterance = this.confirmed ? concatChunks(this.candidate) : null;
      this.resetCandidate();
      return utterance;
    }
    return null;
  }

  /** Ends a push-to-talk hold and returns any confirmed speech not yet dispatched. */
  flush(): Float32Array | null {
    const utterance =
      this.inSpeech && this.confirmed ? concatChunks(this.candidate) : null;
    this.resetCandidate();
    return utterance;
  }
}

/**
 * 连续录音时间轴。
 *
 * AudioWorklet 送来的每一帧都按到达顺序原样存进来：不做 VAD 切段，也不丢掉
 * 片段之间的静音，所以停止录音时直接整段编码 WAV，接缝处不再有被硬拼的地方。
 * 所有偏移都是绝对样本序号，裁掉头部之后序号也不回退，因此 VAD 报出的片段
 * 边界可以直接映射回完整音频。
 */
export class ContinuousAudioTimeline {
  private chunks: Float32Array[] = [];
  /** 写入过的绝对样本总数，不因裁剪而减少。 */
  private written = 0;
  /** 已经裁掉的头部样本数，也就是当前可读区间的起点。 */
  private dropped = 0;
  private overflow = false;
  /** 帧序号出现跳空的位置（绝对样本偏移）与缺失量：只有真的丢帧才会有。 */
  private gaps: { at: number; samples: number }[] = [];
  /** 下一帧本应出现的样本序号；没有帧序号信息时保持 null。 */
  private nextFrameIndex: number | null = null;
  private readonly maxSamples: number;

  constructor(maxSamples = msToSamples(voiceTimelineMaxMs)) {
    this.maxSamples = maxSamples;
  }

  /** 时间轴总长度（绝对样本数）。 */
  get length() {
    return this.written;
  }

  /** 第一个仍然保留的样本序号。 */
  get startOffset() {
    return this.dropped;
  }

  /** 是否因为超出容量丢过最旧的音频。 */
  get overflowed() {
    return this.overflow;
  }

  /** 帧序号跳空的次数。 */
  get gapCount() {
    return this.gaps.length;
  }

  /** 因跳空而缺失的样本总数（只在采集层真的丢帧时才不为 0）。 */
  get lostSamples() {
    let total = 0;
    for (const gap of this.gaps) total += Math.max(0, gap.samples);
    return total;
  }

  /** 追加一帧。AudioWorklet 用 transfer 交出缓冲区，主线程独占，保存引用即可。 */
  push(frame: Float32Array, frameIndex?: number) {
    if (frame.length === 0) return;
    // 用音频时钟核对连续性：正常时每帧都是紧接着的，跳空只可能是真的丢了数据。
    if (frameIndex !== undefined) {
      if (this.nextFrameIndex !== null && frameIndex !== this.nextFrameIndex) {
        this.gaps.push({ at: this.written, samples: frameIndex - this.nextFrameIndex });
      }
      this.nextFrameIndex = frameIndex + frame.length;
    }
    this.chunks.push(frame);
    this.written += frame.length;
    if (this.written - this.dropped > this.maxSamples) {
      this.overflow = true;
      this.discardBefore(this.written - this.maxSamples);
    }
  }

  /** 取 [startSample, endSample) 的连续副本，越界部分自动夹到可读范围内。 */
  slice(startSample: number, endSample: number = this.written) {
    const from = Math.max(this.dropped, Math.min(startSample, this.written));
    const to = Math.max(from, Math.min(endSample, this.written));
    const result = new Float32Array(to - from);
    let cursor = this.dropped;
    let offset = 0;
    for (const chunk of this.chunks) {
      const chunkStart = cursor;
      cursor += chunk.length;
      if (cursor <= from) continue;
      if (chunkStart >= to) break;
      const localFrom = Math.max(0, from - chunkStart);
      const localTo = Math.min(chunk.length, to - chunkStart);
      result.set(chunk.subarray(localFrom, localTo), offset);
      offset += localTo - localFrom;
    }
    this.smoothJoins(result, from);
    return result;
  }

  /**
   * 只在真的丢帧的接缝上做交叉淡化：两侧各取 voiceJoinFadeMs 压到 0 再抬起，
   * 消掉波形跳变（咔哒声）。这里不插入补零，输出仍然只由收到的帧组成。
   */
  private smoothJoins(out: Float32Array, from: number) {
    if (this.gaps.length === 0) return;
    const fade = msToSamples(voiceJoinFadeMs);
    for (const gap of this.gaps) {
      const at = gap.at - from;
      if (at <= 0 || at >= out.length) continue;
      const size = Math.max(1, Math.min(fade, at, out.length - at));
      for (let index = 0; index < size; index += 1) {
        const ramp = 0.5 - 0.5 * Math.cos((Math.PI * (index + 1)) / (size + 1));
        const tail = at - 1 - index;
        const head = at + index;
        if (tail >= 0) out[tail] = (out[tail] ?? 0) * ramp;
        if (head < out.length) out[head] = (out[head] ?? 0) * ramp;
      }
    }
  }

  /** 整段合并：从第一个仍保留的样本一直到最后一帧。 */
  merge() {
    return this.slice(this.dropped);
  }

  /** 丢弃 offset 之前的音频以释放内存；绝对序号保持不变。 */
  discardBefore(offset: number) {
    const target = Math.min(offset, this.written);
    this.gaps = this.gaps.filter((gap) => gap.at > offset);
    while (this.dropped < target) {
      const first = this.chunks[0];
      if (!first) break;
      const need = target - this.dropped;
      if (first.length <= need) {
        this.chunks.shift();
        this.dropped += first.length;
      } else {
        this.chunks[0] = first.slice(need);
        this.dropped += need;
      }
    }
  }

  reset() {
    this.chunks = [];
    this.written = 0;
    this.dropped = 0;
    this.overflow = false;
    this.gaps = [];
    this.nextFrameIndex = null;
  }
}

/** Wraps mono float samples as a 16-bit PCM WAV file at the given sample rate. */
export function encodeWavMono(
  samples: Float32Array,
  sampleRate: number,
): ArrayBuffer {
  const buffer = new ArrayBuffer(44 + samples.length * 2);
  const view = new DataView(buffer);
  const writeText = (offset: number, text: string) => {
    for (let index = 0; index < text.length; index += 1) {
      view.setUint8(offset + index, text.charCodeAt(index));
    }
  };
  writeText(0, "RIFF");
  view.setUint32(4, 36 + samples.length * 2, true);
  writeText(8, "WAVE");
  writeText(12, "fmt ");
  view.setUint32(16, 16, true);
  view.setUint16(20, 1, true);
  view.setUint16(22, 1, true);
  view.setUint32(24, sampleRate, true);
  view.setUint32(28, sampleRate * 2, true);
  view.setUint16(32, 2, true);
  view.setUint16(34, 16, true);
  writeText(36, "data");
  view.setUint32(40, samples.length * 2, true);
  for (let index = 0; index < samples.length; index += 1) {
    const value = Math.max(-1, Math.min(1, samples[index] ?? 0));
    view.setInt16(
      44 + index * 2,
      value < 0 ? Math.round(value * 32768) : Math.round(value * 32767),
      true,
    );
  }
  return buffer;
}

/** Wraps mono float samples as a 16 kHz / 16-bit PCM WAV file. */
export function encodeWav16kMono(samples: Float32Array): ArrayBuffer {
  return encodeWavMono(samples, voiceCaptureSampleRate);
}
