/**
 * 验证页入口：读取 descriptor → 加载模型 → 舞台渲染 + 待机 + 表情 + 焦点 + 销毁。
 *
 * 这个文件是 demo 专用，不属于包的 API。它把内部状态挂在 window.__live2dStage 上，
 * 方便用 Playwright 断言（status / stats / error）。
 */

import type { CharacterModelErrorSummary } from "../src/errors.js";
import { describeError } from "../src/errors.js";
import type { LoadedCharacterModel } from "../src/loadModel.js";
import { loadCharacterModelFromUrl } from "../src/loadModel.js";
import { loadRuntimeFromScripts } from "../src/runtime.js";
import type { IdleMode, Live2DStageStats } from "../src/stage.js";
import { Live2DStage } from "../src/stage.js";

type DemoStatus = "idle" | "loading" | "ready" | "error" | "disposed";

export interface DemoApi {
  status: DemoStatus;
  error: CharacterModelErrorSummary | null;
  warnings: string[];
  log: string[];
  idle: IdleMode | null;
  stage: Live2DStage | null;
  loaded: LoadedCharacterModel | null;
  stats(): Live2DStageStats | null;
}

const params = new URLSearchParams(globalThis.location.search);

function byId<T extends HTMLElement>(id: string): T {
  const node = document.getElementById(id);
  if (!node) throw new Error(`页面缺少 #${id} 节点`);
  return node as T;
}

const stageHost = byId<HTMLDivElement>("stage");
const statusNode = byId<HTMLSpanElement>("status");
const errorNode = byId<HTMLDivElement>("error");
const metaNode = byId<HTMLDListElement>("meta");
const statsNode = byId<HTMLDListElement>("stats");
const logNode = byId<HTMLPreElement>("log");
const attributionNode = byId<HTMLDivElement>("attribution");
const idleButton = byId<HTMLButtonElement>("btn-idle");
const resetExpressionButton = byId<HTMLButtonElement>("btn-reset-expression");
const expressionSelect = byId<HTMLSelectElement>("select-expression");
const disposeButton = byId<HTMLButtonElement>("btn-dispose");
const focusHeadButton = byId<HTMLButtonElement>("btn-focus-head");
const focusLeftButton = byId<HTMLButtonElement>("btn-focus-left");
const focusCenterButton = byId<HTMLButtonElement>("btn-focus-center");
const focusRightButton = byId<HTMLButtonElement>("btn-focus-right");

const api: DemoApi = {
  status: "idle",
  error: null,
  warnings: [],
  log: [],
  idle: null,
  stage: null,
  loaded: null,
  stats: () => api.stage?.stats ?? null,
};

(globalThis as { __live2dStage?: DemoApi }).__live2dStage = api;

function log(message: string): void {
  const line = `${new Date().toLocaleTimeString()} · ${message}`;
  api.log.push(line);
  logNode.textContent = api.log.join("\n");
  logNode.scrollTop = logNode.scrollHeight;
}

function setStatus(text: string, status: DemoStatus): void {
  api.status = status;
  statusNode.textContent = `状态：${text}`;
}

function showError(summary: CharacterModelErrorSummary): void {
  api.error = summary;
  errorNode.style.display = "block";
  errorNode.textContent = `[${summary.code}] ${summary.message}\n建议：${summary.hint}`;
  setStatus("失败", "error");
  log(`错误 ${summary.code}：${summary.message}`);
}

function fillList(node: HTMLDListElement, entries: readonly (readonly [string, string])[]): void {
  node.textContent = "";
  for (const [label, value] of entries) {
    const dt = document.createElement("dt");
    dt.textContent = label;
    const dd = document.createElement("dd");
    dd.textContent = value;
    node.append(dt, dd);
  }
}

function renderAttribution(loaded: LoadedCharacterModel): void {
  attributionNode.textContent = "";
  const text = document.createElement("span");
  text.textContent = `署名：${loaded.attribution.text}`;
  attributionNode.append(text);
  if (loaded.attribution.required) {
    const badge = document.createElement("span");
    badge.className = "badge";
    badge.textContent = "不可再分发 · 仅本机加载";
    attributionNode.append(badge);
  }
  if (loaded.attribution.note) {
    const note = document.createElement("span");
    note.textContent = loaded.attribution.note;
    attributionNode.append(note);
  }
}

function renderMeta(loaded: LoadedCharacterModel): void {
  fillList(metaNode, [
    ["id", loaded.descriptor.id],
    ["名称", loaded.descriptor.name],
    ["授权", loaded.attribution.licenseText],
    ["可再分发", loaded.attribution.redistributable ? "是" : "否"],
    ["根目录", loaded.baseUrl],
    ["清单", loaded.descriptor.manifest],
    ["待机组", loaded.idleGroup ?? "（无动作）"],
    ["动作组", loaded.motionGroups.map((group) => `${group.name}×${group.count}`).join("、") || "—"],
    ["表情", `${loaded.expressions.filter((item) => item.available).length}/${loaded.expressions.length}`],
    ["告警", loaded.warnings.length ? `${loaded.warnings.length} 条（见日志）` : "无"],
  ]);
}

