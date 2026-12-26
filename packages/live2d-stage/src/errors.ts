/** 模型加载 / 舞台运行可能抛出的错误码。UI 与日志可以据此给出可操作提示。 */
export type CharacterModelErrorCode =
  // 描述文件本身
  | "E_DESCRIPTOR_INVALID"
  | "E_DESCRIPTOR_FETCH"
  // 授权与署名
  | "E_LICENSE_MISSING"
  | "E_ATTRIBUTION_MISSING"
  | "E_LICENSE_NOT_REDISTRIBUTABLE"
  // 路径与资产
  | "E_ROOT_PATH_MISSING"
  | "E_ROOT_PATH_NOT_SERVABLE"
  | "E_MODEL_ROOT_MISSING"
  | "E_MANIFEST_MISSING"
  | "E_MANIFEST_INVALID"
  | "E_MOC3_MISSING"
  | "E_TEXTURE_MISSING"
  // 运行时
  | "E_CUBISM_CORE_MISSING"
  | "E_RUNTIME_MISSING"
  | "E_MODEL_LOAD_FAILED"
  // 舞台生命周期
  | "E_STAGE_ALREADY_MOUNTED"
  | "E_STAGE_NOT_MOUNTED"
  | "E_STAGE_DISPOSED"
  // 表情与待机
  | "E_EXPRESSION_UNKNOWN"
  | "E_EXPRESSION_UNAVAILABLE"
  | "E_EXPRESSION_FAILED";

/** 每个错误码的默认修复建议；调用方可以用 hint 覆盖。 */
const DEFAULT_HINTS: Record<CharacterModelErrorCode, string> = {
  E_DESCRIPTOR_INVALID: "检查 descriptor 的字段名与类型，可对照 src/descriptor.example.json。",
  E_DESCRIPTOR_FETCH: "确认 descriptor 的 URL 可访问，或直接把已解析的描述对象传给 loadCharacterModel。",
  E_LICENSE_MISSING: "补上 license 字段：SPDX 标识（如 \"CC0-1.0\"）或自定义授权文本。",
  E_ATTRIBUTION_MISSING: "补上 attribution.author / attribution.source；不可再分发的模型还必须补 attribution.url。",
  E_LICENSE_NOT_REDISTRIBUTABLE: "该模型只允许本机加载：把 usage 改为 'local'，或换成可再分发的模型再打包分发。",
  E_ROOT_PATH_MISSING: "rootPath 为空：填写模型目录的本机绝对路径或 http(s) 基址。",
  E_ROOT_PATH_NOT_SERVABLE:
    "浏览器读不到本机绝对路径。请在桌面壳或本地服务里把该目录映射成 URL（descriptor.serveUrl 或 loadCharacterModel 的 pathToUrl 选项）。",
  E_MODEL_ROOT_MISSING: "模型目录不在预期位置：确认路径存在，且服务端允许访问该目录。",
  E_MANIFEST_MISSING: "model3.json 找不到：检查 manifest 字段与实际文件名（含空格、中文、大小写）。",
  E_MANIFEST_INVALID: "model3.json 不是合法 JSON，或缺少 FileReferences.Moc：用 Cubism Viewer 重新导出模型。",
  E_MOC3_MISSING: "moc3 缺失：FileReferences.Moc 指向的文件不存在，或服务端返回了 HTML 错误页。",
  E_TEXTURE_MISSING: "贴图缺失：FileReferences.Textures 列出的 PNG 必须全部存在，且路径大小写一致。",
  E_CUBISM_CORE_MISSING:
    "需要先加载 Live2D Cubism Core（官方地址 https://cubism.live2d.com/sdk-web/cubismcore/live2dcubismcore.min.js），且必须在 pixi-live2d-display 之前。",
  E_RUNTIME_MISSING: "页面里缺少 pixi.js 或 pixi-live2d-display：用 loadRuntimeFromScripts 注入，或由宿主传入 runtime。",
  E_MODEL_LOAD_FAILED: "pixi-live2d-display 加载失败：先看 detail.reason，多半是 moc3/贴图损坏或版本不匹配（需要 moc3 v3+ 与 Cubism 4）。",
  E_STAGE_ALREADY_MOUNTED: "同一个舞台只能挂载一次：先 dispose() 再 mount()，或新建一个 Live2DStage。",
  E_STAGE_NOT_MOUNTED: "先 mount(container) 再调用渲染相关方法。",
  E_STAGE_DISPOSED: "舞台已销毁：dispose() 之后不能复用，请重新创建。",
  E_EXPRESSION_UNKNOWN: "该模型没有这个表情：从 loadCharacterModel 返回的 expressions 里取可用名字。",
  E_EXPRESSION_UNAVAILABLE: "表情文件缺失：descriptor/manifest 引用了不存在或加载失败的 exp3.json。",
  E_EXPRESSION_FAILED: "设置表情失败：检查 exp3.json 与模型参数是否匹配。",
};

export interface CharacterModelErrorOptions {
  /** 覆盖默认修复建议。 */
  hint?: string;
  /** 结构化上下文，便于日志与调试（不要放模型文件本身）。 */
  detail?: Record<string, unknown>;
  /** 原始错误。 */
  cause?: unknown;
}

/** 本包所有可预期失败的统一错误类型：带错误码 + 中文说明 + 修复建议。 */
export class CharacterModelError extends Error {
  readonly code: CharacterModelErrorCode;
  readonly hint: string;
  readonly detail: Record<string, unknown> | undefined;

  constructor(code: CharacterModelErrorCode, message: string, options: CharacterModelErrorOptions = {}) {
    super(message, options.cause === undefined ? undefined : { cause: options.cause });
    this.name = "CharacterModelError";
    this.code = code;
    this.hint = options.hint ?? DEFAULT_HINTS[code];
    this.detail = options.detail;
  }
}

export function isCharacterModelError(value: unknown): value is CharacterModelError {
  return value instanceof CharacterModelError;
}

/** 给 UI 用的扁平化错误信息。 */
export interface CharacterModelErrorSummary {
  code: CharacterModelErrorCode | "E_UNKNOWN";
  message: string;
  hint: string;
  detail?: Record<string, unknown>;
}

/** 把任意异常收敛成可展示的中文错误摘要。 */
export function describeError(error: unknown): CharacterModelErrorSummary {
  if (isCharacterModelError(error)) {
    return { code: error.code, message: error.message, hint: error.hint, detail: error.detail };
  }
  if (error instanceof Error) {
    return {
      code: "E_UNKNOWN",
      message: error.message,
      hint: "未预期的错误，先看浏览器控制台的堆栈。",
    };
  }
  return { code: "E_UNKNOWN", message: String(error), hint: "未预期的错误，先看浏览器控制台的堆栈。" };
}
