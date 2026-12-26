#!/usr/bin/env node
/**
 * demo 用的零依赖本地服务（开发工具，不进任何产线路径）。
 *
 * 它做的事正好是 README §7 里「把本机模型目录映射成网页可访问地址」的参考实现：
 *   1. /descriptors/<id>.descriptor.json → 读 %LOCALAPPDATA%\XDerChatBot\models\<id>.descriptor.json，
 *      并在返回时注入 serveUrl: "/models/<id>/"（描述文件本身不用改）；
 *   2. /models/<id>/… → 按描述文件里的 rootPath 读本机模型文件（只读）；
 *   3. /demo/… → 构建后的验证页。
 *
 * 只绑定 127.0.0.1：模型可能禁止再分发，绝不能把它暴露到局域网。
 *
 * 用法：
 *   node demo/serve.mjs [--port 4319] [--models <描述文件目录>] [--demo <demo 目录>]
 */
import { createReadStream } from "node:fs";
import { readFile, stat } from "node:fs/promises";
import { createServer } from "node:http";
import path from "node:path";
import { fileURLToPath } from "node:url";

const here = path.dirname(fileURLToPath(import.meta.url));

function readFlag(name, fallback) {
  const index = process.argv.indexOf(`--${name}`);
  return index >= 0 && process.argv[index + 1] ? process.argv[index + 1] : fallback;
}

const localAppData = process.env.LOCALAPPDATA || path.join(process.env.USERPROFILE || ".", "AppData", "Local");
const modelsDir = path.resolve(readFlag("models", path.join(localAppData, "XDerChatBot", "models")));
const demoDir = path.resolve(readFlag("demo", here));
const port = Number(readFlag("port", "4319"));

const MIME = {
  ".html": "text/html; charset=utf-8",
  ".js": "text/javascript; charset=utf-8",
  ".json": "application/json; charset=utf-8",
  ".map": "application/json; charset=utf-8",
  ".css": "text/css; charset=utf-8",
  ".png": "image/png",
  ".jpg": "image/jpeg",
  ".txt": "text/plain; charset=utf-8",
};

function safeJoin(baseDir, rel) {
  const cleaned = rel.replace(/^[/\\]+/, "");
  const base = path.resolve(baseDir);
  const absolute = path.resolve(base, cleaned);
  if (absolute !== base && !absolute.startsWith(base + path.sep)) return null;
  return absolute;
}

function expandPath(value) {
  return value
    .replace(/%([A-Za-z_][A-Za-z0-9_]*)%/g, (match, name) => process.env[name] ?? match)
    .replace(/^~(?=$|[/\\])/, process.env.USERPROFILE || process.env.HOME || "~");
}

async function readDescriptor(id) {
  const file = safeJoin(modelsDir, `${id}.descriptor.json`);
  if (!file) return null;
  const text = await readFile(file, "utf8");
  const descriptor = JSON.parse(text);
  // 关键一步：由「知道本机路径的一方」补上网页可达的基址
  descriptor.serveUrl = `/models/${encodeURIComponent(id)}/`;
  return descriptor;
}

async function listDescriptors() {
  const names = await readdirSafe(modelsDir);
  return names.filter((name) => name.endsWith(".descriptor.json")).map((name) => name.replace(/\.descriptor\.json$/, ""));
}

async function readdirSafe(dir) {
  try {
    const { readdir } = await import("node:fs/promises");
    return await readdir(dir);
  } catch {
    return [];
  }
}

async function serveFile(request, response, file) {
  let info;
  try {
    info = await stat(file);
  } catch {
    response.writeHead(404, { "content-type": "text/plain; charset=utf-8" }).end("not found");
    return;
  }
  if (!info.isFile()) {
    response.writeHead(404, { "content-type": "text/plain; charset=utf-8" }).end("not found");
    return;
  }
  const type = MIME[path.extname(file).toLowerCase()] || "application/octet-stream";
  response.writeHead(200, { "content-type": type, "content-length": String(info.size), "cache-control": "no-store" });
  if (request.method === "HEAD") {
    response.end();
    return;
  }
  createReadStream(file).pipe(response);
}

function sendJson(response, data) {
  const body = JSON.stringify(data, null, 2);
  response.writeHead(200, { "content-type": "application/json; charset=utf-8", "cache-control": "no-store" });
  response.end(body);
}

const server = createServer((request, response) => {
  handle(request, response).catch((error) => {
    response.writeHead(500, { "content-type": "text/plain; charset=utf-8" });
    response.end(`internal error: ${error}`);
  });
});

async function handle(request, response) {
  if (request.method !== "GET" && request.method !== "HEAD") {
    response.writeHead(405).end();
    return;
  }
  const pathname = decodeURIComponent((request.url || "/").split("?")[0] || "/");

  if (pathname === "/") {
    response.writeHead(302, { location: "/demo/index.html" }).end();
    return;
  }

  if (pathname === "/descriptors") {
    sendJson(response, { modelsDir, descriptors: await listDescriptors() });
    return;
  }

  if (pathname.startsWith("/descriptors/")) {
    const id = pathname.slice("/descriptors/".length).replace(/\.descriptor\.json$/, "");
    try {
      const descriptor = await readDescriptor(id);
      if (!descriptor) throw new Error("not found");
      sendJson(response, descriptor);
    } catch {
      response.writeHead(404, { "content-type": "text/plain; charset=utf-8" }).end("descriptor not found");
    }
    return;
  }

  if (pathname.startsWith("/models/")) {
    const rest = pathname.slice("/models/".length);
    const slash = rest.indexOf("/");
    const id = slash === -1 ? rest : rest.slice(0, slash);
    const rel = slash === -1 ? "" : rest.slice(slash + 1);
    let descriptor;
    try {
      descriptor = await readDescriptor(id);
    } catch {
      response.writeHead(404, { "content-type": "text/plain; charset=utf-8" }).end("model not found");
      return;
    }
    if (!descriptor || !rel) {
      response.writeHead(404, { "content-type": "text/plain; charset=utf-8" }).end("model not found");
      return;
    }
    const file = safeJoin(expandPath(String(descriptor.rootPath)), rel);
    if (!file) {
      response.writeHead(400).end("bad path");
      return;
    }
    await serveFile(request, response, file);
    return;
  }

  const file = safeJoin(demoDir, pathname.replace(/^\/demo\/?/, ""));
  if (!file) {
    response.writeHead(400).end("bad path");
    return;
  }
  await serveFile(request, response, file);
}

server.listen(port, "127.0.0.1", async () => {
  const descriptors = await listDescriptors();
  console.log(`live2d-stage demo: http://127.0.0.1:${port}/demo/index.html`);
  console.log(`描述文件目录: ${modelsDir}`);
  if (descriptors.length === 0) {
    console.log("还没有描述文件：把 <id>.descriptor.json 放进上面的目录（参考 src/descriptor.example.json）。");
  } else {
    for (const id of descriptors) {
      console.log(`  ?descriptor=/descriptors/${id}.descriptor.json`);
    }
  }
});
