import { copyFileSync, mkdirSync, mkdtempSync } from 'node:fs'
import { resolve } from 'node:path'

const root = resolve(import.meta.dirname, '../..')
const e2e = resolve(root, 'tests/e2e')
mkdirSync(resolve(root, 'test-results'), { recursive: true })
// Оба сценария читают каталог и Compose на два уровня выше своего каталога.
const cwd = mkdtempSync(resolve(root, 'test-results/stability-'))
for (const file of ['package.json', 'package-lock.json', 'adventure.js']) {
  copyFileSync(resolve(e2e, file), resolve(cwd, file))
}
for (const file of ['stability.js', 'stability.config.js']) {
  copyFileSync(resolve(import.meta.dirname, file), resolve(cwd, file))
}
console.log(cwd)
