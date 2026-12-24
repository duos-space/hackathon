import { expect, it, onTestFinished, vi } from 'vitest'
import { empty, form, generation, guestApi, journey, newSessionResponse, offer, readResponse } from '@/test/adventure'
import { demoSearch } from '@/features/search/search'
import { createAdventureClient } from './client'
import type { Command } from './adventure'

const endpoint = '/api/v1/adventure'

function setup() {
  const request = vi.fn<typeof fetch>()
  vi.stubGlobal('fetch', guestApi(request))
  const client = createAdventureClient()
  onTestFinished(() => client.dispose())
  const current = () => client.getSnapshot().adventure!
  return { request, client, current }
}

it('подставляет подтвержденную ревизию для каждой команды и работает с cookie сайта', async () => {
  vi.stubEnv('MODE', 'game-demo')
  onTestFinished(() => { vi.unstubAllEnvs() })
  const { client, request, current } = setup()
  const route = journey('travelling', 5)
  const responses = [
    form, { ...empty, offers: [offer(1)] }, journey('revealed'), journey('travelling'),
    journey('travelling', 1), journey('travelling', 1),
    journey('travelling', 2), journey('travelling', 3), journey('travelling', 4), route,
    journey('finished', 5), form,
  ]
  for (const [revision, response] of responses.entries()) {
    if (revision >= 5 && 'route' in response) {
      const first = response.route.points[0]!
      if ('task' in first && first.task) {
        first.task.attempts = 1
        first.task.result = 'incorrect'
      }
    }
    const page = { ...response, revision }
    request.mockResolvedValueOnce(revision ? Response.json(page) : readResponse(page))
  }
  await client.load()
  await client.send(current(), { action: 'search', data: empty.search })
  await client.send(current(), { action: 'reveal', data: { offerId: '1' } })
  await client.send(current(), { action: 'start', demo: true })
  await client.send(current(), { action: 'advance' })
  await client.send(current(), { action: 'answer', data: { pointId: 'p1', answerIds: ['a'] } })
  for (let i = 0; i < 4; i++) await client.send(current(), { action: 'advance' })
  await client.send(current(), { action: 'finish' })
  await client.send(current(), { action: 'restart' })
  expect(request.mock.calls.map(([url]) => String(url).slice(endpoint.length))).toEqual([
    '', '/search', '/reveal', '/start', '/advance', '/answer',
    '/advance', '/advance', '/advance', '/advance', '/finish', '/restart',
  ])
  request.mock.calls.forEach(([url, options], index) => {
    expect(String(url)).toMatch(/^\/api\/v1\/adventure/)
    expect(options?.credentials).toBe('same-origin')
    if (!index) return
    expect(options?.method).toBe(index === 1 ? 'PUT' : 'POST')
    expect(new Headers(options?.headers).get('X-Adventure-Generation')).toBe(generation)
    const data = JSON.parse(String(options?.body))
    expect(data.revision).toBe(index - 1)
    if (index === 5) expect(data).toEqual({ revision: 4, pointId: 'p1', answerIds: ['a'] })
  })
  expect(current()).toEqual({ ...form, revision: 11 })
})

it('отсекает двойную отправку, конкурирующий перезапуск и команды от старого экрана', async () => {
  const { client, request, current } = setup()
  const pending = Promise.withResolvers<Response>()
  request.mockResolvedValueOnce(readResponse(form)).mockReturnValueOnce(pending.promise)
  await client.load()
  const old = current()
  const first = client.send(old, { action: 'search', data: demoSearch })
  await client.send(old, { action: 'restart' })
  await client.load()
  expect(request).toHaveBeenCalledTimes(2)
  pending.resolve(Response.json(empty))
  await first
  await client.send(old, { action: 'restart' })
  expect(request).toHaveBeenCalledTimes(2)
  expect(current()).toEqual(empty)
})

it.each(['ответ', 'ошибка', 'новая сессия'])('запоздалый GET не заменяет новое состояние, %s', async kind => {
  const { client, request, current } = setup()
  // Web Lock снят при получении заголовков, чтение тела может завершиться позже.
  const late = Promise.withResolvers<unknown>()
  const parsing = Promise.withResolvers<void>()
  const response = kind === 'новая сессия' ? newSessionResponse() : readResponse(form)
  response.json = () => { parsing.resolve(); return late.promise }
  request.mockResolvedValueOnce(response).mockResolvedValueOnce(readResponse(empty))
  const oldRead = client.load()
  await parsing.promise
  await client.load()
  expect(request.mock.calls[0]?.[1]?.signal?.aborted).toBe(true)
  if (kind === 'ошибка') late.reject(new TypeError())
  else late.resolve(kind === 'новая сессия' ? form : { ...form, revision: 100 })
  await oldRead
  expect(current()).toEqual(empty)
  expect(client.getSnapshot().warning).toBeFalsy()
})

