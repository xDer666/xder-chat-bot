import { defineConfig, devices } from "@playwright/test";
import { join } from "node:path";

const port = 44310;
const baseURL = `http://127.0.0.1:${port}`;
const browserPath = process.env.XDER_BROWSER_PATH;
const directory = process.env.XDER_TEST_RUN_DIR;
if (!directory)
  throw new Error("Use npm run test:e2e to supply an isolated data directory.");
export default defineConfig({
  testDir: "./tests/e2e",
  outputDir: join(directory, "artifacts"),
  workers: 1,
  reporter: "list",
  use: { baseURL, screenshot: "only-on-failure" },
  projects: [
    {
      name: "desktop",
      use: {
        ...devices["Desktop Chrome"],
        browserName: "chromium",
        viewport: { width: 1280, height: 800 },
        launchOptions: browserPath ? { executablePath: browserPath } : {},
      },
    },
    {
      name: "mobile",
      use: {
        ...devices["iPhone 13"],
        browserName: "webkit",
        viewport: { width: 375, height: 812 },
      },
    },
  ],
  webServer: {
    command: "node scripts/run-xder-go.mjs start",
    url: `${baseURL}/api/v1/status`,
    reuseExistingServer: false,
    env: {
      XDER_PORT: String(port),
      XDER_LAN: "0",
      XDER_HTTPS: "0",
      XDER_MODEL_MODE: "mock",
      XDER_DATA_DIR: join(directory, "db"),
    },
  },
});
