import {
  apiPrefix,
  ErrorSchema,
  OkSchema,
  PluginCatalogSchema,
  PluginLogsSchema,
  ToolApprovalListSchema,
  type PluginCatalog,
  type PluginLogs,
} from "@xder/contracts";
import { Check } from "typebox/value";
import type { Static, TSchema } from "typebox";
import { DEFAULT_CHARACTER_ID } from "./scope";

async function pluginRequest<Schema extends TSchema>(
  path: string,
  schema: Schema,
  init?: RequestInit,
): Promise<Static<Schema>> {
  let response: Response;
  try {
    response = await fetch(`${apiPrefix}${path}`, {
      cache: "no-store",
      ...init,
    });
  } catch (error) {
    if (init?.signal?.aborted) throw error;
    throw new Error("无法连接本地服务，请检查服务是否已启动。");
  }
  const value: unknown = await response.json().catch(() => undefined);
  if (!response.ok) {
    throw new Error(
      Check(ErrorSchema, value)
        ? value.error
        : `请求失败（${response.status}）。`,
    );
  }
  if (!Check(schema, value)) throw new Error("服务返回了无法识别的插件数据。");
  return value as Static<Schema>;
}

const base = (characterId: string, pluginId?: string) =>
  `/characters/${encodeURIComponent(characterId)}/plugins${pluginId ? `/${encodeURIComponent(pluginId)}` : ""}`;

export const pluginCatalogKey = (characterId = DEFAULT_CHARACTER_ID) =>
  ["character-plugins", characterId] as const;

export const pluginApi = {
  catalog: (
    characterId = DEFAULT_CHARACTER_ID,
    signal?: AbortSignal,
  ): Promise<PluginCatalog> =>
    pluginRequest(base(characterId), PluginCatalogSchema, { signal }),
  install: (
    pluginId: string,
    characterId = DEFAULT_CHARACTER_ID,
  ): Promise<PluginCatalog> =>
    pluginRequest(
      `${base(characterId, pluginId)}/install`,
      PluginCatalogSchema,
      { method: "POST", redirect: "error" },
    ),
  uninstall: (
    pluginId: string,
    characterId = DEFAULT_CHARACTER_ID,
  ): Promise<PluginCatalog> =>
    pluginRequest(
      `${base(characterId, pluginId)}/uninstall`,
      PluginCatalogSchema,
      { method: "POST", redirect: "error" },
    ),
  setEnabled: (
    pluginId: string,
    enabled: boolean,
    characterId = DEFAULT_CHARACTER_ID,
  ): Promise<PluginCatalog> =>
    pluginRequest(
      `${base(characterId, pluginId)}/enabled`,
      PluginCatalogSchema,
      {
        method: "PUT",
        headers: { "Content-Type": "application/json" },
        body: JSON.stringify({ enabled }),
        redirect: "error",
      },
    ),
  updateConfig: (
    pluginId: string,
    config: Record<string, unknown>,
    characterId = DEFAULT_CHARACTER_ID,
  ): Promise<PluginCatalog> =>
    pluginRequest(
      `${base(characterId, pluginId)}/config`,
      PluginCatalogSchema,
      {
        method: "PUT",
        headers: { "Content-Type": "application/json" },
        body: JSON.stringify({ config }),
        redirect: "error",
      },
    ),
  logs: (
    pluginId: string,
    limit = 100,
    characterId = DEFAULT_CHARACTER_ID,
  ): Promise<PluginLogs> =>
    pluginRequest(
      `${base(characterId, pluginId)}/logs?limit=${limit}`,
      PluginLogsSchema,
    ),
  approvals: (characterId = DEFAULT_CHARACTER_ID, signal?: AbortSignal) =>
    pluginRequest(
      `/characters/${encodeURIComponent(characterId)}/approvals`,
      ToolApprovalListSchema,
      { signal },
    ),
  decideApproval: (
    id: string,
    decision: "approve" | "deny",
    characterId = DEFAULT_CHARACTER_ID,
  ) =>
    pluginRequest(
      `/characters/${encodeURIComponent(characterId)}/approvals/${encodeURIComponent(id)}`,
      OkSchema,
      {
        method: "POST",
        headers: { "Content-Type": "application/json" },
        body: JSON.stringify({ decision }),
        redirect: "error",
      },
    ),
};
