import { defineConfig } from '@playwright/test'

export default defineConfig({
  testMatch: 'stability.js',
  timeout: 360_000,
  workers: 1,
  reporter: 'list',
  use: { channel: process.env.E2E_CHANNEL || undefined, actionTimeout: 8000 },
})
