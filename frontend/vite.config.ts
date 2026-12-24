import { createHash } from 'node:crypto'
import { readFileSync } from 'node:fs'
import { fileURLToPath } from 'node:url'
import tailwindcss from '@tailwindcss/vite'
import react from '@vitejs/plugin-react'
import type { Plugin } from 'vite'
import { defineConfig } from 'vitest/config'
import demo from '../docs/api/fixtures/offers-3.json' with { type: 'json' }

const backend = 'http://127.0.0.1:8080'

const offlineShell: Plugin = {
  name: 'offline-shell',
  apply: 'build',
  enforce: 'post',
  generateBundle(_, bundle) {
    // Только оболочка этой сборки. Содержимое public (включая открытки) не входит.
    const files: Record<string, string> = {}
    for (const file of Object.values(bundle)) {
      const name = file.fileName
      if (name !== 'index.html' && !/^assets\/.+\.(js|css|woff2|webp|svg|png)$/.test(name)) continue
      const source = file.type === 'chunk' ? file.code : file.source
      files[name === 'index.html' ? '/' : '/' + name] = 'sha256-' + createHash('sha256').update(source).digest('base64')
    }
    if (!files['/']) throw new Error('Нет стартовой страницы для автономной оболочки')
    const manifest = JSON.stringify(files)
    const version = createHash('sha256').update(manifest).digest('hex')
    const worker = readFileSync(new URL('./offline-sw.js', import.meta.url), 'utf8')
    this.emitFile({
      type: 'asset', fileName: 'offline-sw.js',
      source: `const files = ${manifest}\nconst version = "${version}"\n${worker}`,
    })
  },
}

export default defineConfig({
  plugins: [react(), tailwindcss(), offlineShell],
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
