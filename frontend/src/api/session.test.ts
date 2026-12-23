import { locks } from 'node:worker_threads'
import { afterEach, expect, it, vi } from 'vitest'
import { createAdventureClient } from './client'
import { form, newSessionResponse } from '@/test/adventure'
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
  expect(await (await readAdventure()).response.json()).toEqual({ revision: 1 })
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

it('после потери общей cookie обе вкладки принимают новую сессию только один раз', async () => {
  let cookie = 'previous'
  let created = 0
  let revision = 1
  const get = vi.fn(async () => {
    if (!cookie) {
      cookie = 'replacement-' + ++created
      revision = 0
      return newSessionResponse()
    }
    return Response.json({ ...form, revision })
  })
  vi.stubGlobal('fetch', get)
  const first = createAdventureClient()
  const second = createAdventureClient()
  await Promise.all([first.load(), second.load()])
  for (const client of [first, second]) {
    expect(client.getSnapshot().adventure?.revision).toBe(1)
  }

  cookie = ''
  await Promise.all([first.load(), second.load()])
  expect(created).toBe(1)
  expect(get).toHaveBeenCalledTimes(4)
  for (const client of [first, second]) {
    expect(client.getSnapshot()).toMatchObject({ adventure: form, sessionVersion: 1, warning: '' })
  }

  revision = 1
  await second.load()
  revision = 0
  await second.load()
  expect(second.getSnapshot().warning).toContain('устаревший ответ')
  expect(second.getSnapshot().adventure?.revision).toBe(1)
  expect(second.getSnapshot().sessionVersion).toBe(1)
})

it('после смены сессии в другой вкладке блокирует команду со старой формы при равных ревизиях', async () => {
  const request = vi.fn().mockResolvedValueOnce(Response.json(form))
    .mockResolvedValueOnce(newSessionResponse()).mockResolvedValueOnce(Response.json(form))
  vi.stubGlobal('fetch', request)
  const client = createAdventureClient()
  await client.load()
  const before = client.getSnapshot().adventure!
  await createAdventureClient().load()
  await client.send(before, { action: 'restart' })
  expect(request).toHaveBeenCalledTimes(2)
  expect(client.getSnapshot().warning).toContain('Обновите данные')
  await client.load()
  expect(client.getSnapshot()).toMatchObject({ adventure: form, sessionVersion: 1, warning: '' })
})

it('при запрете хранилища принимает заголовок создания и отклоняет неподтвержденный откат', async () => {
  vi.stubGlobal('localStorage', undefined)
  const previous = { ...form, revision: 1 }
  vi.stubGlobal('fetch', vi.fn().mockResolvedValueOnce(Response.json(previous))
    .mockResolvedValueOnce(Response.json(form)).mockResolvedValueOnce(newSessionResponse()))
  const client = createAdventureClient()
  await client.load()
  await client.load()
  expect(client.getSnapshot().warning).toContain('устаревший ответ')
  await client.load()
  expect(client.getSnapshot()).toMatchObject({ adventure: form, sessionVersion: 1, warning: '' })
})

it('не отправляет перезапуск между установкой новой cookie и записью метки сессии', async () => {
  const installed = Promise.withResolvers<void>()
  const release = Promise.withResolvers<void>()
  let cookie = 'previous'
  let revision = 0
  const commands: string[] = []
  vi.stubGlobal('fetch', async (_url: string, options: RequestInit) => {
    if (options.method === 'POST') {
      commands.push(cookie)
      return Response.json({ ...form, revision: ++revision })
    }
    if (!cookie) {
      cookie = 'replacement'
      installed.resolve()
      await release.promise
      return newSessionResponse()
    }
    return Response.json({ ...form, revision })
  })
  const first = createAdventureClient()
  const second = createAdventureClient()
  await Promise.all([first.load(), second.load()])
  const previous = second.getSnapshot().adventure!
  cookie = ''
  const reading = first.load()
  await installed.promise
  const sending = second.send(previous, { action: 'restart' })
  release.resolve()
  await Promise.all([reading, sending])

  expect(commands).toEqual([])
  expect(second.getSnapshot().warning).toContain('Обновите данные')
  await Promise.all([first.load(), second.load()])
  for (const client of [first, second]) {
    expect(client.getSnapshot()).toMatchObject({ adventure: form, warning: '', pending: null })
  }
  await second.send(second.getSnapshot().adventure!, { action: 'restart' })
  expect(commands).toEqual(['replacement'])
  expect(second.getSnapshot().adventure?.revision).toBe(1)
})

it('при закрытии вкладки отменяет команду, которая ждет чтения другой вкладки', async () => {
  const started = Promise.withResolvers<void>()
  const release = Promise.withResolvers<Response>()
  const request = vi.fn().mockResolvedValueOnce(Response.json(form))
    .mockImplementationOnce(() => {
      started.resolve()
      return release.promise
    })
  vi.stubGlobal('fetch', request)
  const client = createAdventureClient()
  await client.load()
  const reading = readAdventure()
  await started.promise
  const sending = client.send(client.getSnapshot().adventure!, { action: 'restart' })
  client.dispose()
  release.resolve(Response.json(form))
  await Promise.all([reading, sending])
  expect(request).toHaveBeenCalledTimes(2)
})
