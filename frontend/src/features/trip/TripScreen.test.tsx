import { act, fireEvent, screen, waitFor, within } from '@testing-library/react'
import userEvent from '@testing-library/user-event'
import { afterEach, expect, it, vi } from 'vitest'
import { openTrip as open, tripResponse } from '@/test/trip'
import { generation, journey } from '@/test/adventure'
import { marker } from '@/features/offline/storage'
import { layout, localGeometry } from './map'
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
  expect(screen.getByRole('link', { name: /OpenStreetMap/ })).toHaveAttribute('href', 'https://www.openstreetmap.org/copyright')
  const { pins } = layout(localGeometry(started.route.points)!, 600, 400)
  started.route.points.forEach(({ name }, index) => {
    expect(markers[index]).toHaveAccessibleName('На карте, ' + name + ', закрыта')
    expect(markers[index]).toHaveStyle({ left: pins[index]!.x + 'px', top: pins[index]!.y + 'px' })
  })
  expect(screen.getByText('0 из 5')).toBeVisible()
  fireEvent.click(step())
  fireEvent.click(step())
  await waitFor(() => expect(request).toHaveBeenCalledTimes(2))
  expect(request).toHaveBeenLastCalledWith(endpoint + '/advance',
    expect.objectContaining({ method: 'POST', body: JSON.stringify({ revision: 3 }) }))
  expect(screen.getByText('0 из 5')).toBeVisible()
  expect(step()).toHaveAttribute('aria-disabled', 'true')
  const first = travelling.route.points[0]!
  const points = [{ ...first, task: { ...first.task, attempts: 0, result: 'unanswered' } },
    ...started.route.points.slice(1)]
  await act(async () => pending.resolve(Response.json({ ...started, revision: 4, position: 1,
    route: { ...started.route, points } })))
  expect(screen.getByText('1 из 5')).toBeVisible()
  expect(stops().getByRole('button', { name: /Утренний перрон/ })).toHaveAttribute('aria-current', 'step')
})

it('в начале поездки возвращает экран к заголовку, а на остановках сохраняет прокрутку и фокус', async () => {
  const scroll = vi.fn()
  vi.stubGlobal('scrollTo', scroll)
  vi.stubGlobal('scrollY', 320)
  const request = await open(journey('travelling'))
  expect(screen.getByRole('heading', { name: 'Поездка идет' })).toHaveFocus()
  expect(scroll).toHaveBeenCalledWith(0, 0)
  scroll.mockClear()
  expect(screen.queryByRole('button', { name: /^Открыть историю/ })).toBeNull()
  request.mockResolvedValueOnce(Response.json(journey('travelling', 1)))
  const user = userEvent.setup()
  await user.click(step())
  const action = button('Открыть историю · Остановка 1')
  expect(step()).toHaveFocus()
  await user.click(action)
  expect(screen.getByRole('dialog')).toHaveAccessibleName('Остановка 1')
  await user.click(button('К маршруту'))
  expect(action).toHaveFocus()
  expect(scroll).not.toHaveBeenCalled()
})

it('обновляет кнопку истории на следующей остановке и останавливает поезд на время чтения', async () => {
  vi.useFakeTimers()
  const request = await open(journey('travelling', 1))
  request.mockResolvedValueOnce(Response.json(journey('travelling', 2)))
  fireEvent.click(button('Ускоренная скорость'))
  fireEvent.click(button('Продолжить'))
  await tick(5000)
  expect(screen.queryByRole('button', { name: 'Открыть историю · Остановка 1' })).toBeNull()
  fireEvent.click(button('Открыть историю · Остановка 2'))
  expect(screen.getByRole('dialog')).toHaveAccessibleName('Остановка 2')
  await tick(10000)
  expect(request).toHaveBeenCalledTimes(2)
})

it('отличает собранную открытку от пропущенного задания после восстановления', async () => {
  await open(travelling)
  const buttons = stops().getAllByRole('button')
  expect(buttons[0]).toHaveAccessibleName(/Пройдена.*Открытка получена/)
  expect(buttons[1]).toHaveAccessibleName(/Пройдена.*Открыть историю и задание/)
  expect(buttons[2]).toHaveAccessibleName(/Текущая остановка.*Открыть историю и задание/)
  expect(buttons[2]).toHaveAttribute('aria-current', 'step')
  expect(buttons[3]).toHaveAccessibleName(/Закрыта/)
  expect(stops().getAllByText('Открытка получена')).toHaveLength(1)
})

