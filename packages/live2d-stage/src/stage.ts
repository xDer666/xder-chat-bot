import { CharacterModelError, isCharacterModelError } from "./errors.js";
import { attachGaze, type GazeDriver } from "./gaze.js";
import { attachCharacterLife, type CharacterLifeDriver, type CharacterState } from "./life.js";
import { destroyModelOnce } from "./safeDestroy.js";
import type { Live2DModelLike, Live2DRuntime } from "./types.js";

/** 待机方式：动作组驱动 / 程序化摆动 / 关闭（尊重「减少动态效果」）。 */
export type IdleMode = "motion" | "procedural" | "off";

/** 舞台可选用的表情信息，一般直接传 loadCharacterModel().expressions。 */
export interface StageExpressionRef {
  name: string;
  index: number;
  file?: string;
  /** 文件是否存在；false 时 setExpression 会给出明确错误而不是静默失败。 */
  available: boolean;
}

export interface Live2DStageOptions {
  /** pixi + Live2DModel 运行时（见 resolveRuntime / loadRuntimeFromScripts）。 */
  runtime: Live2DRuntime;
  /** 已加载的模型实例。 */
  model: Live2DModelLike;
  /** 表情清单（来自 loadCharacterModel）。 */
  expressions?: readonly StageExpressionRef[];
  /** 首选待机组名（来自 loadCharacterModel().idleGroup）。 */
  idleGroup?: string | undefined;
  /** contain 完整居中，portrait 为聊天近景，desktop 为贴地全身。 */
  framing?: "contain" | "portrait" | "desktop";
  /** 帧率上限，默认 60；0 表示不限制。 */
  maxFps?: number;
  /** 是否遵循系统 prefers-reduced-motion，默认 true。 */
  respectReducedMotion?: boolean;
  /** 程序化待机的幅度（相对画布高度），默认 0.006。 */
  idleAmplitude?: number;
  /** 画布背景透明度，默认 0（透明）。 */
  backgroundAlpha?: number;
  /** 画布背景色，默认 0x000000。 */
  backgroundColor?: number;
  /** 追加给 PIXI.Application 的选项。 */
  applicationOptions?: Record<string, unknown>;
  /** dispose 时是否销毁模型与纹理，默认 true（舞台接管模型生命周期）。 */
  destroyModelOnDispose?: boolean;
  /** 运行时错误回调（默认 console.error）。 */
  onError?: (error: unknown) => void;
  /** 日志回调（默认 console.debug）。 */
  onLog?: (message: string) => void;
}

export interface Live2DStageStats {
  readonly mounted: boolean;
  readonly disposed: boolean;
  readonly frames: number;
  readonly fps: number;
  readonly idleMode: IdleMode;
  readonly idleGroup: string | undefined;
  readonly expression: string | null;
  readonly characterState: CharacterState;
  readonly width: number;
  readonly height: number;
  readonly lastError: string | null;
}

interface StageLike {
  addChild(child: unknown): unknown;
}

const DEFAULT_MAX_FPS = 60;
const DEFAULT_AMPLITUDE = 0.006;

function clampFocus(value: number): number {
  return Number.isFinite(value) ? Math.min(1, Math.max(0, value)) : 0.5;
}

function portraitScale(width: number, height: number, modelWidth: number, modelHeight: number) {
  // 纵长的全身模型拉近至约 1.6 屏，接近方形的半身模型只略微放大。
  const heightRatio = Math.min(1.6, Math.max(1.06, modelHeight / modelWidth));
  // 窄屏至少留下模型宽度的一半，避免只看到极窄的一条。
  return Math.min((height * heightRatio) / modelHeight, (width * 2) / modelWidth);
}

/**
 * 与框架无关的 Live2D 舞台：负责 canvas、渲染循环、待机、表情、视线焦点和彻底清理。
 *
 * 不依赖 React / Vue：宿主只需要一个 HTMLElement 容器和已加载的模型。
 */
export class Live2DStage {
  readonly #runtime: Live2DRuntime;
  readonly #model: Live2DModelLike;
  readonly #expressions: readonly StageExpressionRef[];
  readonly #framing: "contain" | "portrait" | "desktop";
  readonly #maxFps: number;
  readonly #respectReducedMotion: boolean;
  readonly #amplitude: number;
  readonly #backgroundAlpha: number;
  readonly #backgroundColor: number;
  readonly #applicationOptions: Record<string, unknown>;
  readonly #destroyModelOnDispose: boolean;
  readonly #onError: ((error: unknown) => void) | undefined;
  readonly #onLog: ((message: string) => void) | undefined;

