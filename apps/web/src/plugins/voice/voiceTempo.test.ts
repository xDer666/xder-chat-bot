import { describe, expect, it } from "vitest";
import { WsolaTimeStretcher, voiceSpeedOptions } from "./voiceTempo";

function stretch(
  samples: Float32Array,
  sampleRate: number,
  speed: number,
  chunks: readonly number[],
) {
  const stretcher = new WsolaTimeStretcher(speed, sampleRate);
  const parts: Float32Array[] = [];
  let offset = 0;
  let chunkIndex = 0;
  let total = 0;
  while (offset < samples.length) {
    const chunkSize = chunks[chunkIndex % chunks.length] ?? samples.length;
    chunkIndex += 1;
    const output = stretcher.push(
      samples.slice(offset, Math.min(samples.length, offset + chunkSize)),
    );
    if (output.length > 0) {
      parts.push(output);
      total += output.length;
    }
    offset += chunkSize;
  }
  const tail = stretcher.flush();
  if (tail.length > 0) {
    parts.push(tail);
    total += tail.length;
  }
  const result = new Float32Array(total);
  let cursor = 0;
  for (const part of parts) {
    result.set(part, cursor);
    cursor += part.length;
  }
  return result;
}

function frequency(samples: Float32Array, sampleRate: number) {
  const start = Math.round(sampleRate * 0.25);
  const end = samples.length - start;
  let crossings = 0;
  for (let index = start + 1; index < end; index += 1) {
    if ((samples[index - 1] ?? 0) < 0 !== (samples[index] ?? 0) < 0)
      crossings += 1;
  }
  return crossings / 2 / ((end - start) / sampleRate);
}

describe("WsolaTimeStretcher", () => {
  it("scales duration at every offered speed and keeps a 220 Hz pitch", () => {
    const sampleRate = 24000;
    const input = Float32Array.from(
      { length: sampleRate * 2 },
      (_, index) => 0.25 * Math.sin((2 * Math.PI * 220 * index) / sampleRate),
    );
    for (const speed of voiceSpeedOptions) {
      const output = stretch(
        input,
        sampleRate,
        speed,
        [1, 17, 313, 8192, 2048],
      );
      expect(output.length).toBe(Math.round(input.length / speed));
      expect(Math.abs(frequency(output, sampleRate) - 220)).toBeLessThan(2);
      let peak = 0;
      for (const sample of output) {
        expect(Number.isFinite(sample)).toBe(true);
        peak = Math.max(peak, Math.abs(sample));
      }
      expect(peak).toBeGreaterThan(0.15);
      expect(peak).toBeLessThan(0.4);
    }
  });

  it("emits audio before the utterance is flushed", () => {
    const sampleRate = 24000;
    const stretcher = new WsolaTimeStretcher(1.2, sampleRate);
    const chunkSize = Math.round(sampleRate * 0.15);
    let produced = 0;
    for (let chunk = 0; chunk < 6; chunk += 1) {
      produced += stretcher.push(new Float32Array(chunkSize)).length;
    }
    expect(produced).toBeGreaterThan(0);
    expect(produced + stretcher.flush().length).toBe(
      Math.round((chunkSize * 6) / 1.2),
    );
  });
});
