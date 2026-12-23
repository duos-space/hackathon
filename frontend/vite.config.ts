import { fileURLToPath } from 'node:url'
import tailwindcss from '@tailwindcss/vite'
import react from '@vitejs/plugin-react'
import { defineConfig } from 'vitest/config'
import demo from '../docs/api/fixtures/offers-3.json' with { type: 'json' }

const backend = 'http://127.0.0.1:8080'

export default defineConfig({
  plugins: [react(), tailwindcss()],
  resolve: {
    alias: { '@': fileURLToPath(new URL('./src', import.meta.url)) },
  },
  envPrefix: [],
  // В браузере нужны только условия демопоиска и версия каталога.
  define: {
    __DEMO_FORM__: JSON.stringify({ catalogVersion: demo.dictionaries.catalogVersion, search: demo.search }),
  },
  server: {
    proxy: {
      '/api': { target: backend, changeOrigin: false, ws: true },
      '/health': backend,
    },
  },
  build: { license: true },
  test: {
    environment: 'jsdom',
    setupFiles: ['./src/test-setup.ts'],
  },
})
