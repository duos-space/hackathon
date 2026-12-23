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
  .replace('import type { Journey, SearchPage }', 'import type { SearchPage }')
  .replace('import { SearchForm }', fromTrip.match(/import \{ FinishedScreen .+\nimport \{ TripScreen .+\nimport \{ DemoRoute .+\n/)[0] + 'import { SearchForm }')
const component = fromTrip.indexOf('export function SearchScreen(')
if (component === -1) throw Error('Не найден компонент SearchScreen')
// Добавляем номер конверта независимо от состава и порядка версий в снимке клиента.
const body = fromTrip.slice(component)
  .replace('adventure: page,', 'adventure: page, envelopeNumber,')
  .replace('            onSearch={data', fromOffers.match(/ +opening=.+\n +onReveal=.+\n/)[0] + '            onSearch={data')
  .replace('<JourneyStatus page={page} />', '<RoutePreview route={page.route} envelopeNumber={envelopeNumber} />')
if (!body.includes('adventure: page, envelopeNumber,') || !body.includes('<DemoRoute ') ||
    !body.includes('<RoutePreview ')) throw Error('Не собран экран старта')
writeFileSync(resolve(cwd, screen), prefix + body)

// Пояснение для игры выводит DemoRoute. Текст #78 относится к оформлению билетов.
const preview = resolve(cwd, 'frontend/src/features/envelopes/RoutePreview.tsx')
writeFileSync(preview, readFileSync(preview, 'utf8').replaceAll('\r', '').replace(
  '          <p>Истории и задания откроются в пути. Начать поездку можно после оформления и начала посадки.</p>\n', ''))

const shell = resolve(cwd, 'frontend/src/components/AppShell.tsx')
writeFileSync(shell, readFileSync(shell, 'utf8')
  .replace('{ main }: { main:', '{ main, onOpenChange }: { onOpenChange?: (open: boolean) => void; main:')
  .replace('<Dialog.Root>', '<Dialog.Root onOpenChange={onOpenChange}>')
  .replace('{ children }: { children:', '{ children, onAboutChange }: { onAboutChange?: (open: boolean) => void; children:')
  .replace('<AboutGame main={main} />', '<AboutGame main={main} onOpenChange={onAboutChange} />'))

// Проверить составные файлы после всех замен. Компонент старта и тесты не патчим.
for (const [file, digest] of Object.entries({
  'components/AppShell.tsx': 'e4c74d71026629d789ec19bfc8f2e8fa394fe8f1a888f1da255c17a1a2a914b5',
  'features/search/SearchScreen.tsx': '9dfe9f0ceb789be1dc14f61ea599025c2777b3c9a2f576951e9a9ab95811a14a',
  'features/envelopes/RoutePreview.tsx': '13b66ff4f903f46f0de8ce64959c94eaae4c3e9e802b2ae284dd7494660fc9b8',
  'api/client.ts': 'dc147399e7047299160b4b5beb4038bf2984c58c6e1b8d7d8f188170b2005ea7',
  'api/adventure.ts': '830fab17b95a81bfa4c137ae2fe7b2cab08568dd64abb4a42f31b5eef8d074d1',
})) {
  const text = readFileSync(resolve(cwd, 'frontend/src', file), 'utf8').replaceAll('\r', '').trimEnd()
  if (createHash('sha256').update(text).digest('hex') !== digest) throw Error('Изменился ' + file)
}