it.each([409, 503, 'обрыв'])('сохраняет поездку и блокирует движение до GET при ошибке %s', async error => {
  const { client, request, current } = setup()
  const initial = journey('travelling', 2)
  request.mockResolvedValueOnce(readResponse(initial))
  if (typeof error === 'number') request.mockResolvedValueOnce(new Response(null, { status: error }))
  else request.mockRejectedValueOnce(new TypeError('offline'))
  request.mockResolvedValueOnce(new Response(null, { status: 503 }))
    .mockResolvedValueOnce(readResponse(journey('travelling', 3)))
  await client.load()
  await client.send(current(), { action: 'advance' })
  expect(client.getSnapshot().paused).toBe(true)
  await client.send(current(), { action: 'advance' })
  await client.load()
  expect(current()).toEqual(initial)
  expect(client.getSnapshot().paused).toBe(true)
  await client.load()
  expect(current().position).toBe(3)
  expect(client.getSnapshot().paused).toBe(false)
  expect(request.mock.calls.map(([, o]) => o?.method ?? 'GET')).toEqual(['GET', 'POST', 'GET', 'GET'])
})

it('игнорирует меньшую ревизию до явной потери сессии и принимает новую сессию с нуля', async () => {
  const { client, request, current } = setup()
  request.mockResolvedValueOnce(readResponse(empty)).mockResolvedValueOnce(readResponse(form))
    .mockResolvedValueOnce(readResponse(empty)).mockResolvedValueOnce(new Response(null, { status: 401 }))
    .mockResolvedValueOnce(readResponse(form))
  await client.load()
  await client.load()
  expect(current()).toEqual(empty)
  await client.load()
  await client.send(current(), { action: 'restart' })
  expect(client.getSnapshot().warning).toContain('Не удалось подтвердить сессию')
  await client.load()
  expect(current()).toEqual(form)
})

it('отклоняет меньшую ревизию после 503 без признака создания сессии', async () => {
  const { client, request, current } = setup()
  request.mockResolvedValueOnce(readResponse(empty))
    .mockResolvedValueOnce(new Response(null, { status: 503 }))
    .mockResolvedValueOnce(readResponse(form))
  await client.load()
  await client.send(current(), { action: 'restart' })
  await client.load()
  expect(current()).toEqual(empty)
  expect(client.getSnapshot().warning).toContain('устаревший ответ')
  await client.send(current(), { action: 'restart' })
  expect(request).toHaveBeenCalledTimes(3)
})

it.each([empty, { ...form, revision: 1 }, {}])('скрывает прежнюю поездку при неверном ответе о новой сессии, случай %#', async data => {
  const { client, request, current } = setup()
  request.mockResolvedValueOnce(readResponse(journey('travelling', 3)))
    .mockResolvedValueOnce(newSessionResponse(data))
    .mockResolvedValueOnce(readResponse(form))
  await client.load()
  const old = current()
  await client.load()
  expect(current()).toBeUndefined()
  expect(client.getSnapshot().warning).toContain('Не удалось загрузить поездку')
  await client.load()
  expect(current()).toEqual(form)
  await client.send(old, { action: 'restart' })
  expect(request).toHaveBeenCalledTimes(3)
})

it('отменяет запрос при уходе, поздний ответ не обновляет экран', async () => {
  const { client, request, current } = setup()
  const pending = Promise.withResolvers<Response>()
  request.mockReturnValueOnce(pending.promise)
  const read = client.load()
  await vi.waitFor(() => expect(request).toHaveBeenCalledTimes(1))
  client.dispose()
  expect(request.mock.calls[0]?.[1]?.signal?.aborted).toBe(true)
  pending.resolve(Response.json(empty))
  await read
  expect(current()).toBeUndefined()
})

