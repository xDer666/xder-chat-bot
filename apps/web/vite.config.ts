import react from "@vitejs/plugin-react";
import { existsSync, readFileSync } from "node:fs";
import { homedir } from "node:os";
import { join } from "node:path";
import { fileURLToPath } from "node:url";
import { defineConfig } from "vite";

const loopbackOnly = ["0", "false"].includes(
  (process.env.XDER_LAN ?? "").trim().toLowerCase(),
);
const httpsDisabled = ["0", "false"].includes(
  (process.env.XDER_VITE_HTTPS ?? "").trim().toLowerCase(),
);

function certificateDirectory() {
  if (process.env.XDER_TLS_DIR) return process.env.XDER_TLS_DIR;
  const dataDir =
    process.env.XDER_DATA_DIR ??
    (process.platform === "win32"
      ? join(
          process.env.LOCALAPPDATA ?? join(homedir(), "AppData", "Local"),
          "XDerChatBot",
        )
      : process.platform === "darwin"
        ? join(homedir(), "Library", "Application Support", "XDerChatBot")
        : join(
            process.env.XDG_DATA_HOME ?? join(homedir(), ".local", "share"),
            "xder-chat-bot",
          ));
  return join(dataDir, "certs");
}

function loadHttps() {
  if (httpsDisabled) return undefined;
  const directory = certificateDirectory();
  const keyPath = join(directory, "server.key");
  const certPath = join(directory, "server.crt");
  if (!existsSync(keyPath) || !existsSync(certPath)) return undefined;
  return { key: readFileSync(keyPath), cert: readFileSync(certPath) };
}

const https = loadHttps();
const contractsSource = fileURLToPath(
  new URL("../../packages/contracts/src/index.ts", import.meta.url),
);

export default defineConfig({
  plugins: [react()],
  // Use the workspace source in dev/build so shared schema changes are never
  // hidden behind a stale packages/contracts/dist artifact.
  resolve: { alias: { "@xder/contracts": contractsSource } },
  // Vite installed dependencies are disposable; keep its optimizer cache outside the workspace on this host.
  cacheDir: process.env.XDER_VITE_CACHE_DIR,
  server: {
    // LAN access is the default; XDER_LAN=0 restricts the dev server to loopback.
    host: loopbackOnly ? "127.0.0.1" : "0.0.0.0",
    port: 4311,
    strictPort: true,
    ...(https ? { https } : {}),
    proxy: {
      "/api": {
        target: "http://127.0.0.1:4310",
        changeOrigin: false,
        ws: true,
      },
    },
  },
});
