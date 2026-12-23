import { act, fireEvent, screen, within } from '@testing-library/react'
import userEvent from '@testing-library/user-event'
import { afterEach, expect, it, vi } from 'vitest'
import { openTrip as open, tripResponse } from '@/test/trip'
import { journey } from '@/test/adventure'
import started from '../../../../docs/api/fixtures/started.json'
import travelling from '../../../../docs/api/fixtures/travelling.json'
import finished from '../../../../docs/api/fixtures/finished.json'

const endpoint = '/api/v1/adventure'
const button = (name: string | RegExp) => screen.getByRole('button', { name })
const stops = () => within(screen.getByRole('list', { name: 'Остановки маршрута' }))
const step = () => button('Дальше')
const tick = (ms: number) => act(() => vi.advanceTimersByTimeAsync(ms))

afterEach(() => {
  window.history.replaceState(null, '', '/')
  vi.restoreAllMocks()
})

it('показывает пять закрытых точек и ждет подтверждения ручного шага', async () => {
  const pending = Promise.withResolvers<Response>()
  const request = await open(started)
  request.mockReturnValueOnce(pending.promise)
  expect(screen.getByText('Симуляция')).toBeVisible()
  expect(stops().getAllByRole('button')).toHaveLength(5)
  for (const point of stops().getAllByRole('button')) expect(point).toBeDisabled()
  const markers = within(screen.getByRole('group', { name: 'Карта маршрута' })).getAllByRole('button')
  expect(markers).toHaveLength(5)
  started.route.points.forEach(({ name, x, y }, index) => {
    expect(markers[index]).toHaveAccessibleName('На карте, ' + name + ', закрыта')
    expect(markers[index]).toHaveStyle({ left: x * 100 + '%', top: y * 100 + '%' })
  })
  expect(screen.getByText('0 из 5')).toBeVisible()
  fireEvent.click(step())
  fireEvent.click(step())
  expect(request).toHaveBeenCalledTimes(2)
  expect(request).toHaveBeenLastCalledWith(endpoint + '/advance',
    expect.objectContaining({ method: 'POST', body: JSON.stringify({ revision: 3 }) }))
  expect(screen.getByText('0 из 5')).toBeVisible()
  expect(step()).toBeDisabled()
  const first = travelling.route.points[0]!
  const points = [{ ...first, task: { ...first.task, attempts: 0, result: 'unanswered' } },
    ...started.route.points.slice(1)]
  await act(async () => pending.resolve(Response.json({ ...started, revision: 4, position: 1,
    route: { ...started.route, points } })))
  expect(screen.getByText('1 из 5')).toBeVisible()
  expect(stops().getByRole('button', { name: /Утренний перрон/ })).toHaveAttribute('aria-current', 'step')
})

it('после быстрого ответа двойной клик не открывает вторую точку', async () => {
  const request = await open(journey('travelling'))
  request.mockResolvedValueOnce(Response.json(journey('travelling', 1)))
  await userEvent.setup().dblClick(step())
  expect(request).toHaveBeenCalledTimes(2)
  expect(screen.getByText('1 из 5')).toBeVisible()
})

it.each(['город', 'порядок точек', 'набор открыток', 'название открытки'])('не принимает шаг, изменивший %s', async change => {
  const initial = journey('travelling', 1)
  const next = journey('travelling', 2)
  const earned = { pointId: 'p1', title: 'Первая', imagePath: '/p1.svg' }
  const first = initial.route.points[0]!
  if (!('task' in first)) throw new Error('Начальное состояние требует открытую первую точку')
  const solved = { ...first, task: { ...first.task, attempts: 1, result: 'correct' } }
  const request = await open({ ...initial, passport: [earned],
    route: { ...initial.route, points: [solved, ...initial.route.points.slice(1)] } })
  const points = [solved, ...next.route.points.slice(1)]
  if (change === 'название открытки') earned.title = 'Другая'
  if (change === 'порядок точек') [points[3], points[4]] = [points[4]!, points[3]!]
  const route = { destination: change === 'город' ? 'Калуга' : next.route.destination, points }
  request.mockResolvedValueOnce(Response.json(change === 'набор открыток' ? next : { ...next, route, passport: [earned] }))
  await act(async () => { fireEvent.click(step()) })
  expect(screen.getByText('1 из 5')).toBeVisible()
  expect(screen.getByText('1 открытка')).toBeVisible()
  expect(screen.getByText('Ярославль')).toBeVisible()
  expect(step()).toBeDisabled()
  expect(button('Обновить данные')).toBeVisible()
})