it.each(['заголовки', 'тело'])('по тайм-ауту блокирует запись и позволяет прочитать поездку, задержаны %s', async phase => {
  vi.useFakeTimers({ toFake: ['setTimeout', 'clearTimeout'] })
  const { client, request, current } = setup()
  const started = Promise.withResolvers<void>()
  const late = Promise.withResolvers<unknown>()
  request.mockResolvedValueOnce(readResponse(empty))
    .mockImplementationOnce(async (_, options) => {
      if (phase === 'заголовки') {
        // До получения заголовков fetch держит Web Lock и при отмене отклоняет промис.
        return new Promise<Response>((_, reject) => {
          options!.signal!.addEventListener('abort', () => reject(options!.signal!.reason), { once: true })
          started.resolve()
        })
      }
      const response = Response.json({})
      response.json = () => { started.resolve(); return late.promise }
      return response
    })
    .mockResolvedValueOnce(readResponse({ ...empty, revision: 3 }))
  await client.load()
  const command = client.send(current(), { action: 'restart' })
  await started.promise
  await vi.advanceTimersByTimeAsync(8000)
  expect(request.mock.calls[1]?.[1]?.signal?.aborted).toBe(true)
  expect(client.getSnapshot().warning).toContain('Обновите данные')
  expect(client.getSnapshot().pending).toBeNull()
  await client.send(current(), { action: 'restart' })
  await client.load()
  late.resolve({ ...form, revision: 2 })
  await command
  expect(current().revision).toBe(3)
  expect(request.mock.calls.map(([, o]) => o?.method ?? 'GET')).toEqual(['GET', 'POST', 'GET'])
})

it('отклоняет подтверждение ответа без зарегистрированной попытки и ждет чтения', async () => {
  const { client, request, current } = setup()
  const initial = journey('travelling', 1)
  request.mockResolvedValueOnce(readResponse(initial))
    .mockResolvedValueOnce(Response.json({ ...initial, revision: initial.revision + 1 }))
    .mockResolvedValueOnce(readResponse(initial))
  await client.load()
  await client.send(current(), { action: 'answer', data: { pointId: 'p1', answerIds: ['a'] } })
  expect(current()).toEqual(initial)
  expect(client.getSnapshot().paused).toBe(true)
  await client.send(current(), { action: 'advance' })
  await client.load()
  expect(client.getSnapshot().paused).toBe(false)
  expect(request.mock.calls.map(([, o]) => o?.method ?? 'GET')).toEqual(['GET', 'POST', 'GET'])
})

it('не принимает подтверждение движения, пропускающее остановку', async () => {
  const { client, request, current } = setup()
  const initial = journey('travelling', 1)
  request.mockResolvedValueOnce(readResponse(initial))
    .mockResolvedValueOnce(Response.json({ ...journey('travelling', 3), revision: initial.revision + 1 }))
  await client.load()
  await client.send(current(), { action: 'advance' })
  expect(current()).toEqual(initial)
  expect(client.getSnapshot().paused).toBe(true)
})

it.each<[object, Command]>([
  [form, { action: 'start', checkout: { accountId: 'owner-1', offlineBinding: 'session-1', tripId: 'trip-01' } }],
  [empty, { action: 'reveal', data: { offerId: 'gone' } }],
  [journey('revealed'), { action: 'search', data: demoSearch }],
  [journey('travelling', 1), { action: 'answer', data: { pointId: 'p2', answerIds: ['a'] } }],
  [journey('travelling', 3), { action: 'finish' }],
  [journey('travelling', 5), { action: 'advance' }],
])('не отправляет недоступную команду, случай %#', async (page, command) => {
  const { client, request, current } = setup()
  request.mockResolvedValueOnce(readResponse(page))
  await client.load()
  await client.send(current(), command)
  expect(request).toHaveBeenCalledTimes(1)
  expect(current()).toEqual(page)
  expect(client.getSnapshot().warning).toBe('')
})

it('не заменяет поездку ответом с открыткой за нерешенное задание', async () => {
  const { client, request, current } = setup()
  const first = journey('travelling', 1)
  const broken = { ...journey('travelling', 2),
    passport: [{ pointId: 'p1', title: 'Снег', imagePath: '/snow.svg' }] }
  request.mockResolvedValueOnce(readResponse(first)).mockResolvedValueOnce(Response.json(broken))
  await client.load()
  await client.send(current(), { action: 'advance' })
  expect(current()).toEqual(first)
  expect(client.getSnapshot().paused).toBe(true)
})

it('после пятой точки останавливает движение и не отправляет ответ за уже полученную открытку', async () => {
  const { client, request, current } = setup()
  const trip = journey('travelling', 5)
  const points = trip.route.points.map((point, i) =>
    i === 0 && 'task' in point ? { ...point, task: { ...point.task, result: 'correct', attempts: 1 } } : point)
  const last = {
    ...trip, route: { ...trip.route, points },
    passport: [{ pointId: 'p1', title: 'Снег', imagePath: '/snow.svg' }],
  }
  request.mockResolvedValueOnce(readResponse(last))
  await client.load()
  expect(current()).toEqual(last)
  expect(client.getSnapshot().paused).toBe(true)
  await client.send(current(), { action: 'answer', data: { pointId: 'p1', answerIds: ['a'] } })
  expect(request).toHaveBeenCalledTimes(1)
})
