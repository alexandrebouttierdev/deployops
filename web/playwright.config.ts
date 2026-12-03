import { defineConfig, devices } from "@playwright/test";

import { adminEmail, adminPassword, adminStorageState } from "./e2e/env";

// Tests navigateur des parcours critiques (`make test-browser`) : l'API
// compilée sert l'interface construite, sur la base de test vidée par
// scripts/test/browser-e2e-server.sh. Les faux services (GitHub, webhooks)
// sont lancés par e2e/global-setup.ts.
const port = process.env.DEPLOYOPS_E2E_PORT ?? "18090";

export default defineConfig({
  testDir: "./e2e",
  globalSetup: "./e2e/global-setup.ts",
  // Un seul navigateur à la fois : les parcours partagent la base.
  workers: 1,
  fullyParallel: false,
  forbidOnly: !!process.env.CI,
  retries: 0,
  timeout: 30_000,
  reporter: process.env.CI ? [["list"], ["github"]] : "list",
  use: {
    baseURL: `http://127.0.0.1:${port}`,
    trace: "retain-on-failure",
    locale: "fr-FR",
  },
  projects: [
    { name: "setup", testMatch: "auth.setup.ts" },
    {
      name: "chromium",
      testMatch: "**/*.e2e.ts",
      dependencies: ["setup"],
      use: { ...devices["Desktop Chrome"], storageState: adminStorageState },
    },
  ],
  webServer: {
    command: "../scripts/test/browser-e2e-server.sh",
    url: `http://127.0.0.1:${port}/ready`,
    reuseExistingServer: false,
    timeout: 180_000,
    stdout: "pipe",
    env: {
      DEPLOYOPS_E2E_PORT: port,
      DEPLOYOPS_E2E_ADMIN_EMAIL: adminEmail,
      DEPLOYOPS_E2E_ADMIN_PASSWORD: adminPassword,
    },
  },
});