it('открывает пройденное место с клавиатуры и с карты, сохраняя позицию и паспорт', async () => {
  const user = userEvent.setup()
  const request = await open(travelling)
  expect(screen.getByText('3 из 5')).toBeVisible()
  expect(screen.getByText('1 открытка')).toBeVisible()
  const first = stops().getByRole('button', { name: /Утренний перрон/ })
  const current = stops().getByRole('button', { name: /Снежный мост/ })
  expect(current).toHaveAttribute('aria-current', 'step')
  expect(stops().getByRole('button', { name: /Вечерние огни/ })).toBeDisabled()
  first.focus()
  await user.keyboard('{Enter}')
  expect(screen.getByRole('dialog')).toHaveTextContent(/проводник поднял синий фонарь/)
  await user.keyboard('{Escape}')
  expect(first).toHaveFocus()
  await user.click(button(/На карте.*Снежный мост/))
  expect(screen.getByRole('dialog')).toHaveTextContent(travelling.route.points[2]!.story!)
  await user.click(button('К маршруту'))
  expect(current).toHaveAttribute('aria-current', 'step')
  expect(request).toHaveBeenCalledTimes(1)
})

it('меняет интервал, не дублирует шаг при совпадении с таймером и останавливается на пятой', async () => {
  vi.useFakeTimers()
  const request = await open(journey('travelling'))
  for (let i = 1; i <= 5; i++) request.mockResolvedValueOnce(Response.json(journey('travelling', i)))
  fireEvent.click(button('Поехали'))
  await tick(14999)
  expect(request).toHaveBeenCalledTimes(1)
  await tick(1)
  fireEvent.click(step())
  expect(request).toHaveBeenCalledTimes(2)
  fireEvent.click(button('Ускоренная скорость'))
  await tick(4999)
  expect(request).toHaveBeenCalledTimes(2)
  for (const delay of [1, 5000, 5000, 5000]) await tick(delay)
  expect(screen.getByText('Поезд прибыл')).toBeVisible()
  expect(screen.getByText('5 из 5')).toBeVisible()
  expect(screen.queryByRole('button', { name: 'Дальше' })).toBeNull()
  expect(screen.queryByRole('group', { name: 'Скорость поезда' })).toBeNull()
  await tick(60000)
  expect(request.mock.calls.slice(1).map(([url]) => url)).toEqual(Array(5).fill(endpoint + '/advance'))
  fireEvent.click(stops().getByRole('button', { name: /Остановка 5/ }))
  expect(screen.getByRole('dialog')).toHaveTextContent('Что за окном?')
  fireEvent.click(button('К маршруту'))
  fireEvent.click(button('Последняя история'))
  expect(screen.getByRole('dialog')).toHaveAccessibleName('Остановка 5')
  expect(request).toHaveBeenCalledTimes(6)
})

it('прерывает отсчет в скрытой вкладке, при чтении и на ручной паузе', async () => {
  vi.useFakeTimers()
  const hidden = vi.spyOn(document, 'hidden', 'get').mockReturnValue(false)
  const request = await open(journey('travelling', 2))
  request.mockResolvedValueOnce(Response.json(journey('travelling', 3)))
  fireEvent.click(button('Продолжить'))
  await tick(14000)
  hidden.mockReturnValue(true)
  fireEvent(document, new Event('visibilitychange'))
  await tick(60000)
  hidden.mockReturnValue(false)
  fireEvent(document, new Event('visibilitychange'))
  await tick(2000)
  const first = stops().getByRole('button', { name: /Остановка 1/ })
  fireEvent.click(first)
  await tick(30000)
  fireEvent.click(button('К маршруту'))
  fireEvent.click(button('Пауза'))
  fireEvent.click(first)
  fireEvent.click(button('К маршруту'))
  await tick(30000)
  expect(request).toHaveBeenCalledTimes(1)
  fireEvent.click(button('Продолжить'))
  await tick(15000)
  expect(screen.getByText('3 из 5')).toBeVisible()
  expect(request).toHaveBeenCalledTimes(2)
})

it.each([3, 4])('сверяет позицию %i через GET после пропажи ответа и не повторяет POST', async position => {
  vi.useFakeTimers()
  const request = await open(journey('travelling', 3))
  request.mockRejectedValueOnce(new TypeError('offline'))
    .mockResolvedValueOnce(tripResponse(journey('travelling', position)))
  fireEvent.click(button('Продолжить'))
  await tick(15000)
  expect(screen.getByText('3 из 5')).toBeVisible()
  expect(step()).toBeDisabled()
  await tick(60000)
  fireEvent.click(button('Обновить данные'))
  await tick(0)
  expect(screen.getByText(position + ' из 5')).toBeVisible()
  expect(step()).toBeEnabled()
  expect(request.mock.calls.map(([url]) => url)).toEqual([endpoint, endpoint + '/advance', endpoint])
  request.mockResolvedValueOnce(Response.json(journey('travelling', position + 1)))
  await tick(14999)
  expect(request).toHaveBeenCalledTimes(3)
  await tick(1)
  expect(screen.getByText(position + 1 + ' из 5')).toBeVisible()
})