it('для неизвестного каталога сохраняет схему по долям изображения без ложной атрибуции', async () => {
  const points = started.route.points.map(point => ({ ...point, pointId: 'other-' + point.pointId }))
  await open({ ...started, route: { ...started.route, points } })
  const map = within(screen.getByRole('group', { name: 'Карта маршрута' }))
  const markers = map.getAllByRole('button')
  points.forEach(({ x, y }, i) => {
    expect(markers[i]).toHaveStyle({ left: x * 100 + '%', top: y * 100 + '%' })
  })
  expect(map.queryByRole('link')).toBeNull()
})

it('сохраняет фокус при ручном шаге и игнорирует повторный Enter до ответа', async () => {
  const user = userEvent.setup()
  const pending = Promise.withResolvers<Response>()
  const request = await open(journey('travelling', 1))
  request.mockReturnValueOnce(pending.promise)
  step().focus()
  await user.keyboard('{Enter}')
  expect(step()).toBeEnabled()
  expect(step()).toHaveAttribute('aria-disabled', 'true')
  expect(step()).toHaveFocus()
  await user.keyboard('{Enter}')
  expect(request).toHaveBeenCalledTimes(2)
  await act(async () => pending.resolve(Response.json(journey('travelling', 2))))
  expect(screen.getByText('2 из 5')).toBeVisible()
  expect(step()).toHaveFocus()
  expect(step()).not.toHaveAttribute('aria-disabled', 'true')
})

