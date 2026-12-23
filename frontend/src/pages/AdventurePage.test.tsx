import { StrictMode } from 'react'
import { render, screen, waitFor, within } from '@testing-library/react'
import userEvent from '@testing-library/user-event'
import { expect, it, vi } from 'vitest'
import { App } from '@/App'
import { empty, form, journey, newSessionResponse } from '@/test/adventure'

function open(state: object) {
  const request = vi.fn().mockResolvedValueOnce(Response.json(state))
  vi.stubGlobal('fetch', request)
  render(<StrictMode><App /></StrictMode>)
  return request
}

it.each([
  [form, 'Куда поедем?'], [empty, 'Подходящих направлений пока нет'],
  [journey('revealed'), 'Направление открыто'], [journey('travelling'), 'Поездка идет'],
  [journey('travelling', 3), 'Поездка идет'], [journey('finished', 5), 'Поездка завершена'],
] as const)('восстанавливает экран по одному GET при входе, случай %#', async (data, title) => {
  const request = open(data)
  expect(await screen.findByRole('heading', { name: title })).toBeVisible()
  expect(request).toHaveBeenCalledExactlyOnceWith('/api/v1/adventure',
    expect.objectContaining({ credentials: 'same-origin', cache: 'no-store' }))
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
  expect(dialog).toHaveAccessibleDescription(/Перезапуск игры не отменит заказ и оплаченные услуги. Обработка заказа продолжится\./)
  const cancel = within(dialog).getByRole('button', { name: 'Отмена' })
  expect(cancel).toHaveFocus()
  await user.click(cancel)
  await user.click(restart)
  await user.keyboard('{Escape}')
  expect(screen.getByText('Остановка 3')).toBeVisible()
  expect(request).toHaveBeenCalledTimes(1)
  await user.click(restart)
  await user.click(within(screen.getByRole('alertdialog')).getByRole('button', { name: 'Начать заново' }))
  expect(request).toHaveBeenCalledTimes(2)
  const [path, options] = request.mock.calls[1]!
  expect(path).toBe('/api/v1/adventure/restart')
  expect(options.method).toBe('POST')
  expect(JSON.parse(options.body)).toEqual({ revision: start.revision })
  expect(restart).toBeDisabled()
  waiting.resolve(Response.json({ ...form, revision: start.revision + 1 }))
  expect(await screen.findByLabelText('Бюджет на всех, ₽')).toHaveValue('')
  expect(screen.queryByRole('heading', { name: 'Поездка идет' })).toBeNull()
  expect(screen.queryByText('Пройдено 3 из 5 остановок')).toBeNull()
  expect(screen.getByRole('heading', { name: 'Куда поедем?' })).toBeVisible()
})

it('отклоненный перезапуск оставляет доступным прежний экран и сообщение 422', async () => {
  const user = userEvent.setup()
  open(journey('revealed')).mockResolvedValueOnce(Response.json({
    fields: { body: 'Перезапуск недоступен.' },
  }, { status: 422 }))
  await user.click(await screen.findByRole('button', { name: 'Начать заново' }))
  await user.click(within(screen.getByRole('alertdialog')).getByRole('button', { name: 'Начать заново' }))
  expect(await screen.findByRole('alert')).toHaveTextContent('Перезапуск недоступен.')
  expect(screen.getByText('Ярославль')).toBeVisible()
})

it('оставляет поездку на экране при 503, блокирует действия и предлагает повторное чтение', async () => {
  const user = userEvent.setup()
  const request = open(journey('travelling', 3))
    .mockResolvedValueOnce(new Response(null, { status: 503 }))
    .mockResolvedValueOnce(Response.json(journey('finished', 5)))
  const restart = await screen.findByRole('button', { name: 'Начать заново' })
  await user.click(restart)
  await user.click(within(screen.getByRole('alertdialog')).getByRole('button', { name: 'Начать заново' }))
  expect(await screen.findByRole('alert')).toHaveTextContent('Сервис временно недоступен')
  expect(screen.getByText('Остановка 3')).toBeVisible()
  expect(screen.getByText('Движение приостановлено')).toBeVisible()
  expect(restart).toBeDisabled()
  await user.click(screen.getByRole('button', { name: 'Обновить данные' }))
  expect(await screen.findByText('Поездка завершена')).toBeVisible()
  expect(request.mock.calls.map(([, o]) => o.method ?? 'GET')).toEqual(['GET', 'POST', 'GET'])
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
  expect(request.mock.calls.map(([, o]) => o.method ?? 'GET')).toEqual(['GET', 'PUT', 'GET'])
  await user.click(screen.getByRole('button', { name: 'Заполнить демоанкету' }))
  await user.click(screen.getByRole('button', { name: 'Найти направления' }))
  expect(await screen.findByRole('heading', { name: 'Подходящих направлений пока нет' })).toBeVisible()
  expect(JSON.parse(request.mock.calls[3]![1].body).revision).toBe(0)
})

it('после 503 очищает черновик с той же ревизией только при создании сессии', async () => {
  const user = userEvent.setup()
  open(form)
    .mockResolvedValueOnce(new Response(null, { status: 503 }))
    .mockResolvedValueOnce(Response.json(form))
    .mockResolvedValueOnce(new Response(null, { status: 503 }))
    .mockResolvedValueOnce(newSessionResponse())
  await user.click(await screen.findByRole('button', { name: 'Заполнить демоанкету' }))
  const budget = () => screen.getByLabelText('Бюджет на всех, ₽')
  for (const expected of ['12000', '']) {
    await user.click(screen.getByRole('button', { name: 'Найти направления' }))
    await user.click(await screen.findByRole('button', { name: 'Обновить данные' }))
    await waitFor(() => expect(budget()).toHaveValue(expected))
  }
})

it('после 401 сбрасывает старый черновик даже в том же каталоге с той же ревизией', async () => {
  const user = userEvent.setup()
  open(form).mockResolvedValueOnce(new Response(null, { status: 401 }))
    .mockResolvedValueOnce(Response.json(form))
  await user.click(await screen.findByRole('button', { name: 'Заполнить демоанкету' }))
  await user.click(screen.getByRole('button', { name: 'Найти направления' }))
  expect(await screen.findByRole('alert')).toHaveTextContent('Сессия завершилась')
  await user.click(screen.getByRole('button', { name: 'Обновить данные' }))
  await waitFor(() => expect(screen.getByLabelText('Бюджет на всех, ₽')).toHaveValue(''))
})

it.each([{ ...journey('revealed'), stage: 'hidden' }, { ...journey('travelling'), position: 7 },
  { ...form, route: journey('revealed').route },
  { ...journey('travelling'), summary: journey('finished', 5).summary },
  { ...journey('revealed'), search: empty.search },
  { ...journey('finished', 5), summary: null }, { ...journey('travelling', 2), position: 1 }])(
  'при испорченном состоянии оставляет доступным повтор чтения, случай %#', async data => {
    const request = open(data).mockResolvedValueOnce(Response.json(form))
    const user = userEvent.setup()
    await user.click(await screen.findByRole('button', { name: 'Обновить данные' }))
    expect(await screen.findByLabelText('Откуда')).toBeVisible()
    expect(request).toHaveBeenCalledTimes(2)
  },
)