it.each([3, 4])('после 409 не переносит таймер в новую поездку на позиции %i', async position => {
  vi.useFakeTimers()
  const request = await open(travelling)
  const restored = structuredClone(travelling)
  restored.position = position
  restored.revision = 13 + position
  restored.passport = []
  if (position === 4) restored.route.points[3] = structuredClone(finished.route.points[3]!)
  for (const point of restored.route.points.slice(0, position)) {
    Object.assign(point.task!, { attempts: 0, result: 'unanswered' })
  }
  request.mockResolvedValueOnce(new Response(null, { status: 409 }))
    .mockResolvedValueOnce(tripResponse(restored))
  fireEvent.click(button('Ускоренная скорость'))
  fireEvent.click(button('Продолжить'))
  await tick(5000)
  fireEvent.click(button('Обновить данные'))
  await tick(0)
  expect(screen.getByText(position + ' из 5')).toBeVisible()
  expect(screen.getByText('0 открыток')).toBeVisible()
  await tick(15000)
  expect(request.mock.calls.map(([url]) => url)).toEqual([endpoint, endpoint + '/advance', endpoint])
  expect(button('Обычная скорость')).toHaveAttribute('aria-pressed', 'true')
  request.mockResolvedValueOnce(new Response(null, { status: 409 }))
  fireEvent.click(button('Продолжить'))
  await tick(15000)
  expect(request).toHaveBeenLastCalledWith(endpoint + '/advance',
    expect.objectContaining({ body: JSON.stringify({ revision: restored.revision }) }))
})

it('не продолжает новую поездку с той же позицией и тем же пустым паспортом', async () => {
  vi.useFakeTimers()
  const page = journey('travelling', 3)
  const request = await open(page)
  request.mockResolvedValueOnce(new Response(null, { status: 409 }))
    .mockResolvedValueOnce(tripResponse({ ...page, revision: 13 }))
  fireEvent.click(button('Продолжить'))
  await tick(15000)
  fireEvent.click(button('Обновить данные'))
  await tick(15000)
  expect(button('Продолжить')).toBeEnabled()
  expect(request).toHaveBeenCalledTimes(3)
})

it.each(['открытка', 'попытка'])('закрывает историю, если на той же позиции потеряна %s', async loss => {
  vi.useFakeTimers()
  const request = await open(travelling)
  const restored = structuredClone(travelling)
  restored.revision++
  if (loss === 'открытка') {
    restored.route.points[0]!.task!.result = 'incorrect'
    restored.passport = []
  } else {
    restored.route.points[0]!.task!.attempts = 1
  }
  request.mockResolvedValueOnce(tripResponse(restored))
  fireEvent.click(button('Продолжить'))
  fireEvent.click(button(/На карте, Снежный мост/))
  fireEvent(window, new Event('offline'))
  fireEvent(window, new Event('online'))
  fireEvent.click(button('Обновить данные'))
  await tick(0)
  expect(screen.queryByRole('dialog')).toBeNull()
  expect(button('Продолжить')).toBeEnabled()
  await tick(15000)
  expect(request).toHaveBeenCalledTimes(2)
})

it('останавливается при отключении сети и ждет сверки с сервером', async () => {
  vi.useFakeTimers()
  const request = await open(journey('travelling', 2))
  fireEvent.click(button('Продолжить'))
  fireEvent(window, new Event('offline'))
  await tick(30000)
  fireEvent(window, new Event('online'))
  await tick(30000)
  expect(step()).toBeDisabled()
  expect(button('Обновить данные')).toBeEnabled()
  expect(request).toHaveBeenCalledTimes(1)
})

it('при возврате в начало того же маршрута сбрасывает движение и выбранную историю', async () => {
  vi.useFakeTimers()
  const request = await open(journey('travelling', 2))
  request.mockResolvedValueOnce(tripResponse({ ...journey('travelling'), revision: 12 }))
    .mockResolvedValueOnce(Response.json({ ...journey('travelling', 1), revision: 13 }))
  fireEvent.click(button('Продолжить'))
  fireEvent.click(button(/На карте, Остановка 1/))
  fireEvent(window, new Event('offline'))
  fireEvent(window, new Event('online'))
  fireEvent.click(button('Обновить данные'))
  await tick(0)
  expect(button('Поехали')).toBeEnabled()
  await tick(15000)
  expect(request).toHaveBeenCalledTimes(2)
  fireEvent.click(step())
  await tick(0)
  expect(screen.getByText('1 из 5')).toBeVisible()
  expect(screen.queryByRole('dialog')).toBeNull()
})

