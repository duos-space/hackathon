import { fireEvent, render, screen, within } from '@testing-library/react'
import { afterEach, expect, it, vi } from 'vitest'
import trip from '../../../../docs/api/fixtures/mvp/trip.json'
import order from '../../../../docs/api/fixtures/mvp/cancelled.json'
import finished from '../../../../docs/api/fixtures/finished.json'
import { Trips } from './Trips'

afterEach(() => vi.restoreAllMocks())

function open(tripId?: string, period: 'current' | 'past' = 'current') {
  const navigate = vi.fn()
  const onResume = vi.fn()
  const view = render(<Trips {...{ tripId, period, navigate, onResume }} />)
  return { ...view, navigate, onResume }
}

it('сохраняет период и уже показанные поездки при сбое следующей страницы', async () => {
  const item = { tripId: 't1', destination: 'Ярославль', stage: 'finished' }
  const request = vi.fn()
    .mockResolvedValueOnce(Response.json({ items: [item], nextCursor: 'a&b' }))
    .mockResolvedValueOnce(new Response(null, { status: 503 }))
    .mockResolvedValueOnce(Response.json({ items: [{ ...item, tripId: 't2', orderStatus: 'cancelled' }] }))
  vi.stubGlobal('fetch', request)
  const { navigate } = open(undefined, 'past')
  fireEvent.click(await screen.findByText('Показать еще'))
  expect(request.mock.calls[1]![0]).toBe('/api/v1/trips?period=past&cursor=a%26b')
  fireEvent.click(await screen.findByText('Повторить'))
  fireEvent.click(await screen.findByRole('button', { name: /Заказ отменен/ }))
  expect(screen.getAllByText('Ярославль')).toHaveLength(2)
  expect(navigate).toHaveBeenCalledWith('/trips/past/t2')
  fireEvent.click(screen.getByText('Текущие'))
  expect(navigate).toHaveBeenCalledWith('/trips')
})

it('показывает фактический итог, отмененную услугу и только подтвержденную сумму возврата', async () => {
  const pending = { ...order.refunds[0], refundId: 'r2', status: 'pending', serviceIds: ['s1'], amountKopecks: 100 }
  const request = vi.fn()
    .mockResolvedValueOnce(Response.json({ ...trip, adventure: finished }))
    .mockResolvedValueOnce(Response.json({ ...order, refunds: [...order.refunds, pending] }))
  vi.stubGlobal('fetch', request)
  open(trip.tripId, 'past')
  expect(await screen.findByText(/Возвращено 2 993,33 ₽/)).toBeVisible()
  expect(screen.getByText(/Ожидается возврат/)).toBeVisible()
  expect(screen.getByText(/Отменено · 2 993,33 ₽/)).toBeVisible()
  expect(screen.getByText('Выполнено заданий 2 из 5')).toBeVisible()
  const cards = screen.getByRole('list', { name: 'Собранные открытки' })
  expect(within(cards).getAllByRole('listitem')).toHaveLength(2)
  expect(screen.queryByText('Продолжить поездку')).toBeNull()
  expect(request).toHaveBeenCalledTimes(2)
})

it('открывает оригинал по нажатию и отзывает адрес при закрытии поездки', async () => {
  const revoke = vi.fn()
  vi.stubGlobal('URL', class extends URL {
    static createObjectURL = vi.fn(() => 'blob:demo')
    static revokeObjectURL = revoke
  })
  const request = vi.fn()
    .mockResolvedValueOnce(Response.json(trip))
    .mockResolvedValueOnce(Response.json(order))
    .mockResolvedValueOnce(new Response('pdf', { headers: { 'Content-Type': 'application/pdf' } }))
  vi.stubGlobal('fetch', request)
  const { unmount, onResume } = open(trip.tripId)
  const resume = await screen.findByText('Продолжить поездку')
  expect(screen.queryByText('История и задание')).toBeNull()
  expect(request).toHaveBeenCalledTimes(2)
  fireEvent.click(screen.getByText(/Открыть PDF .* Пассажир 1/))
  expect(await screen.findByLabelText('Оригинал документа')).toHaveAttribute('data', 'blob:demo')
  expect(request.mock.calls[2]![0]).toBe('/api/v1/orders/order-01/documents/d1/versions/1')
  fireEvent.click(resume)
  expect(onResume).toHaveBeenCalledWith(trip.tripId)
  unmount()
  expect(revoke).toHaveBeenCalledWith('blob:demo')
})

it.each([new Response(null, { status: 403 }), Response.json({ ...order, tripId: 'another' })])(
  'скрывает недоступный или чужой заказ, сохраняя маршрут', async response => {
    vi.stubGlobal('fetch', vi.fn().mockResolvedValueOnce(Response.json(trip)).mockResolvedValueOnce(response))
    open(trip.tripId)
    expect(await screen.findByRole('alert')).toHaveTextContent('Заказ и документы недоступны')
    expect(screen.getByRole('heading', { name: 'Ярославль' })).toBeVisible()
    expect(screen.queryByText(/Пассажир/)).toBeNull()
  },
)

it('отклоняет снимок с заданием будущей точки до запроса заказа', async () => {
  const adventure = { ...trip.adventure, route: finished.route }
  const request = vi.fn().mockResolvedValueOnce(Response.json({ ...trip, adventure }))
  vi.stubGlobal('fetch', request)
  open(trip.tripId)
  expect(await screen.findByRole('alert')).toBeVisible()
  expect(screen.queryByText('История и задание')).toBeNull()
  expect(request).toHaveBeenCalledTimes(1)
})
