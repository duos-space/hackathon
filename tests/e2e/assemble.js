// Снимок зависимостей #23 до их объединения. Не изменяет рабочее дерево.
import { execFileSync } from 'node:child_process'
import { createHash } from 'node:crypto'
import { mkdtempSync, readFileSync, writeFileSync } from 'node:fs'
import { tmpdir } from 'node:os'
import { resolve } from 'node:path'

const clientBase = '7f58ae55d15610a3a672a7edf09e32e56154c678'
const answers = '9c44daecb0282ebcaa693e59e4c92da4786d7bc1' // команда ответа из #71
const envelopes = '709d70aa93e6b006a5ea70fa5f95efb49854d716' // #78
const server = '8e33c3f6a1ced08a2c38f2d1fbf26b79bd003ba7' // сервер до изменения контракта команд
const cwd = mkdtempSync(resolve(tmpdir(), 'adventure-23-'))
console.log(cwd)
const git = (...args) => execFileSync('git', args, {
  cwd: resolve(import.meta.dirname, '../..'), maxBuffer: 32 * 1024 * 1024,
})
function extract(commit, ...paths) {
  const input = git('archive', commit, '--', ...paths)
  execFileSync('tar', ['-xf', '-'], { cwd, input })
}
extract(server, 'compose.yaml', 'docs/api', 'backend')
// Сохранить обработку сессии и движение поезда из master, добавить только команду ответа.
const answerChanges = git('diff', answers + '^', answers, '--', 'backend/internal/handler/adventure.go',
  'backend/internal/handler/command.go', 'backend/internal/service/answer.go')
execFileSync('git', ['apply', '--no-index', '-'], { cwd, input: answerChanges })
// Кнопка старта и тесты всегда из одного коммита, даже при смене HEAD во время сборки.
const revision = git('rev-parse', 'HEAD').toString().trim()
extract(revision, 'frontend', 'tests/e2e')
extract(envelopes, 'frontend/src/features/envelopes', 'frontend/src/features/search/search.css',
  'frontend/src/features/search/search.ts', 'frontend/src/features/search/SearchRecovery.test.tsx',
  'frontend/src/components/AppShell.tsx', 'frontend/vite.config.ts', 'frontend/src/test/adventure.ts')

const envelopeChanges = git('diff', '-U1', clientBase, envelopes, '--', 'frontend/src/api/client.ts')
execFileSync('git', ['apply', '--no-index', '-'], { cwd, input: envelopeChanges })

// Сохранить выбор из #78 и экраны старта и поездки из проверяемой ветки.
const screen = 'frontend/src/features/search/SearchScreen.tsx'
const fromOffers = git('show', envelopes + ':' + screen).toString()
const fromTrip = git('show', revision + ':' + screen).toString()
const prefix = fromOffers.split('const stageTitles')[0]
  .replace('import { SearchForm }', fromTrip.match(/import \{ FinishedScreen .+\nimport \{ TripScreen .+\nimport \{ DemoRoute .+\n/)[0] + 'import { SearchForm }')
const body = fromTrip.slice(fromTrip.indexOf('function tripKey'))
  .replace('sessionVersion, readVersion }', 'sessionVersion, readVersion, envelopeNumber }')
  .replace('            onSearch={data', fromOffers.match(/ +opening=.+\n +onReveal=.+\n/)[0] + '            onSearch={data')
  .replace('<JourneyStatus page={page} />', '<RoutePreview route={page.route} envelopeNumber={envelopeNumber} />')
if (!body.includes('<DemoRoute ') || !body.includes('<RoutePreview ')) throw Error('Не собран экран старта')
writeFileSync(resolve(cwd, screen), prefix + body)

// Пояснение для игры выводит DemoRoute. Текст #78 относится к оформлению билетов.
const preview = resolve(cwd, 'frontend/src/features/envelopes/RoutePreview.tsx')
writeFileSync(preview, readFileSync(preview, 'utf8').replace(
  '          <p>Истории и задания откроются в пути. Начать поездку можно после оформления и начала посадки.</p>\n', ''))

const shell = resolve(cwd, 'frontend/src/components/AppShell.tsx')
writeFileSync(shell, readFileSync(shell, 'utf8')
  .replace('{ main }: { main:', '{ main, onOpenChange }: { onOpenChange?: (open: boolean) => void; main:')
  .replace('<Dialog.Root>', '<Dialog.Root onOpenChange={onOpenChange}>')
  .replace('{ children }: { children:', '{ children, onAboutChange }: { onAboutChange?: (open: boolean) => void; children:')
  .replace('<AboutGame main={main} />', '<AboutGame main={main} onOpenChange={onAboutChange} />'))

// Контрольный отпечаток оболочки из двух версий. Старт и тесты не патчим.
const shellText = readFileSync(shell, 'utf8').replaceAll('\r', '').trimEnd()
if (createHash('sha256').update(shellText).digest('hex') !==
    'e4c74d71026629d789ec19bfc8f2e8fa394fe8f1a888f1da255c17a1a2a914b5') throw Error('Изменился AppShell')
