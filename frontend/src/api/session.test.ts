import { locks } from 'node:worker_threads'
import { afterEach, expect, it, vi } from 'vitest'
import { parseAdventure } from './adventure'
import { createAdventureClient } from './client'
import { empty, form, generation, guestApi, journey, newSessionResponse, readResponse } from '@/test/adventure'
import { readAdventure } from './session'

afterEach(() => vi.unstubAllGlobals())

it('принимает последнюю безопасную ревизию и отклоняет следующую', () => {
  const revision = Number.MAX_SAFE_INTEGER
  expect(parseAdventure({ ...form, revision }).revision).toBe(revision)
  expect(() => parseAdventure({ ...form, revision: revision + 1 })).toThrow()
})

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

it('в обычной сборке отклоняет демостарт без заказа до отправки команды', async () => {
  const request = vi.fn().mockResolvedValueOnce(readResponse(journey('revealed')))
  vi.stubGlobal('fetch', request)
  const client = createAdventureClient()
  await client.load()
  await client.send(client.getSnapshot().adventure!, { action: 'start', demo: true })
  expect(request).toHaveBeenCalledTimes(1)
  expect(client.getSnapshot().adventure?.stage).toBe('revealed')
  client.dispose()
})

it('без метки сессии не разрешает запись', async () => {
  const request = vi.fn().mockResolvedValueOnce(Response.json(form))
  vi.stubGlobal('fetch', request)
  const client = createAdventureClient()
  await client.load()
  expect(client.getSnapshot().adventure).toBeUndefined()
  expect(client.getSnapshot().warning).toBeTruthy()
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
    return readResponse({ ...form, revision }, cookie === 'previous' ? generation : 'b'.repeat(43))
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
  const request = vi.fn().mockResolvedValueOnce(readResponse(form))
    .mockResolvedValueOnce(newSessionResponse()).mockResolvedValueOnce(readResponse(form, 'b'.repeat(43)))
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
  vi.stubGlobal('fetch', vi.fn().mockResolvedValueOnce(readResponse(previous))
    .mockResolvedValueOnce(readResponse(form)).mockResolvedValueOnce(newSessionResponse()))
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
    return readResponse({ ...form, revision }, cookie === 'previous' ? generation : 'b'.repeat(43))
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
  const request = vi.fn().mockResolvedValueOnce(readResponse(form))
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
  release.resolve(readResponse(form))
  await Promise.all([reading, sending])
  expect(request).toHaveBeenCalledTimes(2)
})
