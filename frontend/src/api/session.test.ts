import { locks } from 'node:worker_threads'
import { afterEach, expect, it, vi } from 'vitest'
import { createAdventureClient } from './client'
import { form } from '@/test/adventure'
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
    .mockResolvedValueOnce(Response.json(form, { status }))
  vi.stubGlobal('fetch', get)
  const client = createAdventureClient()
  await client.load()
  expect(get).toHaveBeenCalledTimes(2)
  const state = client.getSnapshot()
  if (status === 200) expect(state.adventure).toEqual(form)
  else expect(state.warning).toContain('cookie')
})