  #app: import("./types.js").PixiApplicationLike | null = null;
  #container: HTMLElement | null = null;
  #resizeObserver: ResizeObserver | null = null;
  #mediaQuery: MediaQueryList | null = null;
  #mediaListener: (() => void) | null = null;
  #rafId = 0;
  #mounted = false;
  #disposed = false;
  #reduced = false;
  #frames = 0;
  #fps = 0;
  #elapsed = 0;
  #lastFrame: number | undefined;
  #lastRenderAt = 0;
  #width = 1;
  #height = 1;
  #baseX = 0;
  #baseY = 0;
  #focusX = 0.5;
  #focusY = 0.5;
  // 未启用时不挂监听；null 表示当前模型不支持，不再反复尝试。
  #gaze: GazeDriver | undefined | null;
  #life: CharacterLifeDriver | null;
  #idleMode: IdleMode = "off";
  #idleGroup: string | undefined;
  #expression: string | null = null;
  #lastError: string | null = null;

  constructor(options: Live2DStageOptions) {
    if (!options?.runtime) throw new CharacterModelError("E_RUNTIME_MISSING", "Live2DStage 需要 runtime（pixi + Live2DModel）。");
    if (!options?.model) throw new CharacterModelError("E_MODEL_LOAD_FAILED", "Live2DStage 需要已加载的模型实例。");
    this.#runtime = options.runtime;
    this.#model = options.model;
    this.#expressions = options.expressions ?? [];
    this.#idleGroup = options.idleGroup;
    this.#framing = options.framing ?? "contain";
    this.#maxFps = options.maxFps ?? DEFAULT_MAX_FPS;
    this.#respectReducedMotion = options.respectReducedMotion ?? true;
    this.#amplitude = options.idleAmplitude ?? DEFAULT_AMPLITUDE;
    this.#backgroundAlpha = options.backgroundAlpha ?? 0;
    this.#backgroundColor = options.backgroundColor ?? 0x000000;
    this.#applicationOptions = options.applicationOptions ?? {};
    this.#destroyModelOnDispose = options.destroyModelOnDispose ?? true;
    this.#onError = options.onError;
    this.#onLog = options.onLog;
    this.#life = attachCharacterLife(this.#model.internalModel, (error) => this.#reportError(error));
  }

  get model(): Live2DModelLike {
    return this.#model;
  }

  get canvas(): HTMLCanvasElement | null {
    return this.#app?.view ?? null;
  }

