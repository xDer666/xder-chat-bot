/**
 * Pitch-preserving playback-speed control for the local voice call.
 *
 * Breeze-TTS has no native speed parameter (its OpenAI-compatible `speed` field
 * is ignored). Changing AudioBufferSourceNode.playbackRate would also raise or
 * lower the pitch of the cloned voice. Instead this implements WSOLA (waveform
 * similarity overlap-add): analysis frames are taken at a stretched hop and
 * aligned to the previous frame with normalized cross-correlation before being
 * overlap-added at a fixed synthesis hop. Pitch and timbre stay the same.
 */
export const voiceSpeedOptions = [0.8, 0.9, 1, 1.1, 1.2, 1.3] as const;
export type VoiceSpeed = (typeof voiceSpeedOptions)[number];
export const defaultVoiceSpeed: VoiceSpeed = 1;

export function isVoiceSpeed(value: number): value is VoiceSpeed {
  return voiceSpeedOptions.some((option) => option === value);
}

const FRAME_MS = 40;
const SEARCH_MS = 12;
const FADE_OUT_MS = 6;
const ENERGY_FLOOR = 1e-10;

export class WsolaTimeStretcher {
  private readonly speed: number;
  private readonly frameSize: number;
  private readonly hop: number;
  private readonly search: number;
  private readonly fadeOut: number;
  private readonly window: Float32Array;
  private readonly target: Float32Array;
  private input = new Float32Array(0);
  private inputLength = 0;
  private accumulator = new Float32Array(0);
  private frameIndex = 0;
  private emitted = 0;
  private previousStart = -1;
  private targetLength = 0;
  private finished = false;

  constructor(speed: number, sampleRate: number) {
    if (
      !Number.isFinite(speed) ||
      speed <= 0 ||
      !Number.isFinite(sampleRate) ||
      sampleRate <= 0
    )
      throw new Error("Invalid time-stretch configuration");
    this.speed = speed;
    this.frameSize = Math.max(64, Math.round((sampleRate * FRAME_MS) / 1000));
    this.hop = Math.floor(this.frameSize / 2);
    this.search = Math.max(1, Math.round((sampleRate * SEARCH_MS) / 1000));
    this.fadeOut = Math.max(1, Math.round((sampleRate * FADE_OUT_MS) / 1000));
    this.window = new Float32Array(this.frameSize);
    for (let index = 0; index < this.frameSize; index += 1) {
      this.window[index] =
        0.5 - 0.5 * Math.cos((2 * Math.PI * index) / this.frameSize);
    }
    this.target = new Float32Array(this.hop);
  }

  /** Feed arbitrary PCM chunk sizes; returns stretched samples ready to schedule. */
  push(samples: Float32Array): Float32Array {
    if (this.finished) throw new Error("Time stretcher is already flushed");
    if (samples.length === 0) return new Float32Array(0);
    this.appendInput(samples);
    this.process(false);
    return this.drain(false);
  }

  /** Finish the utterance, return the remaining samples (faded to avoid a tail click). */
  flush(): Float32Array {
    if (this.finished) return new Float32Array(0);
    this.finished = true;
    this.targetLength = Math.round(this.inputLength / this.speed);
    if (this.targetLength <= 0) return new Float32Array(0);
    this.process(true);
    const tail = this.drain(true);
    const fade = Math.min(this.fadeOut, tail.length);
    for (let index = 0; index < fade; index += 1) {
      const position = tail.length - fade + index;
      tail[position] = (tail[position] ?? 0) * (1 - index / fade);
    }
    return tail;
  }

  private appendInput(samples: Float32Array) {
    const needed = this.inputLength + samples.length;
    if (needed > this.input.length) {
      const next = new Float32Array(
        Math.max(needed, Math.ceil(this.input.length * 1.5), 4096),
      );
      next.set(this.input.subarray(0, this.inputLength));
      this.input = next;
    }
    this.input.set(samples, this.inputLength);
    this.inputLength = needed;
  }

