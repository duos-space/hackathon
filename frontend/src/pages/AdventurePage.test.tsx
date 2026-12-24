import { guestFetch } from '@/test/guest'
import { StrictMode } from 'react'
import { render, screen, waitFor, within } from '@testing-library/react'
import userEvent from '@testing-library/user-event'
import { beforeEach, expect, it, vi } from 'vitest'
import { App } from '@/App'
import { empty, form, guestApi, journey, newSessionResponse, readResponse } from '@/test/adventure'
import { demoSearch } from '@/features/search/search'
import itinerary from '../../../docs/api/fixtures/mvp/itinerary.json'

beforeEach(() => {
  window.history.replaceState(null, '', '/?search')
  return () => window.history.replaceState(null, '', '/')
})

function open(state: object) {
  const request = vi.fn<typeof fetch>(async (url, options) => {
    if (options?.method === 'GET' && url === '/api/v1/adventure/itinerary?revision=2') return Response.json(itinerary)
    if (url === '/api/v1/session') return new Response(null, { status: 401 })
    throw new Error('Неожиданный запрос ' + url)
  }).mockResolvedValueOnce(readResponse(state))
  const guestTrip = 'stage' in state && (state.stage === 'travelling' || state.stage === 'finished')
  if (guestTrip) vi.stubGlobal('fetch', guestApi(request))
  else guestFetch(request)
  render(<StrictMode><App /></StrictMode>)
  return request
}

it.each([
  [form, 'Куда поедем?'], [empty, 'Подходящих направлений пока нет'],
  [journey('revealed'), 'Ярославль'], [journey('travelling'), 'Поездка идет'],
  [journey('travelling', 3), 'Поездка идет'], [journey('finished', 5), 'Поездка завершена'],
] as const)('восстанавливает экран по одному GET при входе, случай %#', async (data, title) => {
  const request = open(data)
  expect(await screen.findByRole('heading', { name: title })).toBeVisible()
  if (data.stage === 'revealed') expect(await screen.findByText(/Войдите в аккаунт/)).toBeVisible()
  expect(request.mock.calls.filter(([url]) => url === '/api/v1/adventure')).toEqual([
    ['/api/v1/adventure', expect.objectContaining({ credentials: 'same-origin', cache: 'no-store' })],
  ])
  expect(request.mock.calls.every(([, options]) => !options?.method || options.method === 'GET')).toBe(true)
  if ('route' in data) expect(screen.getByText('Ярославль')).toBeVisible()
  else expect(screen.queryByText('Направление открыто')).toBeNull()
})

it('отмена и Escape сохраняют поездку, подтверждение перезапуска отправляет один POST', async () => {
  const user = userEvent.setup()
  const start = journey('travelling', 3)
  const waiting = Promise.withResolvers<Response>()
  const request = open(start).mockReturnValueOnce(waiting.promise)
  const restart = await screen.findByRole('button', { name: 'Начать заново' })
  await user.click(restart)
  const dialog = screen.getByRole('alertdialog')
  expect(dialog).toHaveAccessibleDescription(/Несохраненный прогресс будет потерян/)
  expect(dialog).toHaveAccessibleDescription(/Если поездка сохранена в аккаунте, вы сможете восстановить ее прогресс/)
  expect(dialog).toHaveAccessibleDescription(/Перезапуск игры не отменит заказ и оплаченные услуги. Обработка заказа продолжится\./)
  const cancel = within(dialog).getByRole('button', { name: 'Отмена' })
  expect(cancel).toHaveFocus()
  await user.click(cancel)
  await user.click(restart)
  await user.keyboard('{Escape}')
  expect(within(screen.getByRole('list', { name: 'Остановки маршрута' })).getByText('Остановка 3')).toBeVisible()
  expect(request).toHaveBeenCalledTimes(1)
  await user.click(restart)
  await user.click(within(screen.getByRole('alertdialog')).getByRole('button', { name: 'Начать заново' }))
  expect(request).toHaveBeenCalledTimes(2)
  const [path, options] = request.mock.calls[1]!
  expect(path).toBe('/api/v1/adventure/restart')
  expect(options?.method).toBe('POST')
  expect(JSON.parse(String(options?.body))).toEqual({ revision: start.revision })
  expect(restart).toBeDisabled()
  waiting.resolve(Response.json({ ...form, revision: start.revision + 1 }))
  expect(await screen.findByLabelText('Бюджет на всех, ₽')).toHaveValue('')
  expect(screen.queryByRole('heading', { name: 'Поездка идет' })).toBeNull()
  expect(screen.queryByRole('list', { name: 'Остановки маршрута' })).toBeNull()
  expect(screen.getByRole('heading', { name: 'Куда поедем?' })).toBeVisible()
})

it('отклоненный перезапуск оставляет доступным прежний экран и сообщение 422', async () => {
  const user = userEvent.setup()
  const request = open(journey('revealed'))
  const reset = await screen.findByRole('button', { name: 'Вернуться к подбору' })
  request.mockResolvedValueOnce(Response.json({
    fields: { body: 'Перезапуск недоступен.' },
  }, { status: 422 }))
  await user.click(reset)
  await user.click(within(screen.getByRole('alertdialog')).getByRole('button', { name: 'Начать заново' }))
  expect(await screen.findByRole('alert')).toHaveTextContent('Перезапуск недоступен.')
  expect(screen.getByText('Ярославль')).toBeVisible()
})