it.each([true, false])('при прибытии учитывает, остался ли фокус на кнопке шага (%s)', async stay => {
  const user = userEvent.setup()
  const pending = Promise.withResolvers<Response>()
  const request = await open(journey('travelling', 4))
  request.mockReturnValueOnce(pending.promise)
  step().focus()
  await user.keyboard('{Enter}')
  if (!stay) await user.tab()
  const first = stops().getByRole('button', { name: /Остановка 1/ })
  if (!stay) expect(first).toHaveFocus()
  await act(async () => pending.resolve(Response.json(journey('travelling', 5))))
  expect(stay ? button('Последняя история') : first).toHaveFocus()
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

it.each(['тип', 'вопрос', 'id', 'текст', 'порядок', 'число вариантов'])(
  'отклоняет изменение открытого задания (%s) до сверки через GET', async change => {
    const initial = journey('travelling', 1)
    const next = journey('travelling', 2)
    const first = next.route.points[0]!
    if (!('task' in first)) throw new Error('Ожидалось открытое задание')
    const { task } = first
    if (change === 'тип') task.type = 'multiple'
    if (change === 'вопрос') task.question = 'Другой вопрос'
    if (change === 'id') task.options[0]!.id = 'c'
    if (change === 'текст') task.options[1]!.text = 'Город'
    if (change === 'порядок') task.options.reverse()
    if (change === 'число вариантов') task.options.push({ id: 'c', text: 'Город' })
    const request = await open(initial)
    request.mockResolvedValueOnce(Response.json(next)).mockResolvedValueOnce(tripResponse(initial))
    await act(async () => { fireEvent.click(step()) })
    expect(screen.getByText('1 из 5')).toBeVisible()
    expect(step()).toBeDisabled()
    fireEvent.click(stops().getByRole('button', { name: /Остановка 1/ }))
    fireEvent.click(button('К заданию'))
    expect(screen.getByRole('dialog')).toHaveTextContent('Что за окном?')
    fireEvent.click(button('К маршруту'))
    await act(async () => { fireEvent.click(button('Обновить данные')) })
    expect(step()).toBeEnabled()
    expect(request.mock.calls.map(([url]) => url)).toEqual([endpoint, endpoint + '/advance', endpoint])
  },
)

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
  expect(screen.queryByRole('button', { name: /^Открыть историю/ })).toBeNull()
  expect(screen.getByText('5 из 5')).toBeVisible()
  expect(screen.queryByRole('button', { name: 'Дальше' })).toBeNull()
  expect(screen.queryByRole('group', { name: 'Скорость поезда' })).toBeNull()
  await tick(60000)
  expect(request.mock.calls.slice(1).map(([url]) => url)).toEqual(Array(5).fill(endpoint + '/advance'))
  fireEvent.click(stops().getByRole('button', { name: /Остановка 5/ }))
  fireEvent.click(button('К заданию'))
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
  fireEvent.click(button('К заданию'))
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

it.each(['К маршруту', 'Escape'])('после обрыва во время чтения возвращает фокус к восстановлению (%s)', async close => {
  const user = userEvent.setup()
  const request = await open(travelling)
  request.mockResolvedValueOnce(tripResponse(travelling))
  await user.click(stops().getByRole('button', { name: /Снежный мост/ }))
  fireEvent(window, new Event('offline'))
  fireEvent(window, new Event('online'))
  expect(screen.getByRole('dialog')).toContainElement(document.activeElement as HTMLElement)
  if (close === 'Escape') await user.keyboard('{Escape}')
  else await user.click(button('К маршруту'))
  expect(screen.getByRole('alert')).toHaveFocus()
  expect(step()).toBeDisabled()
  await user.tab()
  expect(button('Обновить данные')).toHaveFocus()
  await user.keyboard('{Enter}')
  expect(step()).toBeEnabled()
  expect(request.mock.calls.map(([url]) => url)).toEqual([endpoint, endpoint])
})

it.each([generation, 'b'.repeat(43)])('после 409 ждет запуска и отправляет поколение последнего GET (%s)', async id => {
  vi.useFakeTimers()
  const initial = journey('travelling', 3)
  const request = await open(initial)
  request.mockResolvedValueOnce(new Response(null, { status: 409 }))
    .mockResolvedValueOnce(tripResponse(initial, id))
    .mockResolvedValueOnce(Response.json(journey('travelling', 4)))
  fireEvent.click(button('Ускоренная скорость'))
  fireEvent.click(button('Продолжить'))
  await tick(5000)
  expect(request.mock.calls[1]?.[1]?.headers).toMatchObject({ 'X-Adventure-Generation': generation })
  fireEvent.click(button('Обновить данные'))
  await tick(0)
  await tick(15000)
  expect(request.mock.calls.map(([url]) => url)).toEqual([endpoint, endpoint + '/advance', endpoint])
  fireEvent.click(button('Продолжить'))
  await tick(15000)
  expect(request.mock.calls[3]?.[1]?.headers).toMatchObject({ 'X-Adventure-Generation': id })
  expect(request).toHaveBeenCalledTimes(4)
  expect(screen.getByText('4 из 5')).toBeVisible()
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

it.each([0, 1])('при возврате на позицию %i того же маршрута ждет ручного запуска', async position => {
  vi.useFakeTimers()
  const request = await open(journey('travelling', 3))
  request.mockResolvedValueOnce(new Response(null, { status: 409 }))
    .mockResolvedValueOnce(tripResponse({ ...journey('travelling', position), revision: 13 }))
  fireEvent.click(button('Ускоренная скорость'))
  fireEvent.click(button('Продолжить'))
  await tick(5000)
  fireEvent.click(button('Обновить данные'))
  await tick(0)
  await tick(15000)
  expect(request.mock.calls.map(([url]) => url)).toEqual([endpoint, endpoint + '/advance', endpoint])
  expect(screen.getByText(position + ' из 5')).toBeVisible()
  expect(button(position ? 'Продолжить' : 'Поехали')).toBeEnabled()
})

it.each([0, 1])('после перезапуска без 409 ждет ручного запуска на позиции %i', async position => {
  vi.useFakeTimers()
  const request = await open(journey('travelling'))
  const restored = { ...journey('travelling', position), revision: 7 + position }
  request.mockResolvedValueOnce(tripResponse(restored))
    .mockResolvedValueOnce(Response.json({ ...journey('travelling', position + 1), revision: restored.revision + 1 }))
  fireEvent.click(button('Ускоренная скорость'))
  fireEvent.click(button('Поехали'))
  fireEvent(window, new Event('offline'))
  fireEvent(window, new Event('online'))
  fireEvent.click(button('Обновить данные'))
  await tick(0)
  await tick(15000)
  expect(request.mock.calls.map(([url]) => url)).toEqual([endpoint, endpoint])
  expect(screen.getByText(position + ' из 5')).toBeVisible()
  fireEvent.click(button(position ? 'Продолжить' : 'Поехали'))
  await tick(15000)
  expect(request).toHaveBeenCalledTimes(3)
  expect(request).toHaveBeenLastCalledWith(endpoint + '/advance',
    expect.objectContaining({ method: 'POST', body: JSON.stringify({ revision: restored.revision }) }))
  expect(screen.getByText((position + 1) + ' из 5')).toBeVisible()
})

it.each([1, 2])('сохраняет таймер, если рост ревизии объясняют шаги и попытки на позиции %i', async position => {
  vi.useFakeTimers()
  const request = await open(journey('travelling', 1))
  const restored = journey('travelling', position)
  const point = restored.route.points[position - 1]!
  if (!('task' in point)) throw new Error('Ожидалось открытое задание')
  point.task.attempts = 2
  point.task.result = 'incorrect'
  restored.revision += 2
  const next = journey('travelling', position + 1)
  next.route.points[position - 1] = point
  next.revision += 2
  request.mockResolvedValueOnce(tripResponse(restored)).mockResolvedValueOnce(Response.json(next))
  fireEvent.click(button('Ускоренная скорость'))
  fireEvent.click(button('Продолжить'))
  fireEvent(window, new Event('offline'))
  fireEvent.click(button('Обновить данные'))
  await tick(0)
  await tick(4999)
  expect(request).toHaveBeenCalledTimes(2)
  await tick(1)
  expect(request).toHaveBeenCalledTimes(3)
  expect(screen.getByText((position + 1) + ' из 5')).toBeVisible()
})

it('после скачка с 2 на 4 анимирует только следующий соседний шаг', async () => {
  const request = await open(journey('travelling', 2))
  request.mockResolvedValueOnce(tripResponse(journey('travelling', 4)))
    .mockResolvedValueOnce(Response.json(journey('travelling', 5)))
  fireEvent(window, new Event('offline'))
  await act(async () => { fireEvent.click(button('Обновить данные')) })
  expect(screen.getByRole('img', { name: /Остановка 4/ })).toHaveAttribute('data-animate', 'false')
  await act(async () => { fireEvent.click(step()) })
  expect(screen.getByRole('img', { name: /Остановка 5/ })).toHaveAttribute('data-animate', 'true')
})

it('при обрыве сохраняет открытую карту, даже если в другой вкладке появилась копия', async () => {
  await open(journey('travelling', 2))
  const time = screen.getByText(/Позиция подтверждена/).querySelector('time')!.dateTime
  localStorage.setItem(marker, 'saved')
  try {
    fireEvent(window, new Event('offline'))
    expect(screen.getByText('2 из 5')).toBeVisible()
    expect(screen.getByText(/Последняя позиция/).querySelector('time')!.dateTime).toBe(time)
    expect(step()).toBeDisabled()
    expect(stops().getByRole('button', { name: /Остановка 2/ })).toBeEnabled()
    expect(stops().getByRole('button', { name: /Остановка 3/ })).toBeDisabled()
  } finally {
    localStorage.removeItem(marker)
  }
})

it('отменяет шаг при обрыве, позднее подтверждение не затирает данные после GET', async () => {
  vi.useFakeTimers()
  const request = await open(journey('travelling', 2))
  // После заголовков Web Lock освобождается, а тело старого ответа еще в пути.
  const late = Promise.withResolvers<unknown>()
  const response = new Response()
  const readBody = vi.spyOn(response, 'json').mockReturnValueOnce(late.promise)
  request.mockResolvedValueOnce(response).mockResolvedValueOnce(tripResponse(journey('travelling', 4)))
  fireEvent.click(step())
  await tick(0)
  expect(request).toHaveBeenCalledTimes(2)
  expect(request).toHaveBeenLastCalledWith(endpoint + '/advance', expect.objectContaining({ method: 'POST' }))
  expect(readBody).toHaveBeenCalledOnce()
  const signal = request.mock.calls[1]?.[1]?.signal
  expect(signal?.aborted).toBe(false)
  fireEvent(window, new Event('offline'))
  expect(signal?.aborted).toBe(true)
  fireEvent(window, new Event('online'))
  fireEvent.click(button('Обновить данные'))
  await tick(0)
  expect(screen.getByText('4 из 5')).toBeVisible()
  await act(async () => late.resolve(journey('travelling', 3)))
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

it('показывает ошибку 422 только для ревизии отклоненного шага', async () => {
  const initial = journey('travelling', 3)
  const request = await open(initial)
  request.mockResolvedValueOnce(Response.json({ fields: { body: 'Шаг недоступен' } }, { status: 422 }))
    .mockResolvedValueOnce(tripResponse(initial))
    .mockResolvedValueOnce(tripResponse(journey('travelling', 5)))
  await act(async () => { fireEvent.click(step()) })
  fireEvent(window, new Event('offline'))
  await act(async () => { fireEvent.click(button('Обновить данные')) })
  expect(screen.getByRole('alert')).toHaveTextContent('Шаг недоступен')
  fireEvent(window, new Event('offline'))
  await act(async () => { fireEvent.click(button('Обновить данные')) })
  expect(screen.getByText('Все истории открыты')).toBeVisible()
  expect(screen.queryByText('Шаг недоступен')).toBeNull()
})