  private ensureAccumulator(needed: number) {
    if (needed <= this.accumulator.length) return;
    const next = new Float32Array(
      Math.max(needed, Math.ceil(this.accumulator.length * 1.5), 4096),
    );
    next.set(this.accumulator);
    this.accumulator = next;
  }

  private process(flushed: boolean) {
    for (;;) {
      const frame = this.frameIndex;
      const outputStart = frame * this.hop;
      if (flushed) {
        if (outputStart >= this.targetLength) break;
      }
      const ideal = Math.round(outputStart * this.speed);
      if (!flushed && ideal + this.search + this.frameSize > this.inputLength)
        break;
      const low = Math.max(0, ideal - this.search);
      const high = flushed
        ? Math.min(ideal + this.search, this.inputLength)
        : ideal + this.search;
      const start =
        this.previousStart < 0
          ? Math.min(Math.max(ideal, low), high)
          : this.findBestStart(ideal, low, high);
      this.addFrame(outputStart, start);
      this.previousStart = start;
      this.frameIndex = frame + 1;
    }
  }

  private findBestStart(ideal: number, low: number, high: number) {
    const nearest = Math.min(Math.max(ideal, low), high);
    if (high <= low || this.previousStart < 0) return nearest;
    const targetStart = this.previousStart + this.hop;
    let targetEnergy = 0;
    for (let index = 0; index < this.hop; index += 1) {
      const position = targetStart + index;
      const value =
        position >= 0 && position < this.inputLength
          ? (this.input[position] ?? 0)
          : 0;
      this.target[index] = value;
      targetEnergy += value * value;
    }
    if (targetEnergy <= ENERGY_FLOOR) return nearest;

    let bestStart = nearest;
    let bestScore = Number.NEGATIVE_INFINITY;
    const consider = (start: number) => {
      let dot = 0;
      let candidateEnergy = 0;
      for (let index = 0; index < this.hop; index += 1) {
        const position = start + index;
        const value =
          position >= 0 && position < this.inputLength
            ? (this.input[position] ?? 0)
            : 0;
        const reference = this.target[index] ?? 0;
        dot += value * reference;
        candidateEnergy += value * value;
      }
      const denominator = Math.sqrt(candidateEnergy * targetEnergy);
      const correlation = denominator > 1e-12 ? dot / denominator : -1;
      const distancePenalty =
        (Math.abs(start - ideal) / Math.max(1, this.search)) * 0.0005;
      const score = correlation - distancePenalty;
      if (score > bestScore) {
        bestScore = score;
        bestStart = start;
      }
    };

    // Coarse search (2-sample steps), then refine around the best candidate.
    for (let start = low; start <= high; start += 2) consider(start);
    if ((high - low) % 2 !== 0) consider(high);
    const coarseBest = bestStart;
    bestScore = Number.NEGATIVE_INFINITY;
    const refineLow = Math.max(low, coarseBest - 2);
    const refineHigh = Math.min(high, coarseBest + 2);
    for (let start = refineLow; start <= refineHigh; start += 1)
      consider(start);
    return bestStart;
  }

  private addFrame(outputStart: number, inputStart: number) {
    this.ensureAccumulator(outputStart + this.frameSize);
    for (let index = 0; index < this.frameSize; index += 1) {
      const position = inputStart + index;
      if (position >= this.inputLength) break;
      const sample = this.input[position] ?? 0;
      const windowValue = this.window[index] ?? 0;
      const destination = outputStart + index;
      this.accumulator[destination] =
        (this.accumulator[destination] ?? 0) + sample * windowValue;
    }
  }

  private drain(flushed: boolean) {
    const finalized = flushed ? this.targetLength : this.frameIndex * this.hop;
    const end = Math.min(finalized, this.accumulator.length);
    if (end <= this.emitted) return new Float32Array(0);
    const output = this.accumulator.slice(this.emitted, end);
    this.emitted = end;
    return output;
  }
}
