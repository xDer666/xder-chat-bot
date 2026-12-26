import { spawnSync } from "node:child_process";
import { mkdirSync, mkdtempSync, rmSync } from "node:fs";
import { tmpdir } from "node:os";
import { join } from "node:path";
import { fileURLToPath } from "node:url";

const parent = process.env.XDER_TEST_TMP ?? tmpdir();
mkdirSync(parent, { recursive: true });
const directory = mkdtempSync(join(parent, "xder-e2e-"));
const cli = fileURLToPath(
  new URL("../node_modules/@playwright/test/cli.js", import.meta.url),
);
let failed = true;
try {
  const result = spawnSync(
    process.execPath,
    [cli, "test", ...process.argv.slice(2)],
    {
      stdio: "inherit",
      env: {
        ...process.env,
        TEMP: parent,
        TMP: parent,
        TMPDIR: parent,
        XDER_TEST_RUN_DIR: directory,
      },
    },
  );
  if (result.error) throw result.error;
  process.exitCode = result.status ?? 1;
  failed = process.exitCode !== 0;
} finally {
  if (failed)
    process.stderr.write(`浏览器测试现场：${directory}
`);
  else rmSync(directory, { recursive: true, force: true, maxRetries: 3 });
}
