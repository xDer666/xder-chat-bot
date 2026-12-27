import type { Live2DInternalModelLike } from "./types.js";

// Cubism 标准参数、目标轴、最大增量（眼球为比例，转角为度）、跟随时间常数（毫秒）。
const CHANNELS = [
  ["ParamEyeBallX", "x", 0.65, 65],
  ["ParamEyeBallY", "y", 0.5, 65],
  ["ParamAngleX", "x", 9, 175],
  ["ParamAngleY", "y", 6, 175],
  ["ParamBodyAngleX", "x", 2, 280],
] as const;

export interface GazeDriver {
  aim(x: number, y: number): void;
  /** 返回 false 表示已回正，可以停止驱动。 */
  step(deltaMs: number): boolean;
  dispose(): void;
}

export function attachGaze(
  model: Live2DInternalModelLike | undefined,
  onError: (error: unknown) => void,
): GazeDriver | null {
  const core = model?.coreModel;
  if (
    typeof model?.on !== "function" || typeof model.off !== "function" ||
    typeof core?.getParameterCount !== "function" || typeof core.getParameterIndex !== "function" ||
    typeof core.addParameterValueByIndex !== "function"
  ) return null;

  const count = core.getParameterCount();
  const channels = CHANNELS.flatMap(([id, axis, amplitude, responseMs]) => {
    const index = core.getParameterIndex(id);
    // Cubism 会为缺失的 ID 返回超出真实参数数量的虚拟下标。
    return index >= 0 && index < count ? [{ index, axis, amplitude, responseMs, value: 0 }] : [];
  });
  if (!channels.length) return null;

  // 原生 focus() 会把画布坐标归一成单位方向；先撤去原生偏移，避免重复叠加。
  model.focusController?.focus(0, 0, true);
  const target = { x: 0, y: 0 };
  const apply = () => {
    try {
      // mulmotion 已保存动作参数，此时只影响本帧，核心更新后会自动还原。
      for (const channel of channels) {
        core.addParameterValueByIndex(channel.index, channel.amplitude * channel.value);
      }
    } catch (error) {
      // 不能让可选视线中断模型自身的 update / loadParameters。
      onError(error);
    }
  };
  model.on("beforeModelUpdate", apply);

  return {
    aim(x, y) {
      target.x = x;
      target.y = y;
    },
    step(deltaMs) {
      const returning = target.x === 0 && target.y === 0;
      let settled = returning;
      for (const channel of channels) {
        const tau = returning ? Math.max(200, channel.responseMs) : channel.responseMs;
        channel.value += (target[channel.axis] - channel.value) * (1 - Math.exp(-deltaMs / tau));
        if (Math.abs(channel.value) > 0.005) settled = false;
      }
      return !settled;
    },
    dispose() {
      model.off?.("beforeModelUpdate", apply);
    },
  };
}
