import { defineConfig } from "@playwright/test"
import { existsSync } from "node:fs"

const baseURL = "http://127.0.0.1:9246"
const chrome = String.raw`C:\Program Files\Google\Chrome\Application\chrome.exe`
export default defineConfig({
  testDir: "./e2e",
  testMatch: "**/*.spec.ts",
  fullyParallel: true,
  workers: 2,
  retries: process.env.CI ? 1 : 0,
  reporter: "list",
  use: {
    baseURL,
    viewport: { width: 1120, height: 720 },
    colorScheme: "light",
    reducedMotion: "reduce",
    launchOptions: !process.env.CI && existsSync(chrome) ? { executablePath: chrome } : {},
    trace: "retain-on-failure",
    screenshot: "only-on-failure",
  },
  webServer: {
    command: "bun run dev --mode e2e --port 9246",
    url: baseURL,
    reuseExistingServer: false,
    timeout: 60000,
  },
})
