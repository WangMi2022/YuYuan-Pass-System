import { defineConfig, devices } from '@playwright/test'

// Always test the local bundle with synthetic APIs. Do not target the live app.
const origin = 'http://127.0.0.1:4179'

export default defineConfig({
  testDir: './e2e',
  outputDir: process.env.PLAYWRIGHT_OUTPUT_DIR || './test-results',
  use: { baseURL: origin, trace: 'retain-on-failure', serviceWorkers: 'block', ...devices['Desktop Chrome'] },
  webServer: {
    command: 'node node_modules/vite/bin/vite.js preview --mode production --host 127.0.0.1 --port 4179 --strictPort --configLoader runner',
    url: origin,
    reuseExistingServer: false
  }
})
