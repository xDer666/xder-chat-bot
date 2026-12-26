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

/** 精确零值段的统计下限：短于它（例如孤零零一个 0 样本）不算一个空洞。 */
export const voiceZeroMinMs = 1;
/** 编码前把开头/结尾的连续精确零值各裁到最多这么多毫秒。 */
export const voiceEdgeTrimMaxMs = 200;
/** 长度达到这么多毫秒的精确零值段按「被掐掉的帧」处理，用抖动填充兜底。 */
export const voiceHoleFillMinMs = 8;
/** 兜底填充的抖动峰值电平（dBFS）：听感上是静音，但远高于 16 bit 的最低位 -90 dBFS。 */
export const voiceHoleFillLevelDb = -60;

/**
 * 浏览器采集开关。
 *
 * 默认全部关闭。WebRTC APM 的降噪（noiseSuppression）会把判定为噪声的 10 ms
 * 音频帧直接置成数字零：实测 16 kHz 录音里留下 9.4 / 19.0 / 29.2 ms 的空洞，
 * 语音中间被挖出一段段硬静音，听起来就是一卡一卡，识别也被切成碎片；回声消除
 * 同样会改写波形。SenseVoice 对底噪本来就鲁棒，裸音频反而更利于识别。只有用
 * 外放（而不是耳机）时才值得打开回声消除，避免 TTS 回灌进麦克风。
 */
export interface VoiceMicOptions {
  noiseSuppression: boolean;
  echoCancellation: boolean;
}

export const defaultVoiceMicOptions: VoiceMicOptions = {
  noiseSuppression: false,
  echoCancellation: false,
};

/** 从 voice 插件配置里读采集开关；读不到（老配置、插件没装）就按默认全关。 */
export function readVoiceMicOptions(
  config: Record<string, unknown> | undefined,
): VoiceMicOptions {
  if (!config) return defaultVoiceMicOptions;
  return {
    noiseSuppression: config.micNoiseSuppression === true,
    echoCancellation: config.micEchoCancellation === true,
  };
}

/** getUserMedia 的 audio 约束：autoGainControl 恒关（电平由我们自己做峰值归一化）。 */
export function buildCaptureConstraints(
  options: VoiceMicOptions,
  sampleRate: number = voiceCaptureSampleRate,
): MediaTrackConstraints {
  return {
    channelCount: 1,
    sampleRate,
    echoCancellation: options.echoCancellation,
    noiseSuppression: options.noiseSuppression,
    autoGainControl: false,
  };
}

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

function round1(value: number) {
  return Math.round(value * 10) / 10;
}

/** 固定种子的伪随机（mulberry32）：兜底抖动可复现，离线验证能断言同一结果。 */
function mulberry32(seed: number) {
  let state = seed >>> 0;
  return () => {
    state = (state + 0x6d2b79f5) >>> 0;
    let value = state;
    value = Math.imul(value ^ (value >>> 15), value | 1);
    value ^= value + Math.imul(value ^ (value >>> 7), value | 61);
    return ((value ^ (value >>> 14)) >>> 0) / 4294967296;
  };
}

/** 一段「精确等于 0」的连续样本。 */
export interface VoiceZeroRun {
  /** 段起点（样本序号，含）。 */
  start: number;
  /** 段长度（样本数）。 */
  length: number;
}

/**
 * 找出所有连续精确零值段（长度至少 minMs）。
 *
 * 判定用的是「样本值严格等于 0」：真实底噪几乎不可能连续几十个样本都是精确
 * 0.0，所以这类段基本只有两个来源——WebRTC APM 把判定为噪声的整帧置零，或者
 * 采集链路本身没有数据（静音轨道）。这两种都该被看见。
 */
export function findZeroRuns(
  samples: Float32Array,
  sampleRate: number = voiceCaptureSampleRate,
  minMs: number = voiceZeroMinMs,
): VoiceZeroRun[] {
  const minSamples = Math.max(1, Math.round((minMs / 1000) * sampleRate));
  const runs: VoiceZeroRun[] = [];
  let start = -1;
  for (let index = 0; index < samples.length; index += 1) {
    if (samples[index] === 0) {
      if (start < 0) start = index;
      continue;
    }
    if (start >= 0) {
      if (index - start >= minSamples) runs.push({ start, length: index - start });
      start = -1;
    }
  }
  if (start >= 0 && samples.length - start >= minSamples)
    runs.push({ start, length: samples.length - start });
  return runs;
}

