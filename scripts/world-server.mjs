import { mkdirSync } from "node:fs";
import { join } from "node:path";
import { buildServer } from "../apps/world/server/app.js";
import { dataDirectory } from "./lib/paths.mjs";

/*
 * 内置的小世界（apps/world，第三方 MIT 项目）由我们自己拉起：
 * - 存档放到 %LOCALAPPDATA%/XDerChatBot/world，不写进仓库；
 * - 只监听 127.0.0.1，外部由 scripts/world-proxy.mjs 转成 https 再嵌进聊天；
 * - 不改它的源码，升级时整目录替换即可。
 */
const port = Number(process.env.XDER_WORLD_SERVER_PORT ?? 5200);
const root = join(dataDirectory(), "world");
const assets = join(root, "town-assets");
mkdirSync(assets, { recursive: true });

const app = await buildServer({
  serveStatic: true,
  worldMode: true,
  logger: false,
  databasePath: join(root, "game.sqlite"),
  localAssetDir: assets,
  auth: { localAccess: true, issuer: `http://127.0.0.1:${port}` },
});

try {
  await app.listen({ host: "127.0.0.1", port });
  process.stdout.write(`[world] 世界服务 http://127.0.0.1:${port}/ 存档 ${root}\n`);
} catch (error) {
  process.stderr.write(`[world] 启动失败：${error?.message ?? error}\n`);
  process.exitCode = 1;
}
