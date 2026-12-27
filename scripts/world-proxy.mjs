import { createServer as createHttps } from "node:https";
import { request as httpRequest } from "node:http";
import { readFileSync } from "node:fs";
import { join } from "node:path";
import { certificateDirectory } from "./lib/paths.mjs";

/*
 * 小世界（dafeiyu-room）是一个独立服务，默认跑在 http://127.0.0.1:5200。
 * 我们的页面是 https，直接嵌 http 的 iframe 会被浏览器当混合内容拦掉，
 * 所以这里用同一张开发证书在 5202 上做一层整站反向代理：
 * 页面的绝对路径 /api、/mcp 和 WebSocket 都能原样穿过去。
 *
 * 端口可用 XDER_WORLD_PORT 覆盖，上游用 XDER_WORLD_TARGET 覆盖。
 */
const port = Number(process.env.XDER_WORLD_PORT ?? 5202);
const target = new URL(process.env.XDER_WORLD_TARGET ?? "http://127.0.0.1:5200");
const certificates = certificateDirectory();
const tls = {
  key: readFileSync(join(certificates, "server.key")),
  cert: readFileSync(join(certificates, "server.crt")),
};

/** 供前端判断世界服务是否在线；跨端口读取，所以要带 CORS。 */
function upstreamAlive() {
  return new Promise((resolve) => {
    const probe = httpRequest(
      { host: target.hostname, port: target.port, path: "/", method: "HEAD", timeout: 1200 },
      (response) => {
        response.resume();
        resolve((response.statusCode ?? 500) < 500);
      },
    );
    probe.on("error", () => resolve(false));
    probe.on("timeout", () => { probe.destroy(); resolve(false); });
    probe.end();
  });
}

const server = createHttps(tls, (request, response) => {
  // 客户端随时可能关掉页面：这类断开不能让进程整个挂掉。
  request.socket.on("error", () => {});
  response.on("error", () => request.destroy());
  request.on("error", () => response.destroy());
  if ((request.url ?? "").startsWith("/__world/health")) {
    void upstreamAlive().then((up) => {
      response.writeHead(200, {
        "content-type": "application/json; charset=utf-8",
        "access-control-allow-origin": "*",
        "cache-control": "no-store",
      });
      response.end(JSON.stringify({ up }));
    });
    return;
  }
  const upstream = httpRequest(
    {
      host: target.hostname,
      port: target.port,
      path: request.url,
      method: request.method,
      headers: { ...request.headers, host: target.host },
    },
    (upstreamResponse) => {
      response.writeHead(upstreamResponse.statusCode ?? 502, upstreamResponse.headers);
      upstreamResponse.pipe(response);
    },
  );
  upstream.on("error", () => {
    if (response.headersSent) { response.destroy(); return; }
    response.writeHead(502, { "content-type": "text/plain; charset=utf-8" });
    response.end("小世界服务未启动");
  });
  request.pipe(upstream);
});

server.on("clientError", (_error, socket) => { if (socket.writable) socket.end("HTTP/1.1 400 Bad Request\r\n\r\n"); });

server.on("upgrade", (request, socket, head) => {
  socket.on("error", () => socket.destroy());
  const upstream = httpRequest({
    host: target.hostname,
    port: target.port,
    path: request.url,
    method: request.method,
    headers: { ...request.headers, host: target.host },
  });
  upstream.on("upgrade", (upstreamResponse, upstreamSocket, upstreamHead) => {
    const headers = Object.entries(upstreamResponse.headers)
      .map(([name, value]) => `${name}: ${value}`)
      .join("\r\n");
    socket.write(`HTTP/1.1 101 Switching Protocols\r\n${headers}\r\n\r\n`);
    if (upstreamHead?.length) socket.write(upstreamHead);
    upstreamSocket.pipe(socket);
    socket.pipe(upstreamSocket);
    upstreamSocket.on("error", () => socket.destroy());
    socket.on("close", () => upstreamSocket.destroy());
  });
  upstream.on("error", () => socket.destroy());
  if (head?.length) upstream.write(head);
  upstream.end();
});

server.listen(port, "127.0.0.1", () => {
  process.stdout.write(`[world] https://127.0.0.1:${port}/ -> ${target.href}\n`);
});
