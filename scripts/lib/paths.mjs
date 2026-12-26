import { homedir, networkInterfaces } from "node:os";
import { isAbsolute, join, resolve } from "node:path";

export function dataDirectory(env = process.env) {
  if (env.XDER_DATA_DIR !== undefined) {
    if (!isAbsolute(env.XDER_DATA_DIR))
      throw new Error("XDER_DATA_DIR must be an absolute path");
    return env.XDER_DATA_DIR;
  }
  if (process.platform === "win32") {
    const base = env.LOCALAPPDATA;
    return join(
      base && isAbsolute(base) ? base : join(homedir(), "AppData", "Local"),
      "XDerChatBot",
    );
  }
  if (process.platform === "darwin")
    return join(homedir(), "Library", "Application Support", "XDerChatBot");
  const base = env.XDG_DATA_HOME;
  return join(
    base && isAbsolute(base) ? base : join(homedir(), ".local", "share"),
    "xder-chat-bot",
  );
}

export function certificateDirectory(env = process.env) {
  if (env.XDER_TLS_DIR) return resolve(env.XDER_TLS_DIR);
  return join(dataDirectory(env), "certs");
}

export function lanAddresses() {
  const found = new Set();
  for (const entries of Object.values(networkInterfaces())) {
    for (const entry of entries ?? []) {
      if (entry.family === "IPv4" && !entry.internal) found.add(entry.address);
    }
  }
  return [...found].sort();
}
