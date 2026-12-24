import { StrictMode } from 'react'
import { act, cleanup, fireEvent, render, screen, waitFor, within } from '@testing-library/react'
import userEvent from '@testing-library/user-event'
import { afterEach, expect, it, vi } from 'vitest'
import { App } from '@/App'
import { form, journey } from '@/test/adventure'
import { openTrip, tripResponse } from '@/test/trip'
import travelling from '../../../../docs/api/fixtures/travelling.json'
import finished from '../../../../docs/api/fixtures/finished.json'

const endpoint = '/api/v1/adventure'
const button = (name: string | RegExp) => screen.getByRole('button', { name })
const finish = () => button('Завершить поездку')
const cards = () => within(screen.getByRole('list', { name: 'Собранные открытки' })).getAllByRole('listitem')
const arrived = {
  revision: finished.revision - 1, stage: 'travelling', position: 5, offers: [],
  route: finished.route, passport: finished.passport,
}

async function open(state: object) {
  return { request: await openTrip(state), user: userEvent.setup() }
}

afterEach(() => window.history.replaceState(null, '', '/'))

it('показывает пустой паспорт без наград и возвращает фокус на карту', async () => {
  const { user, request } = await open(journey('travelling'))
  expect(screen.queryByRole('button', { name: 'Завершить поездку' })).toBeNull()
  const trigger = button(/Паспорт/)
  await user.click(trigger)
  const passport = within(screen.getByRole('dialog', { name: 'Паспорт путешественника' }))
  expect(passport.getByText('Собрано 0 из 5')).toBeVisible()
  expect(passport.getByText(/первую открытку/)).toBeVisible()
  expect(passport.queryByRole('list')).toBeNull()
  await user.keyboard('{Escape}')
  expect(trigger).toHaveFocus()
  expect(request).toHaveBeenCalledTimes(1)
})

it('приостанавливает движение при просмотре паспорта и сохраняет подписи без картинки', async () => {
  const { request } = await open(travelling)
  vi.useFakeTimers()
  fireEvent.click(button('Продолжить'))
  fireEvent.click(button(/Паспорт/))
  await act(() => vi.advanceTimersByTimeAsync(30000))
  expect(request).toHaveBeenCalledTimes(1)
  expect(cards()).toHaveLength(1)
  const image = screen.getByRole('dialog').querySelector('img')!
  expect(image).toHaveAttribute('src', travelling.passport[0]!.imagePath)
  fireEvent.error(image)
  expect(screen.getByRole('dialog').querySelector('img')).toBeNull()
  expect(cards()[0]).toHaveTextContent(travelling.passport[0]!.title)
  expect(cards()[0]).toHaveTextContent(travelling.route.points[0]!.name)
  fireEvent.click(button('К маршруту'))
  request.mockRejectedValueOnce(new Error())
  await act(() => vi.advanceTimersByTimeAsync(15000))
  expect(request).toHaveBeenCalledTimes(2)
})

it('показывает локальную открытку с пробелами, кириллицей и версией в имени', async () => {
  const page = structuredClone(finished)
  const path = '/postcards/Зима/Вечерние огни.v2.svg'
  page.passport[1]!.imagePath = path
  await open(page)
  expect(cards()[1]!.querySelector('img')).toHaveAttribute('src', path)
})

it.each(['//example.org/card.svg', '/postcards/../card.svg', '/postcards/%2e%2e/card.svg', '/postcards/.. ',
  '/postcards/..\\card.svg', '/postcards/..\t/card.svg'])('не загружает картинку за пределами каталога %s', async path => {
  const page = structuredClone(finished)
  page.passport[0]!.imagePath = path
  await open(page)
  expect(cards()[0]!.querySelector('img')).toBeNull()
  expect(cards()[0]).toHaveTextContent(page.passport[0]!.title)
})

it('сохраняет открытки при решении пропущенного задания между двумя наградами', async () => {
  const { request, user } = await open(arrived)
  const solved = structuredClone(arrived)
  solved.revision++
  Object.assign(solved.route.points[2]!.task, { result: 'correct', attempts: 1 })
  solved.passport.splice(1, 0, { pointId: 'p3', title: 'Мост', imagePath: '/postcards/p3.svg' })
  request.mockResolvedValueOnce(tripResponse(solved))
  await user.click(button(/На карте, Снежный мост/))
  await user.click(button('К заданию'))
  await user.click(button('Проверить ответ'))
  expect(screen.getByText(/Верно! Открытка в паспорте/)).toBeVisible()
  await user.click(button('К маршруту'))
  await user.click(button(/Паспорт/))
  expect(cards().map(item => item.querySelector('strong')?.textContent))
    .toEqual(solved.passport.map(card => card.title))
})