function renderStats(): void {
  const stats = api.stats();
  if (!stats) {
    fillList(statsNode, [["—", "—"]]);
    return;
  }
  fillList(statsNode, [
    ["帧数", String(stats.frames)],
    ["fps", String(stats.fps)],
    ["待机", stats.idleMode + (stats.idleGroup ? ` (${stats.idleGroup})` : "")],
    ["表情", stats.expression ?? "默认"],
    ["画布", `${stats.width}×${stats.height}`],
    ["已销毁", stats.disposed ? "是" : "否"],
    ["最后错误", stats.lastError ?? "无"],
  ]);
}

function setControlsEnabled(enabled: boolean): void {
  for (const button of [idleButton, resetExpressionButton, disposeButton, focusHeadButton, focusLeftButton, focusCenterButton, focusRightButton]) {
    button.disabled = !enabled;
  }
  expressionSelect.disabled = !enabled;
}

function fillExpressionSelect(loaded: LoadedCharacterModel): void {
  expressionSelect.textContent = "";
  const available = loaded.expressions.filter((item) => item.available);
  if (available.length === 0) {
    const option = document.createElement("option");
    option.textContent = "（没有可用表情）";
    expressionSelect.append(option);
    expressionSelect.disabled = true;
    return;
  }
  for (const item of available) {
    const option = document.createElement("option");
    option.value = item.name;
    option.textContent = item.name;
    expressionSelect.append(option);
  }
}

function emptyState(title: string, html: string): void {
  errorNode.style.display = "block";
  errorNode.textContent = title;
  metaNode.textContent = "";
  const dt = document.createElement("dt");
  dt.textContent = "说明";
  const dd = document.createElement("dd");
  dd.className = "empty";
  dd.innerHTML = html;
  metaNode.append(dt, dd);
}

async function boot(): Promise<void> {
  const descriptorUrl = params.get("descriptor");
  if (!descriptorUrl) {
    setStatus("缺少 ?descriptor=", "error");
    emptyState(
      "缺少 ?descriptor= 参数",
      "用法：<code>?descriptor=/descriptors/arch-chan.descriptor.json&amp;root=/models/arch-chan/</code>" +
        "<br />描述文件写法见 packages/live2d-stage/src/descriptor.example.json。",
    );
    return;
  }

  setStatus("加载运行时", "loading");
  const runtime = await loadRuntimeFromScripts({
    core: params.get("core") ?? undefined,
    pixi: params.get("pixi") ?? undefined,
    live2d: params.get("live2d") ?? undefined,
  });
  log("pixi + pixi-live2d-display + Cubism Core 就绪");

  setStatus("加载模型", "loading");
  const loaded = await loadCharacterModelFromUrl(descriptorUrl, {
    usage: "local",
    runtime,
    baseUrlOverride: params.get("root") ?? undefined,
  });
  api.loaded = loaded;
  api.warnings = [...loaded.warnings];
  for (const warning of loaded.warnings) log(`告警：${warning}`);
  renderMeta(loaded);
  renderAttribution(loaded);
  fillExpressionSelect(loaded);

  const stage = new Live2DStage({
    runtime,
    model: loaded.model,
    expressions: loaded.expressions,
    idleGroup: loaded.idleGroup,
    maxFps: 60,
    respectReducedMotion: params.get("motion") !== "on",
    onLog: log,
    onError: (error) => log(`运行时错误：${describeError(error).message}`),
  });
  api.stage = stage;
  await stage.mount(stageHost);
  api.idle = await stage.playIdle();
  log(`待机方式：${api.idle}`);

  setControlsEnabled(true);
  if (loaded.expressions.filter((item) => item.available).length === 0) expressionSelect.disabled = true;
  setStatus("就绪", "ready");
  renderStats();
  globalThis.setInterval(renderStats, 500);
}

function bindControls(): void {
  idleButton.addEventListener("click", () => {
    void api.stage?.playIdle().then((mode) => log(`待机方式：${mode}`));
  });
  expressionSelect.addEventListener("change", () => {
    const name = expressionSelect.value;
    void api.stage
      ?.setExpression(name)
      .then(() => log(`表情：${name}`))
      .catch((error: unknown) => log(`设置表情失败：${describeError(error).message}`));
  });
  resetExpressionButton.addEventListener("click", () => {
    void api.stage?.setExpression(null).then(() => log("表情已恢复默认"));
  });
  focusHeadButton.addEventListener("click", () => api.stage?.focus(0.5, 0.2));
  focusLeftButton.addEventListener("click", () => api.stage?.focus(0.1, 0.5));
  focusCenterButton.addEventListener("click", () => api.stage?.focus(0.5, 0.5));
  focusRightButton.addEventListener("click", () => api.stage?.focus(0.9, 0.5));
  disposeButton.addEventListener("click", () => {
    api.stage?.dispose();
    api.loaded?.dispose();
    setControlsEnabled(false);
    setStatus("已销毁", "disposed");
    log("舞台与模型已销毁");
  });
}

bindControls();

boot().catch((error: unknown) => {
  showError(describeError(error));
});