/** 零值段的汇总数字：个数、最长一段、合计时长，以及达到兜底阈值的「空洞」。 */
export interface VoiceZeroReport {
  runs: number;
  longestMs: number;
  totalMs: number;
  /** 长度 ≥ holeMinMs 的段数：这些就是被掐掉的帧。 */
  holeRuns: number;
  holeMs: number;
}

export function summarizeZeroRuns(
  runs: readonly VoiceZeroRun[],
  sampleRate: number = voiceCaptureSampleRate,
  holeMinMs: number = voiceHoleFillMinMs,
): VoiceZeroReport {
  const holeMinSamples = Math.max(1, Math.round((holeMinMs / 1000) * sampleRate));
  let longest = 0;
  let total = 0;
  let holeRuns = 0;
  let holeSamples = 0;
  for (const run of runs) {
    longest = Math.max(longest, run.length);
    total += run.length;
    if (run.length >= holeMinSamples) {
      holeRuns += 1;
      holeSamples += run.length;
    }
  }
  return {
    runs: runs.length,
    longestMs: (longest / sampleRate) * 1000,
    totalMs: (total / sampleRate) * 1000,
    holeRuns,
    holeMs: (holeSamples / sampleRate) * 1000,
  };
}

export interface VoiceEdgeTrim {
  /** 裁剪后的音频（原数组的视图，没有复制）。 */
  audio: Float32Array;
  /** 开头裁掉的时长（毫秒）。 */
  headMs: number;
  /** 结尾裁掉的时长（毫秒）。 */
  tailMs: number;
}

/**
 * 把开头/结尾的连续精确零值各裁到最多 maxEdgeMs。
 *
 * 开麦瞬间有几帧是明确的数字零（预热），原来会原样留在 WAV 最前面；这里把它
 * 裁到 200 ms，留一点预卷让句首不被切掉。只动「绝对零值」，遇到第一个非零样本
 * 就停，所以真实底噪一个样本都不碰。整段都是零、或者裁完剩不到送识别的最短
 * 时长时，原样返回，把判断交给上层。
 */
export function trimSilentEdges(
  samples: Float32Array,
  sampleRate: number = voiceCaptureSampleRate,
  maxEdgeMs: number = voiceEdgeTrimMaxMs,
): VoiceEdgeTrim {
  const keep = Math.max(0, Math.round((maxEdgeMs / 1000) * sampleRate));
  let head = 0;
  while (head < samples.length && samples[head] === 0) head += 1;
  // 整段都是零：没有可保留的内容，原样交出去（上层按「没人说话」处理）。
  if (head >= samples.length) return { audio: samples, headMs: 0, tailMs: 0 };
  let tail = samples.length - 1;
  while (tail > head && samples[tail] === 0) tail -= 1;
  const headTrim = Math.max(0, head - keep);
  const tailTrim = Math.max(0, samples.length - 1 - tail - keep);
  if (headTrim === 0 && tailTrim === 0)
    return { audio: samples, headMs: 0, tailMs: 0 };
  const minKeep = Math.min(
    Math.round((voiceMinSubmitMs / 1000) * sampleRate),
    samples.length,
  );
  if (samples.length - headTrim - tailTrim < minKeep)
    return { audio: samples, headMs: 0, tailMs: 0 };
  return {
    audio: samples.subarray(headTrim, samples.length - tailTrim),
    headMs: (headTrim / sampleRate) * 1000,
    tailMs: (tailTrim / sampleRate) * 1000,
  };
}

export interface VoiceHoleFill {
  /** 填充后的音频；真的填过东西时是一份新数组，否则就是传进来的同一份。 */
  audio: Float32Array;
  filledRuns: number;
  filledMs: number;
  /** 抖动峰值（线性幅度）。 */
  amplitude: number;
}

/**
 * 兜底：把长度 ≥ minMs 的精确零值段填成 -60 dBFS 的随机抖动。
 *
 * 只用来兜住「某些浏览器仍然掐帧」的情况，不替代关闭降噪。注意它会掩盖问题：
 * 填过之后波形里就看不出原来是硬零了，所以调用方必须把填充前的 zeroRuns /
 * holeRuns 一起记进诊断，才能分清是「降噪又被打开」还是「确实丢了帧」。
 */