it.each([0, 650])('не завершает поездку вторым нажатием после шага за %i мс', async delay => {
  const { request } = await open(journey('travelling', 4))
  const step = Promise.withResolvers<Response>()
  request.mockReturnValueOnce(step.promise)
  vi.useFakeTimers()
  fireEvent.click(button('Дальше'), { detail: 1 })
  await act(() => vi.advanceTimersByTimeAsync(delay))
  await act(async () => step.resolve(Response.json(journey('travelling', 5))))
  await act(() => vi.advanceTimersByTimeAsync(93))
  fireEvent.click(finish(), { detail: 2 })
  fireEvent.click(finish(), { detail: 1 })
  expect(request.mock.calls.map(([url]) => url)).toEqual([endpoint, endpoint + '/advance'])
  expect(button('Последняя история')).toBeEnabled()
  await act(() => vi.advanceTimersByTimeAsync(307))
  request.mockResolvedValueOnce(Response.json({ ...journey('finished', 5), revision: 9 }))
  await act(async () => { fireEvent.click(finish(), { detail: 1 }) })
  expect(screen.getByText('Поездка завершена')).toBeVisible()
})

it('после конфликта на финише не запускает новую поездку по тому же маршруту', async () => {
  const { request } = await open(journey('travelling', 4))
  request.mockResolvedValueOnce(Response.json(journey('travelling', 5)))
    .mockResolvedValueOnce(new Response(null, { status: 409 }))
    .mockResolvedValueOnce(tripResponse({ ...journey('travelling'), revision: 12 }))
  vi.useFakeTimers()
  fireEvent.click(button('Ускоренная скорость'))
  fireEvent.click(button('Продолжить'))
  await act(() => vi.advanceTimersByTimeAsync(5000))
  await act(async () => { fireEvent.click(finish()) })
  await act(async () => { fireEvent.click(button('Обновить данные')) })
  expect(screen.getByText('0 из 5')).toBeVisible()
  await act(() => vi.advanceTimersByTimeAsync(15000))
  expect(request.mock.calls.map(([url]) => url)).toEqual([endpoint, endpoint + '/advance', endpoint + '/finish', endpoint])
  expect(button('Поехали')).toBeEnabled()
})

it('учитывает ответ на пятой точке и сохраняет пропуски после завершения', async () => {
  const { request, user } = await open(arrived)
  const solved = structuredClone(arrived)
  solved.revision++
  Object.assign(solved.route.points[4]!.task, { result: 'correct', attempts: 1 })
  solved.passport.push({ pointId: 'p5', title: 'На перроне', imagePath: '/postcards/p5.svg' })
  request.mockResolvedValueOnce(tripResponse(solved)).mockResolvedValueOnce(tripResponse({
    ...solved, stage: 'finished', revision: solved.revision + 1,
    summary: { ...finished.summary, completedCount: 3 },
  }))
  await user.click(button('Последняя история'))
  await user.click(button('К заданию'))
  await user.click(screen.getByRole('checkbox', { name: 'Термос' }))
  await user.click(screen.getByRole('checkbox', { name: 'Печенье' }))
  await user.click(button('Проверить ответ'))
  await user.click(button('К маршруту'))
  await user.click(button(/Паспорт/))
  expect(cards()[2]).toHaveTextContent('На перроне')
  await user.click(button('К маршруту'))
  await user.click(finish())
  expect(request.mock.calls.map(([url]) => url)).toEqual([endpoint, endpoint + '/answer', endpoint + '/finish'])
  expect(request).toHaveBeenLastCalledWith(endpoint + '/finish',
    expect.objectContaining({ body: JSON.stringify({ revision: solved.revision }) }))
  expect(screen.getByText('Выполнено заданий 3 из 5')).toBeVisible()
  expect(cards()).toHaveLength(3)
  expect(cards()[2]).toHaveTextContent('На перроне')
})

