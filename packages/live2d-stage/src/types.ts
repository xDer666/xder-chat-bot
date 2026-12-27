/**
 * 「角色形象」模型描述（descriptor）与运行时最小契约。
 *
 * 这个文件刻意不导入 pixi.js / pixi-live2d-display：
 * 1. 让主机端（Go 服务、Node 脚本、桌面壳）也能复用同一份描述结构；
 * 2. 让本包在没有 npm install 的情况下也能通过类型检查（运行时由宿主注入）。
 */

/** 署名信息。非可再分发模型必须写清楚作者与来源，供界面展示。 */
export interface CharacterModelAttribution {
  /** 作者 / 版权方，必填。 */
  author: string;
  /** 来源名称（站点、作品、发布页），必填。 */
  source: string;
  /** 来源链接；redistributable 为 false 时必填。 */
  url?: string;
  /** 备注，例如「作者明确禁止二次分发」。 */
  note?: string;
}

/** 授权声明：SPDX 标识，或作者自定义文本，二者至少有一个。 */
export interface CharacterModelLicenseObject {
  /** SPDX 标识，例如 "CC0-1.0"、"MIT"。 */
  spdx?: string;
  /** 自定义授权文本（无法压成 SPDX 时使用）。 */
  text?: string;
  /** 授权原文链接。 */
  url?: string;
}

/** 授权字段既接受简写字符串（SPDX），也接受结构化对象。 */
export type CharacterModelLicense = string | CharacterModelLicenseObject;

/**
 * 使用场景：
 * - local：只在本机运行，模型文件不随产物分发；
 * - published：随安装包 / 静态站点 / 应用商店分发，或对外托管给他人下载。
 */
export type CharacterModelUsage = "local" | "published";

/** 待机动作（结构化写法）。 */
export interface CharacterModelIdleMotion {
  /** 动作组名。Cubism 4 模型约定为 "Idle"。 */
  group: string;
  /** 组内下标；省略则随机播放。 */
  index?: number;
}

/** 待机动作：字符串等价于 { group }。 */
export type CharacterModelIdleMotionRef = string | CharacterModelIdleMotion;

/** 表情引用：名字与模型文件里的 Name 对应。 */
export interface CharacterModelExpressionRef {
  name: string;
  /** 可选：表情文件相对 rootPath 的路径，仅用于自检提示。 */
  file?: string;
}

/** 一个角色形象模型的完整描述。换模型 = 换这份描述，不改代码。 */
export interface CharacterModelDescriptor {
  /** 稳定 id，用于缓存、配置和日志，例如 "arch-chan"。 */
  id: string;
  /** 展示名，例如 "Arch-chan"。 */
  name: string;
  /** 作者与来源，用于界面署名。 */
  attribution: CharacterModelAttribution;
  /** 授权声明。 */
  license: CharacterModelLicense;
  /** 是否允许随产品再分发；必须显式声明。 */
  redistributable: boolean;
  /** 模型根目录：本机绝对路径（桌面端）或 http(s) 基址（浏览器端）。 */
  rootPath: string;
  /** 模型清单（model3.json）相对 rootPath 的路径。 */
  manifest: string;
  /** 可选：网页端访问该目录的基址，由桌面壳或本地服务注入。 */
  serveUrl?: string;
  /** 待机动作组。 */
  idleMotion?: CharacterModelIdleMotionRef;
  /** 允许 UI 暴露的表情白名单；省略表示全部可用。 */
  expressions?: (string | CharacterModelExpressionRef)[];
  /** 模型不可用时的静态兜底图，相对 rootPath。 */
  fallbackImage?: string;
  /** 描述文件版本，便于将来迁移。 */
  schemaVersion?: 1;
  /** 自由备注。 */
  notes?: string;
}

/* ------------------------------------------------------------------ *
 * 运行时最小契约：只声明我们真正用到的成员，避免写死 pixi 版本类型。
 * ------------------------------------------------------------------ */

/** pixi 的 Point（可读写坐标）。 */
export interface PixiPointLike {
  x: number;
  y: number;
  /** 与 pixi 的 Point / ObservablePoint 一致：第二个参数可省略。 */
  set(x?: number, y?: number): void;
}

/** pixi Application 中我们依赖的部分。 */
export interface PixiApplicationLike {
  readonly view: HTMLCanvasElement;
  readonly stage: unknown;
  readonly ticker: { readonly started: boolean; start(): void; stop(): void; destroy?(): void };
  readonly renderer: {
    readonly width: number;
    readonly height: number;
    resize(width: number, height: number): void;
    render(displayObject: unknown): void;
    destroy(options?: unknown): void;
  };
  destroy(removeView?: boolean, stageOptions?: unknown): void;
}

/** pixi 命名空间（v6 / v7：window.PIXI）。 */
export interface PixiLike {
  Application: new (options?: Record<string, unknown>) => PixiApplicationLike;
}

/** Live2D 动作管理器。 */
export interface Live2DMotionManagerLike {
  readonly definitions?: Record<string, readonly unknown[]>;
  readonly groups?: { readonly idle?: string };
  startRandomMotion(group: string, priority?: number): Promise<boolean>;
  startMotion(group: string, index: number, priority?: number): Promise<boolean>;
  stopAllMotions?(): void;
}

/** Live2D 表情管理器。 */
export interface Live2DExpressionManagerLike {
  resetExpression?(): void;
}

/** Live2D 内部模型。 */
export interface Live2DInternalModelLike {
  readonly originalWidth?: number;
  readonly originalHeight?: number;
  /** 模型画布宽度（已按 layout 缩放，不含 pixi 的 scale）。 */
  readonly width?: number;
  /** 模型画布高度（已按 layout 缩放，不含 pixi 的 scale）。 */
  readonly height?: number;
  readonly motionManager?: Live2DMotionManagerLike;
  readonly expressionManager?: Live2DExpressionManagerLike;
  /** Cubism 4 的可选视线能力；普通舞台不依赖这些接口。 */
  readonly focusController?: { focus(x: number, y: number, instant?: boolean): void };
  readonly coreModel?: {
    getParameterCount(): number;
    getParameterIndex(id: string): number;
    addParameterValueByIndex(index: number, value: number): void;
  };
  on?(event: "beforeModelUpdate", listener: () => void): void;
  off?(event: "beforeModelUpdate", listener: () => void): void;
  destroy?(): void;
}

/** Live2DModel 实例中我们依赖的部分。 */
export interface Live2DModelLike {
  readonly width: number;
  readonly height: number;
  readonly position: PixiPointLike;
  readonly scale: PixiPointLike;
  readonly anchor?: PixiPointLike;
  rotation: number;
  alpha: number;
  visible: boolean;
  readonly internalModel?: Live2DInternalModelLike;
  motion(group: string, index?: number, priority?: number): Promise<boolean>;
  expression(id?: number | string): Promise<boolean>;
  focus(x: number, y: number, instant?: boolean): void;
  update(dt: number): void;
  destroy(options?: unknown): void;
  removeFromParent?(): void;
}

/** Live2D 运行时：pixi 命名空间 + Live2DModel 构造器。 */
export interface Live2DRuntime {
  readonly PIXI: PixiLike;
  readonly Live2DModel: {
    from(source: string, options?: Record<string, unknown>): Promise<Live2DModelLike>;
  };
}
