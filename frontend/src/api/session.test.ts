import { locks } from 'node:worker_threads'
import { afterEach, expect, it, vi } from 'vitest'
import { createAdventureClient } from './client'
import { empty, form, generation, guestApi, journey, readResponse } from '@/test/adventure'
import { readAdventure } from './session'

afterEach(() => vi.unstubAllGlobals())

it('две вкладки с общей cookie и задержкой первого ответа создают одну сессию', async () => {
  vi.stubGlobal('navigator', { locks })
  const started = Promise.withResolvers<void>()
  const release = Promise.withResolvers<void>()
  const sessions = new Map<string, number>()
  let cookie = ''
  const get = vi.fn(async () => {
    const token = cookie
    if (!token) {
      const key = String(sessions.size + 1)
      sessions.set(key, 0)
      started.resolve()
      await release.promise
      cookie = key
      return Response.json({ revision: 0 })
    }
    return Response.json({ revision: sessions.get(token) })
  })
  vi.stubGlobal('fetch', get)
  const first = readAdventure()
  await started.promise
  const second = readAdventure()
  await new Promise(resolve => setTimeout(resolve, 0))
  const inFlight = get.mock.calls.length
  release.resolve()
  await Promise.all([first, second])
  expect(inFlight).toBe(1)
  expect(sessions.size).toBe(1)
  expect(get).toHaveBeenCalledTimes(2)
  sessions.set(cookie, 1)
  expect(await (await readAdventure()).json()).toEqual({ revision: 1 })
})

it('не создает сессию без межвкладочной блокировки', async () => {
  vi.stubGlobal('navigator', {})
  const get = vi.fn()
  vi.stubGlobal('fetch', get)
  await expect(readAdventure()).rejects.toThrow('Web Locks')
  expect(get).not.toHaveBeenCalled()
})

it('клиент анкеты сообщает об отсутствии Web Locks до отправки запроса', async () => {
  vi.stubGlobal('navigator', {})
  const get = vi.fn()
  vi.stubGlobal('fetch', get)
  const client = createAdventureClient()
  await client.load()
  expect(client.getSnapshot().warning).toContain('Web Locks')
  expect(get).not.toHaveBeenCalled()
})

it.each([200, 401])('после очистки cookie повторяет чтение один раз, второй ответ %i', async status => {
  const get = vi.fn().mockResolvedValueOnce(new Response(null, { status: 401 }))
    .mockResolvedValueOnce(status === 200 ? readResponse(form) : new Response(null, { status }))
  vi.stubGlobal('fetch', get)
  const client = createAdventureClient()
  await client.load()
  expect(get).toHaveBeenCalledTimes(2)
  const state = client.getSnapshot()
  if (status === 200) expect(state.adventure).toEqual(form)
  else expect(state.warning).toContain('cookie')
})

it('сохраняет поколение снимка при смене cookie и после 409 принимает другую поездку', async () => {
  const other = 'b'.repeat(43)
  const before = journey('travelling', 5)
  const after = { ...before, route: { ...before.route, destination: 'Тула' } }
  const request = vi.fn<typeof fetch>()
    .mockResolvedValueOnce(readResponse(before))
    .mockResolvedValueOnce(readResponse(after, other))
    .mockResolvedValueOnce(new Response(null, { status: 409 }))
    .mockResolvedValueOnce(readResponse(after, other))
    .mockResolvedValueOnce(Response.json({ ...journey('finished', 5), revision: after.revision + 1, route: after.route }))
  vi.stubGlobal('fetch', guestApi(request))
  const a = createAdventureClient()
  const b = createAdventureClient()
  await a.load()
  await b.load()
  await a.send(a.getSnapshot().adventure!, { action: 'finish' })
  expect(request.mock.calls[2]?.[1]?.headers).toMatchObject({ 'X-Adventure-Generation': generation })
  expect(a.getSnapshot().warning).toContain('изменились')
  await a.load()
  expect(request).toHaveBeenCalledTimes(4)
  expect(a.getSnapshot()).toMatchObject({ adventure: after, sessionVersion: 1, warning: '' })
  await a.send(a.getSnapshot().adventure!, { action: 'finish' })
  expect(request.mock.calls[4]?.[1]?.headers).toMatchObject({ 'X-Adventure-Generation': other })
  expect(a.getSnapshot().adventure?.stage).toBe('finished')
})

it('принимает меньшую ревизию при смене сессии в другой вкладке', async () => {
  vi.stubGlobal('fetch', guestApi(vi.fn().mockResolvedValueOnce(readResponse(journey('travelling', 5)))
    .mockResolvedValueOnce(readResponse(form, 'b'.repeat(43)))))
  const client = createAdventureClient()
  await client.load()
  await client.load()
  expect(client.getSnapshot()).toMatchObject({ adventure: form, sessionVersion: 1, warning: '' })
})

it('после поврежденной метки блокирует команды и отклоняет меньшую ревизию той же сессии', async () => {
  const request = vi.fn<typeof fetch>()
    .mockResolvedValueOnce(readResponse(empty))
    .mockResolvedValueOnce(readResponse(form, '!'.repeat(43)))
    .mockResolvedValueOnce(readResponse(form))
    .mockResolvedValueOnce(readResponse(empty))
  vi.stubGlobal('fetch', request)
  const client = createAdventureClient()
  await client.load()
  const page = client.getSnapshot().adventure!
  await client.load()
  expect(client.getSnapshot().warning).toBeTruthy()
  await client.send(page, { action: 'search', data: empty.search })
  expect(request).toHaveBeenCalledTimes(2)
  await client.load()
  expect(client.getSnapshot().warning).toContain('устаревший ответ')
  expect(client.getSnapshot().adventure).toBe(page)
  await client.load()
  expect(client.getSnapshot()).toMatchObject({ adventure: empty, sessionVersion: 0, warning: '' })
})

it('без метки сессии не разрешает запись', async () => {
  const request = vi.fn().mockResolvedValueOnce(Response.json(form))
  vi.stubGlobal('fetch', request)
  const client = createAdventureClient()
  await client.load()
  expect(client.getSnapshot().adventure).toBeUndefined()
  expect(client.getSnapshot().warning).toBeTruthy()
})