it('после смены маршрута при восстановлении ждет решения пользователя о движении', async () => {
  vi.useFakeTimers()
  const request = await open(journey('travelling', 1))
  const restored = journey('travelling', 2)
  restored.route.destination = 'Калуга'
  request.mockResolvedValueOnce(new Response(null, { status: 409 }))
    .mockResolvedValueOnce(tripResponse(restored))
  fireEvent.click(button('Продолжить'))
  await tick(15000)
  fireEvent.click(button('Обновить данные'))
  await tick(0)
  await tick(30000)
  expect(screen.getByText('Калуга')).toBeVisible()
  expect(button('Продолжить')).toBeEnabled()
  expect(request).toHaveBeenCalledTimes(3)
})

it('отменяет шаг при обрыве, позднее подтверждение не затирает данные после GET', async () => {
  vi.useFakeTimers()
  const request = await open(journey('travelling', 2))
  const late = Promise.withResolvers<Response>()
  request.mockReturnValueOnce(late.promise).mockResolvedValueOnce(tripResponse(journey('travelling', 4)))
  fireEvent.click(step())
  fireEvent(window, new Event('offline'))
  expect(request.mock.calls[1]?.[1]?.signal?.aborted).toBe(true)
  fireEvent(window, new Event('online'))
  fireEvent.click(button('Обновить данные'))
  await tick(0)
  await act(async () => late.resolve(Response.json(journey('travelling', 3))))
  expect(screen.getByText('4 из 5')).toBeVisible()
  expect(request).toHaveBeenCalledTimes(3)
})

it.each([409, 503, 401])('при HTTP %i прекращает автопродвижение и учитывает потерю сессии', async status => {
  vi.useFakeTimers()
  const request = await open(journey('travelling', 2))
  request.mockResolvedValueOnce(new Response(null, { status }))
  fireEvent.click(button('Продолжить'))
  await tick(15000)
  await tick(60000)
  if (status === 401) {
    expect(screen.queryByText('Ярославль')).toBeNull()
    expect(screen.queryByRole('list')).toBeNull()
  } else {
    expect(step()).toBeDisabled()
    expect(screen.getByText('2 из 5')).toBeVisible()
  }
  expect(button('Обновить данные')).toBeEnabled()
  expect(request).toHaveBeenCalledTimes(2)
})

it('при повторном старте того же маршрута сбрасывает таймер и скорость', async () => {
  vi.useFakeTimers()
  const request = await open(journey('travelling', 3))
  request.mockResolvedValueOnce(new Response(null, { status: 409 }))
    .mockResolvedValueOnce(tripResponse({ ...journey('travelling', 0), revision: 13 }))
  fireEvent.click(button('Ускоренная скорость'))
  fireEvent.click(button('Продолжить'))
  await tick(5000)
  fireEvent.click(button('Обновить данные'))
  await tick(0)
  await tick(30000)
  expect(request).toHaveBeenCalledTimes(3)
  expect(button('Поехали')).toBeEnabled()
  expect(button('Обычная скорость')).toHaveAttribute('aria-pressed', 'true')
})

it('убирает ошибку шага после восстановления на пятой остановке', async () => {
  const request = await open(journey('travelling', 4))
  request.mockResolvedValueOnce(Response.json({ fields: { body: 'Шаг недоступен' } }, { status: 422 }))
    .mockResolvedValueOnce(tripResponse(journey('travelling', 5)))
  await act(async () => { fireEvent.click(step()) })
  expect(screen.getByRole('alert')).toHaveTextContent('Шаг недоступен')
  fireEvent(window, new Event('offline'))
  await act(async () => { fireEvent.click(button('Обновить данные')) })
  expect(screen.getByText('Поезд прибыл')).toBeVisible()
  expect(screen.queryByRole('alert')).toBeNull()
})

it('на время просмотра правил таймер остановлен', async () => {
  vi.useFakeTimers()
  const request = await open(journey('travelling', 2))
  fireEvent.click(button('Продолжить'))
  fireEvent.click(button('Об игре'))
  await tick(20000)
  fireEvent.click(button('Закрыть'))
  expect(request).toHaveBeenCalledTimes(1)
  request.mockResolvedValueOnce(Response.json(journey('travelling', 3)))
  await tick(15000)
  expect(screen.getByText('3 из 5')).toBeVisible()
})

it('при 422 сообщает причину и не повторяет отклоненный шаг по таймеру', async () => {
  vi.useFakeTimers()
  const request = await open(journey('travelling', 2))
  request.mockResolvedValueOnce(Response.json({ fields: { body: 'Шаг недоступен' } }, { status: 422 }))
  fireEvent.click(button('Продолжить'))
  await tick(15000)
  expect(screen.getByRole('alert')).toHaveTextContent('Шаг недоступен')
  await tick(30000)
  expect(request).toHaveBeenCalledTimes(2)
  expect(screen.getByText('2 из 5')).toBeVisible()
})
