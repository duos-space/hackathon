import { BroadcastChannel, locks } from 'node:worker_threads'
import { afterEach, expect, it, vi } from 'vitest'
import { empty, form } from '@/test/adventure'
import { createAdventureClient } from './client'

const header = 'X-Adventure-Generation'
const clients: ReturnType<typeof createAdventureClient>[] = []

function tab() {
  const client = createAdventureClient()
  clients.push(client)
  return client
}

afterEach(() => {
  for (const client of clients.splice(0)) client.dispose()
})

function browser() {
  vi.stubGlobal('navigator', { locks })
  vi.stubGlobal('BroadcastChannel', BroadcastChannel)
  // Браузер прикладывает общую cookie при отправке, меняет ее при получении заголовков.
  let cookie = ''
  let count = 0
  let page: typeof form | typeof empty = form
  const writes: string[] = []
  let delay: PromiseWithResolvers<void> | undefined
  const fetch = vi.fn<typeof globalThis.fetch>(async (url, options) => {
    const token = cookie
    if (!options?.method) {
      if (token) return Response.json(page, { headers: { [header]: token } })
      const id = String(++count).repeat(43)
      await delay?.promise
      cookie = id
      page = form
      return Response.json(page, { headers: { [header]: id, 'X-Adventure-Session-Created': 'true' } })
    }
    const body = JSON.parse(String(options.body))
    writes.push(String(url))
    if (new Headers(options.headers).get(header) !== cookie || body.revision !== page.revision) {
      return new Response(null, { status: 409 })
    }
    page = String(url).endsWith('/restart') ? { ...form, revision: page.revision + 1 } : empty
    return Response.json(page)
  })
  vi.stubGlobal('fetch', fetch)
  return {
    fetch, writes,
    delayCreation() { delay = Promise.withResolvers<void>(); return delay },
    expire() { cookie = '' },
    replaceWhileAway() { cookie = String(++count).repeat(43); page = empty },
    sessions: () => count,
  }
}

it('два первых входа через клиент создают одну сессию и после перезагрузки видна выдача', async () => {
  const server = browser()
  const release = server.delayCreation()
  const a = tab()
  const b = tab()
  const first = a.load()
  await vi.waitFor(() => expect(server.fetch).toHaveBeenCalledTimes(1))
  const second = b.load()
  await new Promise(resolve => setTimeout(resolve, 0))
  const inFlight = server.fetch.mock.calls.length
  release.resolve()
  await Promise.all([first, second])
  expect(inFlight).toBe(1)
  expect(server.sessions()).toBe(1)
  await b.send(b.getSnapshot().adventure!, { action: 'search', data: empty.search })
  const reloaded = tab()
  await reloaded.load()
  expect(reloaded.getSnapshot().adventure).toEqual(empty)
  expect(server.writes).toEqual(['/api/v1/adventure/search'])
})

it.each([0, 1])('после замены cookie в соседней вкладке сброс старого экрана блокируется до GET, новая ревизия %i', async revision => {
  const server = browser()
  const a = tab()
  await a.load()
  await a.send(a.getSnapshot().adventure!, { action: 'search', data: empty.search })
  const old = a.getSnapshot().adventure!
  expect(old).toEqual(empty)
  if (!revision) {
    server.fetch.mockResolvedValueOnce(new Response(null, { status: 503 }))
    await a.send(old, { action: 'restart' })
    expect(a.getSnapshot().warning).toContain('недоступен')
  }
  server.expire()
  const b = tab()
  await b.load()
  if (revision) await b.send(b.getSnapshot().adventure!, { action: 'search', data: empty.search })
  await vi.waitFor(() => expect(a.getSnapshot().adventure).toBeUndefined())
  expect(a.getSnapshot().warning).toContain('другой вкладке')
  await a.send(old, { action: 'restart' })
  await a.load()
  await a.send(old, { action: 'restart' })
  expect(a.getSnapshot()).toMatchObject({ warning: '', adventure: revision ? empty : form })
  expect(server.writes).not.toContain('/api/v1/adventure/restart')
  expect(server.sessions()).toBe(2)
})

it('при смене сессии сохраняет GET, стоящий в очереди за созданием новой cookie', async () => {
  const server = browser()
  const a = tab()
  await a.load()
  server.expire()
  const release = server.delayCreation()
  const b = tab()
  const creation = b.load()
  await vi.waitFor(() => expect(server.fetch).toHaveBeenCalledTimes(2))
  const fresh = Promise.withResolvers<Response>()
  server.fetch.mockReturnValueOnce(fresh.promise)
  const refresh = a.load()
  release.resolve()
  await creation
  try {
    await vi.waitFor(() => expect(a.getSnapshot().adventure).toBeUndefined())
    expect(a.getSnapshot().pending).toBe('read')
  } finally {
    fresh.resolve(Response.json(form, { headers: { [header]: b.getSnapshot().generation! } }))
    await refresh
  }
  expect(a.getSnapshot()).toMatchObject({ adventure: form, warning: '', sessionVersion: 1 })
  expect(server.fetch).toHaveBeenCalledTimes(3)
})

it('запоздалое тело GET прежней сессии не заменяет анкету из другой вкладки', async () => {
  const server = browser()
  const a = tab()
  await a.load()
  const body = Promise.withResolvers<typeof empty>()
  const parsing = Promise.withResolvers<void>()
  const old = Response.json(empty, { headers: { [header]: a.getSnapshot().generation! } })
  old.json = () => { parsing.resolve(); return body.promise }
  server.fetch.mockResolvedValueOnce(old)
  const pending = a.load()
  await parsing.promise
  server.expire()
  await tab().load()
  await vi.waitFor(() => expect(a.getSnapshot().warning).toContain('другой вкладке'))
  await a.load()
  body.resolve(empty)
  await pending
  expect(a.getSnapshot()).toMatchObject({ adventure: form, warning: '', sessionVersion: 1 })
  expect(server.writes).toHaveLength(0)
})

it('без канала метка под блокировкой убирает старый экран до отправки перезапуска', async () => {
  const server = browser()
  vi.stubGlobal('BroadcastChannel', undefined)
  const a = tab()
  await a.load()
  const old = a.getSnapshot().adventure!
  server.expire()
  await tab().load()
  await a.send(old, { action: 'restart' })
  expect(server.writes).toHaveLength(0)
  expect(a.getSnapshot().adventure).toBeUndefined()
  expect(a.getSnapshot().warning).toContain('другой вкладке')
  await a.load()
  expect(a.getSnapshot()).toMatchObject({ adventure: form, sessionVersion: 1, warning: '' })
})

it('без уведомления сервер отклоняет старый перезапуск при совпавших ревизиях, запись не повторяется', async () => {
  const server = browser()
  vi.stubGlobal('BroadcastChannel', undefined)
  const a = tab()
  await a.load()
  await a.send(a.getSnapshot().adventure!, { action: 'search', data: empty.search })
  const old = a.getSnapshot().adventure!
  server.replaceWhileAway()
  await a.send(old, { action: 'restart' })
  expect(a.getSnapshot().warning).toContain('изменились')
  await a.load()
  expect(a.getSnapshot()).toMatchObject({ adventure: empty, sessionVersion: 1, warning: '' })
  expect(server.writes.filter(url => url.endsWith('/restart'))).toHaveLength(1)
})
