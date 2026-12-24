import { defineConfig } from '@playwright/test'

export default defineConfig({
  globalSetup: './setup.js',
  testMatch: '*.spec.js',
  workers: 1,
  timeout: 60_000,
  reporter: 'list',
  use: {
    channel: process.env.E2E_CHANNEL || undefined,
    serviceWorkers: 'block',
    actionTimeout: 5000,
  },
  projects: [
    { name: 'phone', use: { viewport: { width: 390, height: 844 }, isMobile: true, hasTouch: true } },
    { name: 'desktop', use: { viewport: { width: 1440, height: 900 } } },
  ],
})
