import { apiPrefix } from "@xder/contracts";
import { DEFAULT_CHARACTER_ID } from "./plugins/scope";

export interface SystemPromptSettings {
  characterId: string;
  corePrompt: string;
  bubblePrompt: string;
  defaults: { corePrompt: string; bubblePrompt: string };
  customized: boolean;
  updatedAt?: string;
  maxCoreChars: number;
  maxBubbleChars: number;
}

const path = (characterId: string) => `${apiPrefix}/characters/${encodeURIComponent(characterId)}/system-prompts`;

function isSettings(value: unknown): value is SystemPromptSettings {
  if (!value || typeof value !== "object") return false;
  const v = value as Record<string, unknown>;
  const d = v.defaults as Record<string, unknown> | undefined;
  return typeof v.corePrompt === "string" && typeof v.bubblePrompt === "string" &&
    !!d && typeof d.corePrompt === "string" && typeof d.bubblePrompt === "string" &&
    typeof v.customized === "boolean" && typeof v.maxCoreChars === "number" && typeof v.maxBubbleChars === "number";
}

async function readError(response: Response) {
  try {
    const body = (await response.json()) as { error?: unknown };
    if (typeof body.error === "string") return response.status === 400 ? `输入有误：${body.error}` : body.error;
  } catch { /* use status */ }
  return `请求失败（${response.status}）`;
}

async function request(characterId: string, init: RequestInit): Promise<SystemPromptSettings> {
  const response = await fetch(path(characterId), { cache: "no-store", ...init });
  if (!response.ok) throw new Error(await readError(response));
  const value: unknown = await response.json();
  if (!isSettings(value)) throw new Error("服务返回了无法识别的系统提示词设置。");
  return value;
}

/**
 * 人物默认指向 DEFAULT_CHARACTER_ID；插件面板拿到的是宿主传进来的 characterId，
 * 所以两条接口都接受显式人物，避免面板给别人改设置。
 */
export const systemPromptsApi = {
  get: (signal: AbortSignal, characterId = DEFAULT_CHARACTER_ID) => request(characterId, { signal }),
  save: (corePrompt: string, bubblePrompt: string, characterId = DEFAULT_CHARACTER_ID) =>
    request(characterId, { method: "PUT", headers: { "Content-Type": "application/json" }, body: JSON.stringify({ corePrompt, bubblePrompt }) }),
};
