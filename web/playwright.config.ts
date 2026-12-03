import { defineConfig, devices } from "@playwright/test";
import { fileURLToPath } from "node:url";

const PORT = Number(process.env.TAO_E2E_PORT || 4173);
const BASE_URL = `http://127.0.0.1:${PORT}`;

export default defineConfig({
  testDir: "./e2e",
  fullyParallel: false,
  workers: 1,
  retries: 0,
  timeout: 30_000,
  expect: { timeout: 7_000 },
  reporter: [["list"]],
  outputDir: "./test-results/playwright",
  use: {
    baseURL: BASE_URL,
    trace: "retain-on-failure",
    video: "off",
    locale: "zh-CN",
  },
  projects: [
    {
      name: "desktop",
      use: { ...devices["Desktop Chrome"], viewport: { width: 1440, height: 900 } },
    },
    {
      name: "narrow",
      use: {
        ...devices["Desktop Chrome"],
        viewport: { width: 390, height: 844 },
        isMobile: false,
        hasTouch: true,
        deviceScaleFactor: 1,
      },
    },
  ],
  webServer: {
    // Built assets only: the same static bundle the Go service serves.
    command: `"${process.execPath}" "${fileURLToPath(new URL("./node_modules/vite/bin/vite.js", import.meta.url))}" preview --host 127.0.0.1 --port ${PORT} --strictPort`,
    url: BASE_URL,
    // A locally started preview server is reused; CI always builds its own.
    reuseExistingServer: !process.env.CI,
    timeout: 180_000,
  },
});