export function fillSilenceHoles(
  samples: Float32Array,
  sampleRate: number = voiceCaptureSampleRate,
  options: { minMs?: number; levelDb?: number; seed?: number } = {},
): VoiceHoleFill {
  const minMs = options.minMs ?? voiceHoleFillMinMs;
  const levelDb = options.levelDb ?? voiceHoleFillLevelDb;
  const runs = findZeroRuns(samples, sampleRate, minMs);
  if (runs.length === 0)
    return { audio: samples, filledRuns: 0, filledMs: 0, amplitude: 0 };
  const amplitude = 10 ** (levelDb / 20);
  const random = mulberry32(options.seed ?? 0x9e3779b9);
  // 复制一份再写：采集时间轴里的原始数据不能被改动。
  const audio = new Float32Array(samples);
  let filledSamples = 0;
  for (const run of runs) {
    for (let index = run.start; index < run.start + run.length; index += 1) {
      audio[index] = amplitude * (random() * 2 - 1);
    }
    filledSamples += run.length;
  }
  return {
    audio,
    filledRuns: runs.length,
    filledMs: (filledSamples / sampleRate) * 1000,
    amplitude,
  };
}

/** 采集时间轴的健康度：只有真的丢帧或撑爆容量时才不是零。 */
export interface VoiceTimelineStats {
  /** 帧序号跳空次数（真实丢帧）。 */
  gapCount?: number;
  /** 因跳空缺失的样本数。 */
  lostSamples?: number;
  /** 是否因超长丢弃过最旧音频。 */
  overflowed?: boolean;
}

/** 一次录音的采集健康度：既写进 console 日志，也展示在 voice 插件面板里。 */
export interface VoiceCaptureDiagnostics {
  /** 记录时间（ISO 8601）。 */
  at: string;
  /** 录音总时长（毫秒，裁剪前）。 */
  durationMs: number;
  sampleRate: number;
  /** 本次采集用的浏览器降噪开关。 */
  noiseSuppression: boolean;
  /** 本次采集用的浏览器回声消除开关。 */
  echoCancellation: boolean;
  /** 精确零值段数量（≥1 ms）。 */
  zeroRuns: number;
  /** 最长一段零值的时长。 */
  longestZeroMs: number;
  /** 零值合计时长。 */
  zeroTotalMs: number;
  /** 长度 ≥8 ms 的零值段数量：被掐掉的整帧。 */
  holeRuns: number;
  /** 长度 ≥8 ms 零值段的合计时长。 */
  holeMs: number;
  /** 时间轴帧序号跳空次数（真实丢帧）。 */
  gapCount: number;
  /** 真实丢帧缺失的样本数。 */
  lostSamples: number;
  /** 时间轴是否因超长丢过最旧音频。 */
  timelineOverflow: boolean;
  /** 开头裁掉的零值时长。 */
  trimmedHeadMs: number;
  /** 结尾裁掉的零值时长。 */
  trimmedTailMs: number;
  /** 兜底填充的零值段数量。 */
  filledRuns: number;
  /** 兜底填充的合计时长。 */
  filledMs: number;
  /** 处理完仍然 ≥8 ms 的零值段数量：正常应为 0。 */
  residualHoleRuns: number;
}

export interface VoiceCapturePrepOptions {
  sampleRate?: number;
  /** 本次采集的浏览器开关，只用于诊断。 */
  mic?: VoiceMicOptions;
  /** 时间轴的丢帧统计。 */
  timeline?: VoiceTimelineStats;
  /** 头尾零值最多保留多久，默认 200 ms。 */
  trimEdgeMs?: number;
  /** 多长的零值段要填充，默认 8 ms。 */
  fillHoleMinMs?: number;
  /** 抖动峰值电平，默认 -60 dBFS。 */
  fillLevelDb?: number;
  /** 抖动随机种子，默认固定值（可复现）。 */
  seed?: number;
  /** 设为 false 只裁剪、不填充（用来对比实验）。 */
  fillHoles?: boolean;
}

export interface VoiceCapturePrep {
  /** 处理并归一化后的音频。 */
  audio: Float32Array;
  /** 直接可以送去识别 / 存成语音条的 WAV。 */
  wav: ArrayBuffer;
  diagnostics: VoiceCaptureDiagnostics;
}

/**
 * 编码 WAV 前的统一处理：先量诊断，再裁头尾零值、填中间空洞，最后沿用原来的
 * 峰值归一化。
 *
 * 顺序很重要：诊断必须量在裁剪和填充之前，否则「有多少零值、多长」这些能说明
 * 问题的数字就被自己抹掉了。
 */
