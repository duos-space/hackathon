// @vitest-environment node
import { readFileSync } from 'node:fs'
import { runInNewContext } from 'node:vm'
import { expect, it, vi } from 'vitest'
import { ensureOfflineShell } from './offlineShell'

it.each(['activated', 'redundant'])('ждет результата обновления при наличии старой оболочки (%s)', async state => {
  const installing = Object.assign(new EventTarget(), { state: 'installing' })
  const register = vi.fn().mockResolvedValue({ installing, active: { state: 'activated' } })
  vi.stubGlobal('navigator', { serviceWorker: { register } })
  const saved = ensureOfflineShell()
  await Promise.resolve()
  installing.state = state
  installing.dispatchEvent(new Event('statechange'))
  expect(register).toHaveBeenCalledWith('/offline-sw.js', { updateViaCache: 'none' })
  if (state === 'activated') await expect(saved).resolves.toBeUndefined()
  else await expect(saved).rejects.toThrow('оболочку')
})

function loadWorker() {
  const origin = 'https://demo.test'
  const handlers: Record<string, (event: unknown) => void> = {}
  const self = {
    location: { origin }, skipWaiting: vi.fn(), clients: { claim: vi.fn() },
    addEventListener: (type: string, handler: (event: unknown) => void) => { handlers[type] = handler },
  }
  const cache = { addAll: vi.fn() }
  const caches = {
    open: vi.fn().mockResolvedValue(cache),
    keys: vi.fn().mockResolvedValue(['tutu-shell-old', 'tutu-shell-new', 'other']),
    delete: vi.fn(),
    match: vi.fn().mockResolvedValue('saved'),
  }
  const files = { '/': 'sha256-abc', '/assets/app.js': 'sha256-def' }
  const source = readFileSync(new URL('../offline-sw.js', import.meta.url), 'utf8')
  runInNewContext(source, {
    files, version: 'new', self, caches, URL,
    Request: class extends Request {
      constructor(path: string, init: RequestInit) { super(origin + path, init) }
    },
    fetch: vi.fn().mockRejectedValue(new Error('Нет сети')),
  })
  return { handlers, self, cache, caches, origin }
}

it('не активирует неполную сборку и удаляет только старую оболочку после успешной установки', async () => {
  const { handlers, self, cache, caches, origin } = loadWorker()
  const waitUntil = vi.fn()
  cache.addAll.mockRejectedValueOnce(new Error('Сбой'))
  handlers.install!({ waitUntil })
  await expect(waitUntil.mock.calls[0]![0]).rejects.toThrow('Сбой')
  expect(self.skipWaiting).not.toHaveBeenCalled()
  expect(caches.delete).not.toHaveBeenCalled()
  handlers.install!({ waitUntil })
  await waitUntil.mock.calls[1]![0]
  expect(cache.addAll).toHaveBeenCalledWith([
    expect.objectContaining({ url: origin + '/', credentials: 'omit', integrity: 'sha256-abc' }),
    expect.objectContaining({ url: origin + '/assets/app.js', credentials: 'omit', integrity: 'sha256-def' }),
  ])
  expect(self.skipWaiting).toHaveBeenCalledOnce()
  handlers.activate!({ waitUntil })
  await waitUntil.mock.calls[2]![0]
  expect(caches.delete.mock.calls).toEqual([['tutu-shell-old']])
})

it('без сети возвращает страницу и статику, пропускает команды, API и файлы мимо кеша', async () => {
  const { handlers, origin } = loadWorker()
  const respondWith = vi.fn()
  function request(url: string, method = 'GET', mode = 'navigate') {
    handlers.fetch!({ request: { url: new URL(url, origin).href, method, mode }, respondWith })
  }
  request('/api/v1/session')
  request('/api/v1/documents/file')
  request('/health')
  request('/postcards/p1.svg')
  request('https://other.test/assets/app.js')
  request('/assets/app.js', 'POST')
  expect(respondWith).not.toHaveBeenCalled()
  request('/?search')
  request('/assets/app.js', 'GET', 'cors')
  await expect(Promise.all(respondWith.mock.calls.map(([result]) => result))).resolves.toEqual(['saved', 'saved'])
})
