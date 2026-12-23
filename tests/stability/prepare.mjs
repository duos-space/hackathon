// Повторяем сборку #23 до включения всех игровых экранов в master.
import { execFileSync } from 'node:child_process'
import { copyFileSync, mkdirSync, mkdtempSync } from 'node:fs'
import { resolve } from 'node:path'

const root = resolve(import.meta.dirname, '../..')
const checks = '60047e867acb2ea75fd038d20eae6a084571d54d' // #84
const image = '658843b0efc4a2d81f13233cf11c0fc83b89908f' // master с #22
function extract(cwd, ref, ...paths) {
  const input = execFileSync('git', ['archive', ref, '--', ...paths], { cwd: root })
  const strip = paths[0] === 'tests/e2e' ? ['--strip-components=2'] : []
  execFileSync('tar', ['-xf', '-', ...strip], { cwd, input })
}

// assemble.js читает объекты Git относительно своего каталога.
mkdirSync(resolve(root, 'test-results'), { recursive: true })
const source = mkdtempSync(resolve(root, 'test-results/34-'))
extract(source, checks, 'tests/e2e')
const cwd = execFileSync(process.execPath, [resolve(source, 'assemble.js')],
  { encoding: 'utf8', stdio: ['ignore', 'pipe', 'inherit'] }).trim()
extract(cwd, image, 'Dockerfile', 'compose.yaml', 'backend/cmd/server/main.go', 'backend/cmd/server/frontend.go')
extract(cwd, checks, '.dockerignore')
for (const file of ['stability.js', 'stability.config.js']) {
  copyFileSync(resolve(import.meta.dirname, file), resolve(cwd, 'tests/e2e', file))
}
console.log(cwd)
