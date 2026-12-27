import type { Live2DInternalModelLike } from "./types.js";

/** 角色生命感的脱敏状态；业务文本和会话信息不进入舞台。 */
export type CharacterState =
  | "idle"
  | "listening"
  | "thinking"
  | "speaking"
  | "happy"
  | "shy"
  | "confused"
  | "low"
  | "interrupted"
  | "recovering";

type Axis = "mouth" | "brow" | "roll" | "body" | "breath";

interface Channel {
  readonly index: number;
  readonly axis: Axis;
  readonly scale: number;
  value: number;
  target: number;
}

interface Pose {
  mouth: number;
  brow: number;
  roll: number;
  body: number;
  breath: number;
}

const ZERO_POSE: Pose = { mouth: 0, brow: 0, roll: 0, body: 0, breath: 0 };

// Do not use AngleX/AngleY/BodyAngleX here: gaze.ts owns those channels.
const CHANNEL_IDS: readonly (readonly [string, Axis, number])[] = [
  ["ParamMouthOpenY", "mouth", 1],
  ["ParamMouthForm", "mouth", 0.22],
  ["ParamBrowLY", "brow", 0.18],
  ["ParamBrowRY", "brow", 0.18],
  ["ParamAngleZ", "roll", 2.2],
  ["ParamBodyAngleZ", "body", 1.4],
  ["ParamBreath", "breath", 0.24],
];

const POSES: Record<CharacterState, Pose> = {
  idle: { mouth: 0, brow: 0, roll: 0, body: 0, breath: 0.55 },
  listening: { mouth: 0, brow: 0.07, roll: 0.35, body: 0.2, breath: 0.7 },
  thinking: { mouth: -0.02, brow: -0.08, roll: -0.8, body: -0.15, breath: 0.65 },
  speaking: { mouth: 0, brow: 0.02, roll: 0, body: 0, breath: 0.75 },
  happy: { mouth: 0.22, brow: 0.1, roll: 0.7, body: 0.35, breath: 0.9 },
  shy: { mouth: 0.06, brow: -0.06, roll: -0.9, body: 0.15, breath: 0.65 },
  confused: { mouth: 0.02, brow: 0.12, roll: 1.1, body: -0.2, breath: 0.62 },
  low: { mouth: -0.08, brow: -0.14, roll: -0.55, body: -0.4, breath: 0.4 },
  interrupted: { mouth: 0, brow: 0.14, roll: 1.35, body: 0, breath: 0.5 },
  recovering: { mouth: 0.02, brow: 0.04, roll: 0.35, body: 0.1, breath: 0.7 },
};

export interface CharacterLifeDriver {
  setState(state: CharacterState): void;
  setLipSync(level: number, talking?: boolean): void;
  step(deltaMs: number): void;
  dispose(): void;
}

function finite(value: number, fallback = 0): number {
  return Number.isFinite(value) ? value : fallback;
}

function blend(current: number, target: number, deltaMs: number, responseMs: number): number {
  const amount = 1 - Math.exp(-Math.max(0, deltaMs) / responseMs);
  return current + (target - current) * amount;
}

/** Attach an additive pose layer without taking over the model update loop. */
export function attachCharacterLife(
  model: Live2DInternalModelLike | undefined,
  onError: (error: unknown) => void,
): CharacterLifeDriver | null {
  const core = model?.coreModel;
  if (
    typeof model?.on !== "function" || typeof model.off !== "function" ||
    typeof core?.getParameterCount !== "function" ||
    typeof core.getParameterIndex !== "function" ||
    typeof core.addParameterValueByIndex !== "function"
  ) return null;

  const count = core.getParameterCount();
  const channels: Channel[] = [];
  const seen = new Set<number>();
  for (const [id, axis, scale] of CHANNEL_IDS) {
    const index = core.getParameterIndex(id);
    if (index < 0 || index >= count || seen.has(index)) continue;
    seen.add(index);
    channels.push({ index, axis, scale, value: 0, target: 0 });
  }
  if (!channels.length) return null;

  let state: CharacterState = "idle";
  let lipSync = 0;
  let talking = false;
  let disabled = false;
  let elapsed = 0;
  const apply = () => {
    if (disabled) return;
    try {
      for (const channel of channels) {
        core.addParameterValueByIndex(channel.index, channel.scale * channel.value);
      }
    } catch (error) {
      disabled = true;
      try { model.off?.("beforeModelUpdate", apply); } catch { /* optional hook */ }
      onError(error);
    }
  };
  model.on("beforeModelUpdate", apply);

  return {
    setState(next) {
      state = next;
    },
    setLipSync(level, isTalking = level > 0.01) {
      lipSync = Math.min(1, Math.max(0, finite(level)));
      talking = Boolean(isTalking);
    },
    step(deltaMs) {
      if (disabled) return;
      const dt = Math.max(0, finite(deltaMs));
      elapsed += dt;
      const base = POSES[state] ?? ZERO_POSE;
      const fallbackMouth = talking && lipSync <= 0.01
        ? 0.12 + (Math.sin(elapsed / 105) + 1) * 0.09
        : lipSync * 0.72;
      const targets: Pose = {
        mouth: base.mouth + fallbackMouth,
        brow: base.brow,
        roll: base.roll,
        body: base.body,
        breath: base.breath + Math.sin(elapsed / 850) * 0.08,
      };
      for (const channel of channels) {
        channel.target = targets[channel.axis];
        channel.value = blend(channel.value, channel.target, dt, channel.axis === "mouth" ? 85 : 220);
      }
    },
    dispose() {
      disabled = true;
      try { model.off?.("beforeModelUpdate", apply); } catch { /* already detached */ }
    },
  };
}