  get stats(): Live2DStageStats {
    return {
      mounted: this.#mounted,
      disposed: this.#disposed,
      frames: this.#frames,
      fps: Math.round(this.#fps * 10) / 10,
      idleMode: this.#idleMode,
      idleGroup: this.#idleGroup,
      expression: this.#expression,
      characterState: this.#characterState,
      width: this.#width,
      height: this.#height,
      lastError: this.#lastError,
    };
  }

  #characterState: CharacterState = "idle";

  /** 更新角色生命感状态；驱动器会在数百毫秒内平滑过渡。 */
  setCharacterState(state: CharacterState): void {
    this.#assertUsable();
    this.#characterState = state;
    this.#life?.setState(state);
    if (this.#reduced) this.#renderFrame(true);
  }

  /** 提供 0..1 的音量强度；无音频时 talking=true 会使用内置说话回退动画。 */
  setLipSync(level: number, talking = level > 0.01): void {
    this.#assertUsable();
    this.#life?.setLipSync(level, talking);
    if (this.#reduced) this.#renderFrame(true);
  }

  /** 挂载到容器：创建 pixi 应用、插入 canvas、按容器尺寸适配模型并开始循环。 */
  async mount(container: HTMLElement): Promise<void> {
    this.#assertUsable();
    if (this.#mounted) {
      throw new CharacterModelError("E_STAGE_ALREADY_MOUNTED", "这个舞台已经挂载过了，请先 dispose() 再新建。");
    }
    if (typeof document === "undefined" || !container?.append) {
      throw new CharacterModelError("E_STAGE_NOT_MOUNTED", "mount() 需要一个真实的 HTMLElement 容器。");
    }

    const width = Math.max(1, Math.round(container.clientWidth || 1));
    const height = Math.max(1, Math.round(container.clientHeight || 1));
    const dpr = typeof globalThis.devicePixelRatio === "number" ? globalThis.devicePixelRatio : 1;

    let app: import("./types.js").PixiApplicationLike;
    try {
      app = new this.#runtime.PIXI.Application({
        width,
        height,
        autoDensity: true,
        resolution: Math.min(2, Math.max(1, dpr)),
        antialias: true,
        backgroundAlpha: this.#backgroundAlpha,
        backgroundColor: this.#backgroundColor,
        // 渲染循环由本类的 requestAnimationFrame 驱动，不让 pixi 自己起 ticker
        autoStart: false,
        // 便于截图与像素校验（无 WebGL 时也能保住最后一帧）
        preserveDrawingBuffer: true,
        ...this.#applicationOptions,
      });
    } catch (error) {
      throw new CharacterModelError("E_RUNTIME_MISSING", "创建 pixi 应用失败，可能是当前环境没有 WebGL 上下文。", {
        cause: error,
        hint: "在无 GPU 的环境里用 headless 浏览器时需要开启软件渲染（如 --use-angle=swiftshader）。",
      });
    }

    try {
      app.ticker.stop();
    } catch {
      // ticker 已经停了就不用管
    }

    this.#app = app;
    this.#container = container;

    const canvas = app.view;
    canvas.style.display = "block";
    canvas.style.width = "100%";
    canvas.style.height = "100%";
    canvas.style.touchAction = "none";
    container.append(canvas);

    (app.stage as StageLike).addChild(this.#model);

    this.#mounted = true;
    this.#fit();

    if (typeof ResizeObserver !== "undefined") {
      this.#resizeObserver = new ResizeObserver(() => this.#fit());
      this.#resizeObserver.observe(container);
    }

    if (this.#respectReducedMotion && typeof globalThis.matchMedia === "function") {
      const mediaQuery = globalThis.matchMedia("(prefers-reduced-motion: reduce)");
      this.#mediaQuery = mediaQuery;
      this.#mediaListener = () => {
        this.#reduced = mediaQuery.matches;
        if (this.#reduced) {
          this.#stopLoop();
          if (this.#gaze) this.resetGaze(true);
          else this.#renderFrame();
        } else {
          this.#startLoop();
        }
      };
      this.#reduced = mediaQuery.matches;
      mediaQuery.addEventListener("change", this.#mediaListener);
    }

    this.#renderFrame();
    this.#startLoop();
    this.#log(`舞台已挂载：${width}×${height}${this.#reduced ? "（已按系统设置降低动效）" : ""}`);
  }

  /**
   * 开始待机：优先播放模型自带的待机动作组；模型没有动作时退化为程序化轻微摆动。
   * 返回实际生效的方式。
   */
  async playIdle(group?: string): Promise<IdleMode> {
    this.#assertMounted();
    const definitions = this.#model.internalModel?.motionManager?.definitions ?? {};
    const candidate = group ?? this.#idleGroup ?? this.#firstMotionGroup(definitions);

    if (this.#reduced) {
      this.#idleMode = "off";
      this.#idleGroup = candidate;
      this.#renderFrame();
      return "off";
    }

    if (candidate && this.#hasMotionGroup(definitions, candidate)) {
      try {
        // 0.5 起 motionManager 会在 update() 里自动起一次 idle 动作；而它的 startRandomMotion() 会跳过
        // 「已经在播」的候选，于是直接再调一次会返回 false、误判成没有待机动作。先停掉当前动作再起。
        this.#model.internalModel?.motionManager?.stopAllMotions?.();
        const started = await this.#model.motion(candidate);
        if (started) {
          this.#idleMode = "motion";
          this.#idleGroup = candidate;
          this.#startLoop();
          this.#log(`待机动作已启动：${candidate}`);
          return "motion";
        }
      } catch (error) {
        this.#reportError(error);
      }
      this.#log(`待机组「${candidate}」启动失败，改用程序化待机。`);
    }

    this.#idleMode = "procedural";
    this.#idleGroup = candidate;
    this.#startLoop();
    this.#log("没有可用的待机动作，使用程序化待机。");
    return "procedural";
  }

  /** 设置表情；传 null 恢复默认表情。 */
  async setExpression(name: string | null): Promise<void> {
    this.#assertUsable();

    if (name === null) {
      this.#model.internalModel?.expressionManager?.resetExpression?.();
      this.#expression = null;
      this.#renderFrame();
      return;
    }

    const wanted = name.trim();
    if (!wanted) {
      throw new CharacterModelError("E_EXPRESSION_UNKNOWN", "表情名不能为空。");
    }

    const entries = this.#expressions;
    const target =
      entries.find((entry) => entry.name.toLowerCase() === wanted.toLowerCase()) ??
      entries.find((entry) => (entry.file ?? "").toLowerCase() === wanted.toLowerCase());

    if (!target) {
      const available = entries.map((entry) => entry.name);
      throw new CharacterModelError("E_EXPRESSION_UNKNOWN", `模型没有表情「${wanted}」。`, {
        hint: available.length ? `可用表情：${available.join("、")}` : "这个模型没有任何表情。",
        detail: { name: wanted, available },
      });
    }
    if (!target.available) {
      throw new CharacterModelError("E_EXPRESSION_UNAVAILABLE", `表情「${target.name}」的文件 ${target.file ?? ""} 不存在或加载失败。`, {
        detail: { name: target.name, file: target.file },
      });
    }

    let applied = false;
    try {
      applied = await this.#model.expression(target.index);
    } catch (error) {
      throw new CharacterModelError("E_EXPRESSION_FAILED", `设置表情「${target.name}」时出错。`, {
        cause: error,
        detail: { name: target.name, index: target.index },
      });
    }
    if (!applied) {
      throw new CharacterModelError("E_EXPRESSION_FAILED", `设置表情「${target.name}」失败（exp3.json 与模型参数可能不匹配）。`, {
        detail: { name: target.name, index: target.index },
      });
    }
    this.#expression = target.name;
    this.#renderFrame();
  }

  /** 让模型看向归一化坐标 (0..1)；默认居中长期看镜头。 */
  focus(x: number, y: number): void {
    this.#assertUsable();
    this.#detachGaze();
    const clampedX = clampFocus(x);
    const clampedY = clampFocus(y);
    this.#focusX = clampedX;
    this.#focusY = clampedY;
    try {
      this.#model.focus(clampedX * this.#width, clampedY * this.#height);
    } catch (error) {
      this.#reportError(error);
    }
    if (this.#reduced) this.#renderFrame();
  }

  /** 相对眼位的归一化目标：向右、向下为正，(0.5, 0.5) 正视。 */
  setGaze(x: number, y: number): void {
    if (!this.#mounted || this.#reduced) return;
    if (this.#gaze === undefined) {
      try {
        this.#gaze = attachGaze(this.#model.internalModel, (error) => this.#disableGaze(error));
        if (this.#gaze) this.#focusX = this.#focusY = 0.5;
      } catch (error) {
        this.#disableGaze(error);
      }
    }
    this.#gaze?.aim(clampFocus(x) * 2 - 1, 1 - clampFocus(y) * 2);
  }

  /** 默认缓慢回正；立即模式也会在停止渲染循环时清除最后一帧的视线偏移。 */
  resetGaze(immediate = false): void {
    if (!this.#gaze) return;
    if (!immediate) {
      this.#gaze.aim(0, 0);
      return;
    }
    this.#detachGaze();
    this.#renderFrame(true);
  }

  /** 彻底清理：rAF、事件、观察器、动作、纹理、渲染器、canvas 全部释放。可重复调用。 */
  dispose(): void {
    if (this.#disposed) return;
    this.#disposed = true;
    this.#mounted = false;

    this.#stopLoop();
    this.#detachGaze();
    this.#life?.dispose();
    this.#life = null;

    this.#resizeObserver?.disconnect();
    this.#resizeObserver = null;

    if (this.#mediaQuery && this.#mediaListener) {
      this.#mediaQuery.removeEventListener("change", this.#mediaListener);
    }
    this.#mediaQuery = null;
    this.#mediaListener = null;

    try {
      this.#model.internalModel?.motionManager?.stopAllMotions?.();
    } catch {
      // 停动作失败不影响释放
    }

    if (this.#destroyModelOnDispose) {
      destroyModelOnce(this.#model);
    } else {
      try {
        this.#model.removeFromParent?.();
      } catch {
        // 未挂载时忽略
      }
    }

    const app = this.#app;
    this.#app = null;
    if (app) {
      const canvas = app.view;
      try {
        app.ticker.stop();
      } catch {
        // 已停止
      }
      try {
        app.ticker.destroy?.();
      } catch {
        // 已销毁
      }
      try {
        // 纹理由 destroyModelOnce 负责，这里不再重复释放
        app.destroy(false, { children: true, texture: false, baseTexture: false });
      } catch {
        try {
          app.destroy(false);
        } catch {
          // 已销毁
        }
      }
      try {
        canvas.remove();
      } catch {
        // canvas 可能已不在文档中
      }
      canvas.width = 0;
      canvas.height = 0;
    }

    this.#container = null;
    this.#idleMode = "off";
    this.#log("舞台已销毁");
  }

  /* ------------------------------ 内部实现 ------------------------------ */

  #detachGaze(): void {
    if (!this.#gaze) return;
    this.#gaze.dispose();
    this.#gaze = undefined;
  }

  #disableGaze(error: unknown): void {
    this.#detachGaze();
    this.#gaze = null;
    this.#reportError(error);
  }

  #assertUsable(): void {
    if (this.#disposed) {
      throw new CharacterModelError("E_STAGE_DISPOSED", "舞台已销毁，不能继续使用。");
    }
  }

  #assertMounted(): void {
    this.#assertUsable();
    if (!this.#mounted || !this.#app) {
      throw new CharacterModelError("E_STAGE_NOT_MOUNTED", "请先 mount(container) 再调用这个方法。");
    }
  }

  #log(message: string): void {
    if (this.#onLog) this.#onLog(message);
  }

  #reportError(error: unknown): void {
    this.#lastError = isCharacterModelError(error) ? `${error.code}: ${error.message}` : String(error);
    if (this.#onError) this.#onError(error);
    else if (typeof console !== "undefined") console.error("[live2d-stage]", error);
  }

  #firstMotionGroup(definitions: Record<string, readonly unknown[]>): string | undefined {
    const names = Object.keys(definitions);
    return names.find((name) => name.toLowerCase() === "idle") ?? names[0];
  }

  #hasMotionGroup(definitions: Record<string, readonly unknown[]>, group: string): boolean {
    return Object.keys(definitions).some((name) => name.toLowerCase() === group.toLowerCase());
  }

  #fit(): void {
    const app = this.#app;
    const container = this.#container;
    if (!app || !container) return;

    const width = Math.max(1, Math.round(container.clientWidth || 1));
    const height = Math.max(1, Math.round(container.clientHeight || 1));
    this.#width = width;
    this.#height = height;
    app.renderer.resize(width, height);

    const model = this.#model;
    model.scale.set(1, 1);
    model.anchor?.set(0.5, 0.5);
    model.position.set(0, 0);

    const internal = model.internalModel;
    const naturalWidth = (internal?.width ?? model.width) || 1;
    const naturalHeight = (internal?.height ?? model.height) || 1;
    const portrait = this.#framing === "portrait";
    const scale = portrait
      ? portraitScale(width, height, naturalWidth, naturalHeight)
      : Math.min(width / naturalWidth, height / naturalHeight) * 0.92;

    model.scale.set(scale, scale);
    this.#baseX = width / 2;
    // 近景优先裁掉下身，给发梢和待机摆动留出画布高度的 2%。
    this.#baseY = portrait
      ? Math.max(height / 2, (naturalHeight * scale) / 2 + height * 0.02)
      : height / 2;
    if (this.#framing === "desktop") {
      // 即使透明边界不可读，也先将完整模型画布贴底。
      this.#baseY = height - (naturalHeight * scale) / 2;
    }
    model.position.set(this.#baseX, this.#baseY);
    model.rotation = 0;
    model.alpha = 1;
    model.visible = true;

    this.#renderFrame();
    if (this.#framing !== "desktop") return;

    // 仅在初次排版和尺寸变化时读取本舞台的透明度，不采集屏幕或逐帧读回。
    const canvas = container.querySelector("canvas");
    const gl = canvas?.getContext("webgl2") ?? canvas?.getContext("webgl");
    if (!gl || gl.isContextLost()) return;
    const w = gl.drawingBufferWidth;
    const h = gl.drawingBufferHeight;
    if (w < 1 || h < 1 || w * h > 8_000_000) return;
    const pixels = new Uint8Array(w * h * 4);
    gl.readPixels(0, 0, w, h, gl.RGBA, gl.UNSIGNED_BYTE, pixels);
    let left = w, right = -1, bottom = h, top = -1;
    // WebGL 的原点在左下角；忽略几乎透明的毛边。
    for (let y = 0; y < h; y++) {
      for (let x = 0; x < w; x++) {
        if ((pixels[(y * w + x) * 4 + 3] ?? 0) < 40) continue;
        left = Math.min(left, x);
        right = Math.max(right, x);
        bottom = Math.min(bottom, y);
        top = y;
      }
    }
    if (right <= left || top - bottom < h * 0.1) return;
    const zoom = Math.min((w * 0.92) / (right - left + 1), (h * 0.96) / (top - bottom + 1));
    const centerX = ((left + right + 1) * width) / (2 * w);
    const soleY = height - (bottom * height) / h;
    this.#baseX = width / 2 + (this.#baseX - centerX) * zoom;
    this.#baseY = height + (this.#baseY - soleY) * zoom;
    model.scale.set(scale * zoom, scale * zoom);
    model.position.set(this.#baseX, this.#baseY);
    this.#renderFrame();
  }

  #startLoop(): void {
    if (this.#disposed || !this.#mounted || this.#reduced) return;
    if (this.#rafId !== 0) return;
    this.#lastFrame = undefined;
    this.#rafId = requestAnimationFrame(this.#tick);
  }

  #stopLoop(): void {
    if (this.#rafId !== 0) {
      cancelAnimationFrame(this.#rafId);
      this.#rafId = 0;
    }
  }

  #tick = (now: number): void => {
    this.#rafId = 0;
    if (this.#disposed || !this.#mounted || !this.#app) return;

    const minInterval = this.#maxFps > 0 ? 1000 / this.#maxFps : 0;
    if (minInterval > 0 && this.#lastRenderAt > 0 && now - this.#lastRenderAt < minInterval - 0.5) {
      this.#rafId = requestAnimationFrame(this.#tick);
      return;
    }

    const delta = this.#lastFrame === undefined ? 1000 / DEFAULT_MAX_FPS : Math.min(100, now - this.#lastFrame);
    this.#lastFrame = now;
    this.#lastRenderAt = now;
    this.#step(delta);

    if (!this.#disposed) this.#rafId = requestAnimationFrame(this.#tick);
  };

  #step(delta: number): void {
    const app = this.#app;
    if (!app) return;

    this.#elapsed += delta;
    this.#frames += 1;
    const instantFps = delta > 0 ? 1000 / delta : 0;
    this.#fps = this.#fps === 0 ? instantFps : this.#fps * 0.9 + instantFps * 0.1;

    try {
      if (this.#gaze && !this.#gaze.step(delta)) this.#detachGaze();
      this.#life?.step(delta);
      // autoUpdate 已关闭，这里手动推进动作与物理
      this.#model.update(delta);
      this.#applyProceduralIdle();
      app.renderer.render(app.stage);
    } catch (error) {
      this.#reportError(error);
      this.#idleMode = "off";
      this.#stopLoop();
    }
  }

  #applyProceduralIdle(): void {
    if (this.#idleMode !== "procedural") return;
    const model = this.#model;
    const t = this.#elapsed;
    const amp = this.#amplitude * this.#height;
    const bob = Math.sin(t / 900) * amp;
    const sway = Math.sin(t / 1500) * amp * 0.6;
    const lookX = (this.#focusX - 0.5) * this.#width * 0.012;
    const lookY = (this.#focusY - 0.5) * this.#height * 0.008;
    // 桌面模式保留模型自身动画，避免整体平移或旋转让鞋底离开任务栏。
    if (this.#framing === "desktop") {
      model.position.set(this.#baseX, this.#baseY);
      model.rotation = 0;
      return;
    }
    model.position.set(this.#baseX + sway + lookX, this.#baseY + bob + lookY);
    model.rotation = Math.sin(t / 2100) * 0.012;
  }

  /** 只渲染一帧，用于降低动效、挂载首帧和焦点更新。 */
  #renderFrame(refreshPose = false): void {
    const app = this.#app;
    if (!app || this.#disposed) return;
    try {
      // mulmotion 的 update(0) 只重绘旧顶点；立即回正时推进 1 微秒以重新计算姿态。
      this.#life?.step(1000 / DEFAULT_MAX_FPS);
      this.#model.update(refreshPose ? 0.001 : 0);
      this.#applyProceduralIdle();
      app.renderer.render(app.stage);
      this.#frames += 1;
    } catch (error) {
      this.#reportError(error);
    }
  }
}
