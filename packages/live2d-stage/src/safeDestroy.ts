import type { Live2DModelLike } from "./types.js";

/** 已经被销毁过的模型实例；舞台与 loadModel 的 dispose 可能都想清理同一个模型。 */
const destroyed = new WeakSet<object>();

/**
 * 幂等销毁 Live2D 模型：停动作、摘出舞台、释放纹理与 BaseTexture。
 * 重复调用不会二次销毁，避免 pixi 抛错或重复释放 GPU 资源。
 */
export function destroyModelOnce(model: Live2DModelLike | null | undefined): void {
  if (!model) return;
  if (destroyed.has(model)) return;
  destroyed.add(model);

  try {
    model.internalModel?.motionManager?.stopAllMotions?.();
  } catch {
    // 停动作失败不影响后续释放
  }
  try {
    model.removeFromParent?.();
  } catch {
    // 未挂载时忽略
  }
  try {
    model.destroy({ children: true, texture: true, baseTexture: true });
  } catch {
    try {
      model.destroy();
    } catch {
      // 已经销毁过就静默
    }
  }
}