it('оставляет поездку на экране при 503, блокирует действия и предлагает повторное чтение', async () => {
  const user = userEvent.setup()
  const request = open(journey('travelling', 3))
    .mockResolvedValueOnce(new Response(null, { status: 503 }))
    .mockResolvedValueOnce(readResponse(journey('finished', 5)))
  const restart = await screen.findByRole('button', { name: 'Начать заново' })
  await user.click(restart)
  await user.click(within(screen.getByRole('alertdialog')).getByRole('button', { name: 'Начать заново' }))
  expect(await screen.findByRole('alert')).toHaveTextContent('Сервис временно недоступен')
  expect(within(screen.getByRole('list', { name: 'Остановки маршрута' })).getByText('Остановка 3')).toBeVisible()
  expect(screen.getByText('Движение приостановлено')).toBeVisible()
  expect(restart).toBeDisabled()
  await user.click(screen.getByRole('button', { name: 'Обновить данные' }))
  expect(await screen.findByText('Поездка завершена')).toBeVisible()
  expect(request.mock.calls.map(([, o]) => o?.method ?? 'GET')).toEqual(['GET', 'POST', 'GET'])
})

it('после 503 и замены сессии без 401 открывает чистую анкету и не повторяет поиск', async () => {
  const user = userEvent.setup()
  const request = open(empty)
    .mockResolvedValueOnce(new Response(null, { status: 503 }))
    .mockResolvedValueOnce(newSessionResponse())
    .mockResolvedValueOnce(Response.json(empty))
  await user.click(await screen.findByRole('button', { name: 'Изменить условия' }))
  await user.click(screen.getByRole('button', { name: 'Найти направления' }))
  expect(await screen.findByRole('alert')).toHaveTextContent('Сервис временно недоступен')
  await user.click(screen.getByRole('button', { name: 'Обновить данные' }))
  await waitFor(() => expect(screen.getByLabelText('Бюджет на всех, ₽')).toHaveValue(''))
  expect(screen.queryByRole('alert')).toBeNull()
  expect(request.mock.calls.map(([, o]) => o?.method ?? 'GET')).toEqual(['GET', 'PUT', 'GET'])
  await user.click(screen.getByRole('button', { name: 'Заполнить демоанкету' }))
  await user.click(screen.getByRole('button', { name: 'Найти направления' }))
  expect(await screen.findByRole('heading', { name: 'Подходящих направлений пока нет' })).toBeVisible()
  expect(JSON.parse(String(request.mock.calls[3]?.[1]?.body)).revision).toBe(0)
})

it('после 503 очищает черновик с той же ревизией только при создании сессии', async () => {
  const user = userEvent.setup()
  open(form)
    .mockResolvedValueOnce(new Response(null, { status: 503 }))
    .mockResolvedValueOnce(readResponse(form))
    .mockResolvedValueOnce(new Response(null, { status: 503 }))
    .mockResolvedValueOnce(newSessionResponse())
  await user.click(await screen.findByRole('button', { name: 'Заполнить демоанкету' }))
  const budget = () => screen.getByLabelText('Бюджет на всех, ₽')
  for (const expected of [String(demoSearch.budgetRub), '']) {
    await user.click(screen.getByRole('button', { name: 'Найти направления' }))
    await user.click(await screen.findByRole('button', { name: 'Обновить данные' }))
    await waitFor(() => expect(budget()).toHaveValue(expected))
  }
})

it('после 401 сбрасывает старый черновик даже в том же каталоге с той же ревизией', async () => {
  const user = userEvent.setup()
  open(form).mockResolvedValueOnce(new Response(null, { status: 401 }))
    .mockResolvedValueOnce(readResponse(form))
  await user.click(await screen.findByRole('button', { name: 'Заполнить демоанкету' }))
  await user.click(screen.getByRole('button', { name: 'Найти направления' }))
  expect(await screen.findByRole('alert')).toHaveTextContent('Не удалось подтвердить сессию')
  await user.click(screen.getByRole('button', { name: 'Обновить данные' }))
  await waitFor(() => expect(screen.getByLabelText('Бюджет на всех, ₽')).toHaveValue(''))
})

it.each([{ ...journey('revealed'), stage: 'hidden' }, { ...journey('travelling'), position: 7 },
  { ...form, route: journey('revealed').route },
  { ...journey('travelling'), summary: journey('finished', 5).summary },
  { ...journey('revealed'), search: empty.search },
  { ...journey('finished', 5), summary: null }, { ...journey('travelling', 2), position: 1 }])(
  'при испорченном состоянии оставляет доступным повтор чтения, случай %#', async data => {
    const request = open(data).mockResolvedValueOnce(readResponse(form))
    const user = userEvent.setup()
    await user.click(await screen.findByRole('button', { name: 'Обновить данные' }))
    expect(await screen.findByLabelText('Откуда')).toBeVisible()
    expect(request).toHaveBeenCalledTimes(2)
  },
)
