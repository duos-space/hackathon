// Снимок зависимостей #23 до их объединения. Не изменяет рабочее дерево.
import { execFileSync } from 'node:child_process'
import { createHash } from 'node:crypto'
import { copyFileSync, mkdirSync, mkdtempSync, readFileSync, readdirSync, writeFileSync } from 'node:fs'
import { tmpdir } from 'node:os'
import { resolve } from 'node:path'

const base = '10344311bb65df988a82b47b94460edfbd7b8863' // master с #70
const clientBase = '7f58ae55d15610a3a672a7edf09e32e56154c678'
const answers = '9c44daecb0282ebcaa693e59e4c92da4786d7bc1' // команда ответа из #71
const envelopes = '709d70aa93e6b006a5ea70fa5f95efb49854d716' // #78
const trip = '28e2ae610bce93c513872cddb14b803b9dd22692' // #81 с меткой сессии из #68
const merged = '498e8546309960a23e7e0d6409a75ea880a8568b' // #84 после слияния master
const cwd = mkdtempSync(resolve(tmpdir(), 'adventure-23-'))
console.log(cwd)
const git = (...args) => execFileSync('git', args, {
  cwd: resolve(import.meta.dirname, '../..'), maxBuffer: 32 * 1024 * 1024,
})
function extract(commit, ...paths) {
  const input = git('archive', commit, '--', ...paths)
  execFileSync('tar', ['-xf', '-'], { cwd, input })
}
extract(merged, 'compose.yaml', 'docs/api', 'backend')
// Сохранить обработку сессии и движение поезда из master, добавить только команду ответа.
const answerChanges = git('diff', answers + '^', answers, '--', 'backend/internal/handler/adventure.go',
  'backend/internal/handler/command.go', 'backend/internal/service/answer.go')
execFileSync('git', ['apply', '--no-index', '-'], { cwd, input: answerChanges })
extract(trip, 'frontend')
extract(envelopes, 'frontend/src/features/envelopes', 'frontend/src/features/search',
  'frontend/src/components/AppShell.tsx', 'frontend/vite.config.ts', 'frontend/src/test/adventure.ts')

const envelopeChanges = git('diff', clientBase, envelopes, '--', 'frontend/src/api/adventure.ts', 'frontend/src/api/client.ts')
execFileSync('git', ['apply', '--no-index', '-'], { cwd, input: envelopeChanges })

// Сохранить выбор из #78 и экраны поездки из #81.
const screen = 'frontend/src/features/search/SearchScreen.tsx'
const fromOffers = git('show', envelopes + ':' + screen).toString()
const fromTrip = git('show', trip + ':' + screen).toString()
const prefix = fromOffers.split('const stageTitles')[0]
  .replace('Journey, SearchPage', 'SearchPage')
  .replace('import { SearchForm }', fromTrip.match(/import \{ FinishedScreen .+\nimport \{ TripScreen .+\n/)[0] + 'import { SearchForm }')
const body = fromTrip.slice(fromTrip.indexOf('export function SearchScreen'))
  .replace('sessionVersion }', 'sessionVersion, envelopeNumber }')
  .replace('            onSearch={data', fromOffers.match(/ +opening=.+\n +onReveal=.+\n/)[0] + '            onSearch={data')
  .replace('<JourneyStatus page={page} />', '<RoutePreview route={page.route} envelopeNumber={envelopeNumber} />')
writeFileSync(resolve(cwd, screen), prefix + body)

const shell = resolve(cwd, 'frontend/src/components/AppShell.tsx')
writeFileSync(shell, readFileSync(shell, 'utf8')
  .replace('{ main }: { main:', '{ main, onOpenChange }: { onOpenChange?: (open: boolean) => void; main:')
  .replace('<Dialog.Root>', '<Dialog.Root onOpenChange={onOpenChange}>')
  .replace('{ children }: { children:', '{ children, onAboutChange }: { onAboutChange?: (open: boolean) => void; children:')
  .replace('<AboutGame main={main} />', '<AboutGame main={main} onOpenChange={onAboutChange} />'))

// Контроль точного состава четырех файлов, собранных из нескольких веток.
for (const [file, digest] of Object.entries({
  'components/AppShell.tsx': 'e4c74d71026629d789ec19bfc8f2e8fa394fe8f1a888f1da255c17a1a2a914b5',
  'features/search/SearchScreen.tsx': '2024a58553adeb0ca6f0f5f73ac35eba1827fd48d25ac2348b05e258ae02de04',
  'api/client.ts': 'e2f46545e73b63de6d0d4e01d0e706de55432db6d50cac54345e94527d60ddc7',
  'api/adventure.ts': '16a86621a67d8f0cf708da7bb6b52ebe01cf24a1d6a580fc068f3148bade9916',
})) {
  const text = readFileSync(resolve(cwd, 'frontend/src', file), 'utf8').replaceAll('\r', '').trimEnd()
  if (createHash('sha256').update(text).digest('hex') !== digest) throw Error('Изменился ' + file)
}
// Применить изменения UI из #84 относительно той версии master, которая вошла в ветку.
const input = git('diff', '-U1', base, merged, '--', 'frontend/src')
execFileSync('git', ['apply', '--no-index', '-'], { cwd, input })
mkdirSync(resolve(cwd, 'tests/e2e'), { recursive: true })
for (const file of readdirSync(import.meta.dirname).filter(file => /\.(js|json)$/.test(file))) {
  copyFileSync(resolve(import.meta.dirname, file), resolve(cwd, 'tests/e2e', file))
}
