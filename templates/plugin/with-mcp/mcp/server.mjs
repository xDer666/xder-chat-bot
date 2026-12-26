#!/usr/bin/env node
// 最小可跑的 stdio MCP 服务：JSON-RPC 2.0，一行一个 JSON（NDJSON），只依赖 Node 内置模块。
//
// 宿主当前的调用顺序：initialize -> notifications/initialized -> tools/list（可带 cursor 翻页）-> tools/call。
// 三条硬规则：
//   1) stdout 只能输出协议帧，一行一个 JSON，不能打 banner 或调试文本；
//   2) 日志写 stderr（宿主会丢弃子进程 stderr，本机手动运行调试时才看得到）；
//   3) 工具执行失败不要退出进程，用 isError:true 把原因交还给模型。
import { createInterface } from "node:readline";

const PROTOCOL = "2025-06-18";
const SERVER_NAME = "xder-example-mcp";
const SERVER_VERSION = "1.0.0";
// 宿主只在 minimalEnvironment 白名单之外额外传插件清单里声明的 env，读不到其它环境变量。
const GREETING = process.env.EXAMPLE_MCP_GREETING || "你好";

const TOOLS = [
  {
    name: "echo_text",
    description: "把传入的文本原样返回，用来验证 MCP 通道是否连通。",
    inputSchema: {
      type: "object",
      properties: { text: { type: "string", description: "要回显的文本" } },
      required: ["text"],
      additionalProperties: false,
    },
  },
  {
    name: "server_info",
    description: "返回服务名、版本、协议版本和宿主传进来的问候语，用来确认 env 已经生效。",
    inputSchema: { type: "object", properties: {}, additionalProperties: false },
  },
];

function log(event, fields) {
  process.stderr.write(JSON.stringify({ level: "info", event, fields: fields ?? {} }) + "\n");
}

function respond(id, result) {
  process.stdout.write(JSON.stringify({ jsonrpc: "2.0", id, result }) + "\n");
}

function respondError(id, code, message) {
  process.stdout.write(JSON.stringify({ jsonrpc: "2.0", id, error: { code, message } }) + "\n");
}

function callTool(name, args) {
  const input = args && typeof args === "object" ? args : {};
  if (name === "echo_text") {
    if (typeof input.text !== "string") throw new Error("参数 text 必须是字符串");
    return input.text;
  }
  if (name === "server_info") {
    return [
      "服务：" + SERVER_NAME,
      "版本：" + SERVER_VERSION,
      "协议：" + PROTOCOL,
      "问候：" + GREETING,
    ].join("\n");
  }
  throw new Error("未知工具：" + name);
}

function handle(message) {
  const { id, method, params = {} } = message;
  if (method === "initialize") {
    respond(id, {
      protocolVersion: PROTOCOL,
      capabilities: { tools: {} },
      serverInfo: { name: SERVER_NAME, version: SERVER_VERSION },
    });
    return;
  }
  if (method === "notifications/initialized") return;
  if (method === "ping") {
    respond(id, {});
    return;
  }
  if (method === "tools/list") {
    // 不分页就不要再返回 nextCursor；工具很多时可以返回 nextCursor 让宿主再请求一页。
    respond(id, { tools: TOOLS });
    return;
  }
  if (method === "tools/call") {
    try {
      const text = callTool(params.name, params.arguments);
      respond(id, { content: [{ type: "text", text }] });
    } catch (error) {
      respond(id, {
        content: [{ type: "text", text: "调用失败：" + (error?.message ?? String(error)) }],
        isError: true,
      });
    }
    return;
  }
  // 只有带 id 的请求才需要回错误；通知不需要回应。
  if (id !== undefined && id !== null) respondError(id, -32601, "method not found: " + method);
}

const lines = createInterface({ input: process.stdin, crlfDelay: Infinity });
lines.on("line", (line) => {
  const trimmed = line.trim();
  if (!trimmed) return;
  let message;
  try {
    message = JSON.parse(trimmed);
  } catch {
    log("frame.invalid_json", {});
    return;
  }
  if (!message || typeof message !== "object" || typeof message.method !== "string") return;
  try {
    handle(message);
  } catch (error) {
    log("handler.failed", { error: String(error?.message ?? error) });
    if (message.id !== undefined && message.id !== null) respondError(message.id, -32603, "internal error");
  }
});
lines.on("close", () => process.exit(0));

log("server.started", { pid: process.pid, node: process.version });