it('оставляет пятую историю доступной, отправляет один finish и сохраняет итог с пропусками после перезагрузки', async () => {
  const { request, user } = await open(arrived)
  await user.click(button('Последняя история'))
  await user.click(button('К заданию'))
  expect(screen.getByRole('dialog')).toHaveTextContent(arrived.route.points[4]!.task.question)
  await user.keyboard('{Escape}')
  const pending = Promise.withResolvers<Response>()
  request.mockReturnValueOnce(pending.promise)
  fireEvent.click(finish())
  fireEvent.click(button('Завершаем поездку…'))
  expect(button('Последняя история')).toBeDisabled()
  expect(button(/На карте, Ярославль/)).toBeDisabled()
  expect(button(/Ярославль.*Текущая остановка/)).toBeDisabled()
  await waitFor(() => expect(request).toHaveBeenCalledTimes(2))
  expect(request).toHaveBeenLastCalledWith(endpoint + '/finish',
    expect.objectContaining({ method: 'POST', body: JSON.stringify({ revision: arrived.revision }) }))
  expect(screen.queryByText('Поездка завершена')).toBeNull()
  await act(async () => pending.resolve(Response.json(finished)))
  function checkResult() {
    expect(screen.getByRole('heading', { name: 'Поездка завершена' })).toHaveFocus()
    expect(screen.getByRole('heading', { name: finished.route.destination })).toBeVisible()
    expect(screen.getByText('Выполнено заданий 2 из 5')).toBeVisible()
    const places = within(screen.getByRole('list', { name: 'Посещенные места' })).getAllByRole('listitem')
    expect(places.map(place => place.textContent)).toEqual(finished.route.points.map(point => point.name))
    expect(cards()).toHaveLength(2)
    finished.passport.forEach((card, i) => expect(cards()[i]).toHaveTextContent(card.title))
    expect(screen.queryByRole('button', { name: 'Завершить поездку' })).toBeNull()
  }
  checkResult()
  cleanup()
  request.mockResolvedValueOnce(tripResponse(finished))
  render(<StrictMode><App /></StrictMode>)
  await screen.findByText('Поездка завершена')
  checkResult()
  expect(request.mock.calls.map(([url]) => url)).toEqual([endpoint, endpoint + '/finish', endpoint])
})

it.each([0, 5])('завершает поездку с числом наград %i', async count => {
  const points = finished.route.points.map(point => ({
    ...point, task: { ...point.task, attempts: count ? 1 : 0, result: count ? 'correct' : 'unanswered' },
  }))
  const passport = points.slice(0, count).map(({ pointId, name }) => ({
    pointId, title: 'Вид на ' + name, imagePath: '/postcards/' + pointId + '.svg',
  }))
  const route = { ...finished.route, points }
  const { request, user } = await open({ ...arrived, route, passport })
  await user.click(button(/Паспорт/))
  expect(screen.getByText('Собрано ' + count + ' из 5')).toBeVisible()
  await user.click(button('К маршруту'))
  request.mockResolvedValueOnce(Response.json({
    ...finished, route, passport, summary: { ...finished.summary, completedCount: count },
  }))
  await user.click(finish())
  expect(screen.getByText('Выполнено заданий ' + count + ' из 5')).toBeVisible()
  if (count) {
    expect(cards()).toHaveLength(count)
    passport.forEach(({ title }, i) => expect(cards()[i]).toHaveTextContent(title))
  } else {
    expect(screen.getByText('В этой поездке вы не собрали открыток.')).toBeVisible()
    expect(screen.queryByRole('list', { name: 'Собранные открытки' })).toBeNull()
  }
})

it.each(['потеря ответа', 'другой город', 'подмена открытки', 'конфликт'])('открывает итог только после сверки с сервером при сбое (%s)', async failure => {
  const { request, user } = await open(arrived)
  const next = structuredClone(finished)
  if (failure === 'другой город') next.route.destination = 'Тула'
  if (failure === 'подмена открытки') next.passport[0]!.title = 'Другая открытка'
  if (failure === 'потеря ответа') request.mockRejectedValueOnce(new Error())
  else request.mockResolvedValueOnce(Response.json(next, { status: failure === 'конфликт' ? 409 : 200 }))
  await user.click(finish())
  expect(screen.getByRole('alert')).toBeVisible()
  expect(finish()).toBeDisabled()
  expect(screen.queryByText('Поездка завершена')).toBeNull()
  request.mockResolvedValueOnce(tripResponse(finished))
  await user.click(button('Обновить данные'))
  expect(screen.getByText('Поездка завершена')).toBeVisible()
  expect(request.mock.calls.map(([url]) => url)).toEqual([endpoint, endpoint + '/finish', endpoint])
})

