import type { Live2DStage } from "@xder/live2d-stage";

/** 只感知现有场景按钮；画布继续保持 inert，控件和弹层不参与视线定位。 */
export function bindSceneGaze(stage: Live2DStage) {
  const canvas = stage.canvas;
  const scene = canvas?.closest("main");
  if (!canvas || !scene || typeof window.matchMedia !== "function") return;

  const reducedMotion = window.matchMedia("(prefers-reduced-motion: reduce)");
  let unbind: (() => void) | undefined;
  const stop = () => {
    unbind?.();
    unbind = undefined;
  };
  const sync = () => {
    stop();
    if (document.hidden || reducedMotion.matches || !document.hasFocus()) return;
    const surface = scene.querySelector<HTMLElement>(":scope > [data-scene-surface]");
    if (surface) unbind = listenToSurface(scene, surface, canvas, stage);
  };

  // 完整历史会移除按钮，清屏则复用它。只观察场景直属子节点，不观察消息。
  const observer = new MutationObserver(sync);
  observer.observe(scene, { childList: true });
  const lifecycle = new AbortController();
  const options = { signal: lifecycle.signal };
  reducedMotion.addEventListener("change", sync, options);
  document.addEventListener("visibilitychange", sync, options);
  window.addEventListener("blur", stop, options);
  window.addEventListener("focus", sync, options);
  window.addEventListener("pagehide", stop, options);
  window.addEventListener("pageshow", sync, options);
  sync();

  return () => {
    observer.disconnect();
    lifecycle.abort();
    stop();
  };
}

function listenToSurface(
  scene: HTMLElement,
  surface: HTMLElement,
  canvas: HTMLCanvasElement,
  stage: Live2DStage,
) {
  const listeners = new AbortController();
  const options = { passive: true, signal: listeners.signal };
  let touchId: number | undefined;
  let previous: { x: number; y: number } | undefined;
  let timer: number | undefined;

  const reset = (immediate = false) => {
    window.clearTimeout(timer);
    touchId = undefined;
    previous = undefined;
    stage.resetGaze(immediate);
  };
  const resetAfter = (ms: number) => {
    window.clearTimeout(timer);
    timer = window.setTimeout(() => reset(), ms);
  };
  const follow = ({ clientX: x, clientY: y }: PointerEvent) => {
    if (previous && Math.hypot(x - previous.x, y - previous.y) < 2) return;
    const { left, top, width, height } = canvas.getBoundingClientRect();
    if (!width || !height) return;
    previous = { x, y };
    // portrait 近景的眼位约在画布上部。窄屏保留移动距离，宽屏两侧柔和限幅。
    const dx = (x - left - width * 0.5) / Math.max(width * 0.5, height * 0.32, 160);
    const dy = (y - top - height * 0.28) / Math.max(height * 0.48, 140);
    stage.setGaze(0.5 + Math.tanh(dx) * 0.5, 0.5 + Math.tanh(dy) * 0.5);
    if (touchId === undefined) resetAfter(1500);
  };

  // 第二指可能落在其他控件上：只取消跟随，不接管手势。
  scene.addEventListener("pointerdown", (event) => {
    if (event.pointerType !== "touch") return;
    if (!event.isPrimary) {
      if (touchId !== undefined) reset();
      return;
    }
    if (event.target !== surface) return;
    window.clearTimeout(timer);
    touchId = event.pointerId;
    follow(event);
  }, options);

  // 触屏有隐式指针捕获，移入输入栏等区域后 event.target 仍可能是按钮。
  const overSurface = (event: PointerEvent) =>
    document.elementFromPoint(event.clientX, event.clientY) === surface;
  surface.addEventListener("pointermove", (event) => {
    if (event.pointerId === touchId) {
      if (overSurface(event)) follow(event);
      else reset();
    } else if (event.pointerType === "mouse" && !event.buttons && touchId === undefined) {
      follow(event);
    }
  }, options);
  surface.addEventListener("pointerup", (event) => {
    if (event.pointerId !== touchId) return;
    if (!overSurface(event)) return reset();
    touchId = undefined;
    resetAfter(700);
  }, options);

  const leave = (event: PointerEvent) => {
    // 抬手后的自动释放也会触发 lostpointercapture / pointerleave，保留短暂停留。
    if (event.pointerId === touchId || (event.pointerType === "mouse" && touchId === undefined)) {
      reset();
    }
  };
  surface.addEventListener("pointerleave", leave, options);
  surface.addEventListener("pointercancel", leave, options);
  surface.addEventListener("lostpointercapture", leave, options);
  surface.addEventListener("contextmenu", () => {
    if (touchId !== undefined) reset();
  }, options);

  return () => {
    listeners.abort();
    reset(true);
  };
}
