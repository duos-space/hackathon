import { expect, it, vi } from 'vitest'
import { empty, form, journey, newSessionResponse, offer } from '@/test/adventure'
import { demoSearch } from '@/features/search/search'
import { createAdventureClient } from './client'
import type { Command } from './adventure'

const endpoint = '/api/v1/adventure'

function setup() {
  const request = vi.fn<typeof fetch>()
  vi.stubGlobal('fetch', request)
  const client = createAdventureClient()
  const current = () => client.getSnapshot().adventure!
  return { request, client, current }
}

it('подставляет подтвержденную ревизию для каждой команды и работает с cookie сайта', async () => {
  const { client, request, current } = setup()
  const route = journey('travelling', 5)
  const responses = [
    form, { ...empty, offers: [offer(1)] }, journey('revealed'), journey('travelling'),
    journey('travelling', 1), journey('travelling', 1),
    journey('travelling', 2), journey('travelling', 3), journey('travelling', 4), route,
    journey('finished', 5), form,
  ]
  for (const [revision, response] of responses.entries()) {
    request.mockResolvedValueOnce(Response.json({ ...response, revision }))
  }
  await client.load()
  await client.send(current(), { action: 'search', data: empty.search })
  await client.send(current(), { action: 'reveal', data: { offerId: '1' } })
  await client.send(current(), { action: 'start' })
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
    const data = JSON.parse(String(options?.body))
    expect(data.revision).toBe(index - 1)
    if (index === 5) expect(data).toEqual({ revision: 4, pointId: 'p1', answerIds: ['a'] })
  })
  expect(current()).toEqual({ ...form, revision: 11 })
})

it('отсекает двойную отправку, конкурирующий перезапуск и команды от старого экрана', async () => {
  const { client, request, current } = setup()
  const pending = Promise.withResolvers<Response>()
  request.mockResolvedValueOnce(Response.json(form)).mockReturnValueOnce(pending.promise)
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
  const late = Promise.withResolvers<Response>()
  request.mockReturnValueOnce(late.promise).mockResolvedValueOnce(Response.json(empty))
  const oldRead = client.load()
  await client.load()
  expect(request.mock.calls[0]?.[1]?.signal?.aborted).toBe(true)
  if (kind === 'ответ') late.resolve(Response.json({ ...form, revision: 100 }))
  else if (kind === 'новая сессия') late.resolve(newSessionResponse())
  else late.reject(new TypeError())
  await oldRead
  expect(current()).toEqual(empty)
  expect(client.getSnapshot().warning).toBeFalsy()
})

it.each([409, 503, 'обрыв'])('сохраняет поездку и блокирует движение до GET при ошибке %s', async error => {
  const { client, request, current } = setup()
  const initial = journey('travelling', 2)
  request.mockResolvedValueOnce(Response.json(initial))
  if (typeof error === 'number') request.mockResolvedValueOnce(new Response(null, { status: error }))
  else request.mockRejectedValueOnce(new TypeError('offline'))
  request.mockResolvedValueOnce(new Response(null, { status: 503 }))
    .mockResolvedValueOnce(Response.json(journey('travelling', 3)))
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
  request.mockResolvedValueOnce(Response.json(empty)).mockResolvedValueOnce(Response.json(form))
    .mockResolvedValueOnce(Response.json(empty)).mockResolvedValueOnce(new Response(null, { status: 401 }))
    .mockResolvedValueOnce(Response.json(form))
  await client.load()
  await client.load()
  expect(current()).toEqual(empty)
  await client.load()
  await client.send(current(), { action: 'restart' })
  expect(client.getSnapshot().warning).toContain('Сессия завершилась')
  await client.load()
  expect(current()).toEqual(form)
})

it('отклоняет меньшую ревизию после 503 без признака создания сессии', async () => {
  const { client, request, current } = setup()
  request.mockResolvedValueOnce(Response.json(empty))
    .mockResolvedValueOnce(new Response(null, { status: 503 }))
    .mockResolvedValueOnce(Response.json(form))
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
  request.mockResolvedValueOnce(Response.json(journey('travelling', 3)))
    .mockResolvedValueOnce(newSessionResponse(data))
    .mockResolvedValueOnce(Response.json(form))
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
  client.dispose()
  expect(request.mock.calls[0]?.[1]?.signal?.aborted).toBe(true)
  pending.resolve(Response.json(empty))
  await read
  expect(current()).toBeUndefined()
})

it('по тайм-ауту блокирует запись, запоздалое подтверждение не заменяет успешное чтение', async () => {
  vi.useFakeTimers()
  const { client, request, current } = setup()
  const late = Promise.withResolvers<Response>()
  request.mockResolvedValueOnce(Response.json(empty))
    .mockReturnValueOnce(late.promise)
    .mockResolvedValueOnce(Response.json({ ...empty, revision: 3 }))
  await client.load()
  const command = client.send(current(), { action: 'restart' })
  await vi.advanceTimersByTimeAsync(8000)
  expect(request.mock.calls[1]?.[1]?.signal?.aborted).toBe(true)
  expect(client.getSnapshot().warning).toContain('Обновите данные')
  expect(client.getSnapshot().pending).toBeNull()
  await client.send(current(), { action: 'restart' })
  await client.load()
  late.resolve(Response.json({ ...form, revision: 2 }))
  await command
  expect(current().revision).toBe(3)
  expect(request.mock.calls.map(([, o]) => o?.method ?? 'GET')).toEqual(['GET', 'POST', 'GET'])
})

it('не принимает подтверждение движения, пропускающее остановку', async () => {
  const { client, request, current } = setup()
  const initial = journey('travelling', 1)
  request.mockResolvedValueOnce(Response.json(initial))
    .mockResolvedValueOnce(Response.json({ ...journey('travelling', 3), revision: initial.revision + 1 }))
  await client.load()
  await client.send(current(), { action: 'advance' })
  expect(current()).toEqual(initial)
  expect(client.getSnapshot().paused).toBe(true)
})

it.each<[object, Command]>([
  [form, { action: 'start' }],
  [empty, { action: 'reveal', data: { offerId: 'gone' } }],
  [journey('revealed'), { action: 'search', data: demoSearch }],
  [journey('travelling', 1), { action: 'answer', data: { pointId: 'p2', answerIds: ['a'] } }],
  [journey('travelling', 3), { action: 'finish' }],
  [journey('travelling', 5), { action: 'advance' }],
])('не отправляет недоступную команду, случай %#', async (page, command) => {
  const { client, request, current } = setup()
  request.mockResolvedValueOnce(Response.json(page))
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
  request.mockResolvedValueOnce(Response.json(first)).mockResolvedValueOnce(Response.json(broken))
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
  request.mockResolvedValueOnce(Response.json(last))
  await client.load()
  expect(current()).toEqual(last)
  expect(client.getSnapshot().paused).toBe(true)
  await client.send(current(), { action: 'answer', data: { pointId: 'p1', answerIds: ['a'] } })
  expect(request).toHaveBeenCalledTimes(1)
})