it('при 422 возвращает фокус на завершение и позволяет повторить с клавиатуры', async () => {
  const { request, user } = await open(arrived)
  const pending = Promise.withResolvers<Response>()
  request.mockReturnValueOnce(pending.promise)
  finish().focus()
  await user.keyboard('{Enter}')
  expect(button('Завершаем поездку…')).toBeDisabled()
  // В браузере отключенная кнопка теряет фокус, в jsdom он сохраняется.
  button('Завершаем поездку…').blur()
  await act(async () => pending.resolve(Response.json({ fields: { revision: 'Проверьте версию.' } }, { status: 422 })))
  expect(screen.getByRole('alert')).toHaveTextContent('Проверьте версию.')
  expect(finish()).toBeEnabled()
  expect(finish()).toHaveFocus()
  expect(finish()).toHaveAccessibleDescription('Проверьте версию.')
  expect(button(/На карте, Ярославль/)).toBeEnabled()
  expect(button(/Ярославль.*Текущая остановка/)).toBeEnabled()
  request.mockResolvedValueOnce(Response.json(finished))
  await user.keyboard('{Enter}')
  expect(screen.getByText('Поездка завершена')).toBeVisible()
  expect(screen.queryByRole('alert')).toBeNull()
  expect(request.mock.calls.map(([url]) => url)).toEqual([endpoint, endpoint + '/finish', endpoint + '/finish'])
})

it('начинает новую поездку только после подтверждения и ответа сервера', async () => {
  const { request, user } = await open(finished)
  await user.click(button('Новая поездка'))
  await user.click(button('Отмена'))
  expect(request).toHaveBeenCalledTimes(1)
  expect(cards()).toHaveLength(2)
  const pending = Promise.withResolvers<Response>()
  request.mockReturnValueOnce(pending.promise)
  await user.click(button('Новая поездка'))
  await user.click(button('Начать заново'))
  expect(request).toHaveBeenLastCalledWith(endpoint + '/restart',
    expect.objectContaining({ method: 'POST', body: JSON.stringify({ revision: finished.revision }) }))
  expect(cards()).toHaveLength(2)
  await act(async () => pending.resolve(Response.json({ ...form, revision: finished.revision + 1 })))
  expect(screen.getByLabelText('Бюджет на всех, ₽')).toHaveValue('')
  expect(screen.queryByText('Поездка завершена')).toBeNull()
  expect(request).toHaveBeenCalledTimes(2)
})

it.each([false, true])('при 422 на сброс фокусирует ошибку и позволяет повторить с клавиатуры, задержка = %s', async delayed => {
  const { request, user } = await open(finished)
  const pending = Promise.withResolvers<Response>()
  const refusal = Response.json({ fields: { revision: 'Проверьте версию.' } }, { status: 422 })
  request.mockReturnValueOnce(delayed ? pending.promise : Promise.resolve(refusal))
    .mockResolvedValueOnce(Response.json({ ...form, revision: finished.revision + 1 }))
  await user.tab()
  expect(button('Новая поездка')).toHaveFocus()
  await user.keyboard('{Enter}{Tab}{Enter}')
  if (delayed) {
    expect(button('Начинаем заново…')).toBeDisabled()
    await act(async () => pending.resolve(refusal))
  }
  expect(screen.getByRole('alert')).toHaveTextContent('Проверьте версию.')
  expect(screen.getByRole('alert')).toHaveFocus()
  expect(cards()).toHaveLength(2)
  await user.tab()
  expect(button('Новая поездка')).toHaveFocus()
  await user.keyboard('{Enter}{Tab}{Enter}')
  expect(screen.getByLabelText('Бюджет на всех, ₽')).toHaveValue('')
  expect(request.mock.calls.map(([url]) => url)).toEqual([endpoint, endpoint + '/restart', endpoint + '/restart'])
})

it('после потери ответа на restart проверяет этап без повторного сброса', async () => {
  const { request, user } = await open(finished)
  request.mockRejectedValueOnce(new Error())
  await user.click(button('Новая поездка'))
  await user.click(button('Начать заново'))
  expect(button('Новая поездка')).toBeDisabled()
  expect(cards()).toHaveLength(2)
  request.mockResolvedValueOnce(tripResponse({ ...form, revision: finished.revision + 1 }))
  await user.click(button('Обновить данные'))
  expect(screen.getByLabelText('Бюджет на всех, ₽')).toHaveValue('')
  expect(request.mock.calls.map(([url]) => url)).toEqual([endpoint, endpoint + '/restart', endpoint])
})