export function prepareCaptureAudio(
  samples: Float32Array,
  options: VoiceCapturePrepOptions = {},
): VoiceCapturePrep {
  const sampleRate = options.sampleRate ?? voiceCaptureSampleRate;
  const mic = options.mic ?? defaultVoiceMicOptions;
  const raw = summarizeZeroRuns(findZeroRuns(samples, sampleRate), sampleRate);
  const trimmed = trimSilentEdges(
    samples,
    sampleRate,
    options.trimEdgeMs ?? voiceEdgeTrimMaxMs,
  );
  const filled =
    options.fillHoles === false
      ? { audio: trimmed.audio, filledRuns: 0, filledMs: 0, amplitude: 0 }
      : fillSilenceHoles(trimmed.audio, sampleRate, {
          minMs: options.fillHoleMinMs ?? voiceHoleFillMinMs,
          levelDb: options.fillLevelDb ?? voiceHoleFillLevelDb,
          seed: options.seed,
        });
  // 归一化保持原样：识别和存下来的语音条用同一份音频。
  const audio = normalizeVoicePeak(filled.audio).audio;
  const diagnostics: VoiceCaptureDiagnostics = {
    at: new Date().toISOString(),
    durationMs: round1((samples.length / sampleRate) * 1000),
    sampleRate,
    noiseSuppression: mic.noiseSuppression,
    echoCancellation: mic.echoCancellation,
    zeroRuns: raw.runs,
    longestZeroMs: round1(raw.longestMs),
    zeroTotalMs: round1(raw.totalMs),
    holeRuns: raw.holeRuns,
    holeMs: round1(raw.holeMs),
    gapCount: options.timeline?.gapCount ?? 0,
    lostSamples: options.timeline?.lostSamples ?? 0,
    timelineOverflow: options.timeline?.overflowed ?? false,
    trimmedHeadMs: round1(trimmed.headMs),
    trimmedTailMs: round1(trimmed.tailMs),
    filledRuns: filled.filledRuns,
    filledMs: round1(filled.filledMs),
    residualHoleRuns: findZeroRuns(audio, sampleRate, voiceHoleFillMinMs).length,
  };
  return { audio, wav: encodeWavMono(audio, sampleRate), diagnostics };
}

/** 最近一次录音诊断存在这里的浏览器本地存储里，voice 插件面板读它来展示。 */
export const voiceCaptureDiagnosticsKey = "xder-voice-capture-diagnostics";
/** 面板监听这个事件，录音结束后不用刷新就能看到新数字。 */
export const voiceCaptureDiagnosticsEvent = "xder-voice-capture-diagnostics";

/**
 * 记录一次录音的采集健康度：写本地存储 + 打印一行结构化日志 + 广播事件。
 * 日志特意用一行 JSON，用户截图或复制这一行就能看出是被掐帧还是真丢帧。
 */
export function publishCaptureDiagnostics(diagnostics: VoiceCaptureDiagnostics) {
  const line = JSON.stringify(diagnostics);
  try {
    window.localStorage.setItem(voiceCaptureDiagnosticsKey, line);
  } catch {
    // 隐私模式或配额用尽写不进去：诊断只是辅助信息，不能因此打断录音。
  }
  console.info(`[voice-capture] ${line}`);
  window.dispatchEvent(
    new CustomEvent<VoiceCaptureDiagnostics>(voiceCaptureDiagnosticsEvent, {
      detail: diagnostics,
    }),
  );
}

/** 读回最近一次录音诊断；没有记录或内容损坏时返回 null。 */
export function readLastCaptureDiagnostics(): VoiceCaptureDiagnostics | null {
  try {
    const raw = window.localStorage.getItem(voiceCaptureDiagnosticsKey);
    if (!raw) return null;
    const parsed: unknown = JSON.parse(raw);
    if (!parsed || typeof parsed !== "object") return null;
    const candidate = parsed as Partial<VoiceCaptureDiagnostics>;
    // 旧版本或手工改坏的记录不该让面板显示一串 undefined。
    const numbers: (keyof VoiceCaptureDiagnostics)[] = [
      "durationMs",
      "zeroRuns",
      "longestZeroMs",
      "zeroTotalMs",
      "holeRuns",
      "holeMs",
      "gapCount",
      "lostSamples",
      "trimmedHeadMs",
      "trimmedTailMs",
      "filledRuns",
      "filledMs",
      "residualHoleRuns",
    ];
    for (const key of numbers) {
      if (typeof candidate[key] !== "number") return null;
    }
    if (typeof candidate.at !== "string") return null;
    return candidate as VoiceCaptureDiagnostics;
  } catch {
    return null;
  }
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
