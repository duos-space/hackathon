import { act, fireEvent, render, screen, waitFor } from '@testing-library/react'
import { expect, it, vi } from 'vitest'
import { SearchScreen } from '@/features/search/SearchScreen'
import { form, generation, journey, readResponse } from '@/test/adventure'
import { order, payment } from '@/api/order'
import { canPay, canStart, paymentUrl, price } from './rules'
import itinerary from '../../../../docs/api/fixtures/mvp/itinerary.json'
import partial from '../../../../docs/api/fixtures/mvp/partial.json'
import ready from '../../../../docs/api/fixtures/mvp/ready.json'
import cancelled from '../../../../docs/api/fixtures/mvp/cancelled.json'
import account from '../../../../docs/api/fixtures/mvp/session.json'
import consent from '../../../../docs/api/fixtures/mvp/consents.json'
import operation from '../../../../docs/api/fixtures/mvp/payment.json'

const until = new Date(Date.now() + 3600000).toISOString()
const session = { ...account, expiresAt: until, idleExpiresAt: until }
const revealed = journey('revealed')
const trip = { tripId: session.tripId, itinerary, adventure: revealed, routeVersion: 'winter' }
const people = partial.passengers.map((p, i) => ({ ...p, ...partial.consents[i] }))
const conditions = {
  policy: { version: 1, purpose: 'Оформление', data: ['Имя'], recipients: ['Отель'], retention: 'Сутки', withdrawal: 'В профиле' },
  profiles: people.map(p => ({ ...p, document: 'ru_internal_passport', phone: 'ru' })),
}
const reserved = {
  ...partial, status: 'reserved', payment: undefined, acceptedVersion: undefined, paidKopecks: 0,
  balanceKopecks: 0, documents: [], notifications: [],
  quote: { ...partial.quote, validUntil: until, changes: ['Цена изменилась'] },
  services: partial.services.map(s => ({ ...s, status: 'reserved', caseId: undefined,
    verification: 'pending', reservation: { status: 'held', expiresAt: until } })),
}
const draft = { ...reserved, status: 'draft', quote: { ...reserved.quote, version: 1 }, passengers: [], consents: [] }
const base = '/orders/order-01'
const button = (name: string) => screen.getByRole('button', { name })
const click = (name: string) => fireEvent.click(button(name))

function setup(initial?: unknown, overrides: Record<string, unknown> = {}) {
  const replies: Record<string, unknown> = {
    '/adventure/itinerary?revision=2': itinerary,
    '/session': initial ? session : { ...session, tripId: undefined },
    '/trips': trip,
    '/trips/trip-01': { ...trip, orderId: 'order-01' },
    '/trips/trip-01/orders': draft,
    '/checkout': conditions,
    '/travellers': { items: people.slice(0, 1), nextCursor: 'a/b' },
    '/travellers?cursor=a%2Fb': { items: people.slice(1) },
    [base]: initial,
    [base + '/refresh']: reserved,
    [base + '/cancellations']: cancelled,
    '/adventure/start': journey('travelling'),
    '/adventure/restart': { ...form, revision: 3 },
    ...overrides,
  }
  const writes: { url: string; body: unknown; headers: Headers }[] = []
  const request = vi.fn<typeof fetch>(async (input, options) => {
    const url = String(input).replace('/api/v1', '')
    if (url === '/adventure') return readResponse(revealed)
    if (options?.method === 'POST') {
      writes.push({ url, body: JSON.parse(String(options.body)), headers: new Headers(options.headers) })
    }
    const reply = replies[url]
    if (reply instanceof Error || reply === undefined) throw new Error(url)
    return reply instanceof Response ? reply : Response.json(reply)
  })
  vi.stubGlobal('fetch', request)
  const view = render(<SearchScreen />)
  return { replies, request, writes, ...view }
}

function select(label: string, index: number) {
  fireEvent.change(screen.getByLabelText(label), { target: { value: 'traveller-' + index } })
  fireEvent.click(screen.getByLabelText(new RegExp('обработку данных .*Пассажир ' + index)))
}

it('связывает показанный выбор, собирает согласия со всех страниц и после потери ответа только читает оплату', async () => {
  const { replies, writes, request } = setup(undefined, {
    '/adventure/itinerary?revision=2': { ...itinerary, totalKopecks: 890000 },
    '/trips': { ...trip, itinerary: { ...itinerary, totalKopecks: 890000 } },
    [base + '/payments']: new Error('Обрыв'),
  })
  fireEvent.click(await screen.findByText('Согласовать маршрут'))
  await screen.findByText('Пассажиры')
  expect(writes[0]?.headers.get('X-Adventure-Generation')).toBe(generation)
  expect(writes[0]?.body).toEqual({ expectedAccountId: session.accountId, revision: 2 })
  expect(writes[1]?.body).toEqual({ revision: 2, routeVersion: 'winter', mode: 'checkout' })
  select('Взрослый 1', 1)
  fireEvent.change(screen.getByLabelText('Взрослый 2'), { target: { value: 'traveller-1' } })
  expect(screen.getByText('Этот пассажир уже выбран.')).toBeVisible()
  select('Взрослый 2', 2)
  expect(button('Обновить все брони')).toBeDisabled()
  select('Ребенок 1', 3)
  click('Обновить все брони')
  await screen.findByText('Цена изменилась')
  expect(writes[2]?.body).toEqual(consent)
  expect(button('Перейти к тестовой оплате')).toBeDisabled()
  fireEvent.click(screen.getByLabelText(/Подтверждаю условия/))
  click('Перейти к тестовой оплате')
  await screen.findByRole('alert')
  expect(writes[3]?.body).toEqual({ quoteVersion: 2, totalKopecks: 900000, currency: 'RUB' })
  expect(new Set(writes.map(w => w.headers.get('Idempotency-Key')).filter(Boolean))).toHaveLength(4)
  replies['/session'] = session
  replies[base] = { ...reserved, status: 'paying', payment: { ...operation, status: 'checking' } }
  click('Обновить заказ')
  expect(await screen.findByText('Проверяем оплату')).toBeVisible()
  expect(screen.queryByText('Продолжить тестовую оплату')).toBeNull()
  expect(writes).toHaveLength(4)
  expect(request.mock.calls.at(-1)?.[0]).toBe('/api/v1' + base)
})

it('сохраняет билеты при ожидании отеля, подтверждает отмену и допускает к карте после возврата', async () => {
  const { writes } = setup(partial)
  await screen.findByText('Обращение № case-01')
  expect(button('Начать поездку')).toBeDisabled()
  expect(screen.getAllByText('Скачать оригинал PDF')).toHaveLength(3)
  fireEvent.click(screen.getByLabelText(/Отменить услугу «Демо-отель/))
  expect(button('Отменить без штрафа')).toBeDisabled()
  fireEvent.click(screen.getByLabelText(/Подтверждаю отмену/))
  click('Отменить без штрафа')
  await screen.findByText('Частичный возврат')
  expect(screen.getByText(/Возвращен$/)).toHaveTextContent('2 993,33')
  expect(writes[0]?.body).toEqual({ quoteVersion: 2, serviceIds: ['s4'] })
  click('Начать поездку')
  expect(await screen.findByRole('heading', { name: 'Поездка идет' })).toBeVisible()
  expect(writes[1]).toMatchObject({ url: '/adventure/start', body: { revision: 2 } })
})

it('отозванный оригинал закрывает заказ, перезапуск игры не отменяет его', async () => {
  const { writes, replies } = setup(ready, {
    [base + '/documents/d1/versions/1']: new Response(null, { status: 403 }),
  })
  await screen.findByText('Заказ № order-01')
  const file = screen.getAllByText('Скачать оригинал PDF')[0]!
  expect(file).not.toBeVisible()
  fireEvent.click(screen.getByText('Квитанция · Пассажир 1'))
  expect(file).toBeVisible()
  fireEvent.click(file)
  expect(await screen.findByRole('alert')).toHaveTextContent('Доступ')
  expect(screen.queryByText('Заказ № order-01')).toBeNull()
  replies[base] = partial
  click('Обновить заказ')
  fireEvent.click(await screen.findByText('Начать новую игру'))
  await screen.findByLabelText('Бюджет на всех, ₽')
  expect(writes.map(w => w.url)).toEqual(['/adventure/restart'])
})

it('блокирует обновление без пригодного профиля', async () => {
  const { writes } = setup(draft, {
    '/checkout': { ...conditions, profiles: conditions.profiles.map((p, i) => i ? p : { ...p, phone: 'unsupported' }) },
  })
  fireEvent.change(await screen.findByLabelText('Взрослый 1'), { target: { value: 'traveller-1' } })
  expect(screen.getByText(/Нужны тестовый внутренний паспорт/)).toBeVisible()
  expect(button('Обновить все брони')).toBeDisabled()
  expect(writes).toHaveLength(0)
})

it('после конфликта оплаты и обрыва сети не использует прежнее подтверждение', async () => {
  const { writes } = setup(reserved, { [base + '/payments']: new Response(null, { status: 409 }) })
  fireEvent.click(await screen.findByLabelText(/Подтверждаю условия/))
  click('Перейти к тестовой оплате')
  await screen.findByRole('alert')
  click('Обновить заказ')
  expect(await screen.findByLabelText(/Подтверждаю условия/)).not.toBeChecked()
  act(() => { window.dispatchEvent(new Event('offline')) })
  expect(button('Обновить все брони')).toBeDisabled()
  act(() => { window.dispatchEvent(new Event('online')) })
  await waitFor(() => expect(screen.queryByRole('alert')).toBeNull())
  expect(writes).toHaveLength(1)
})

it('привязка с существующим заказом не вызывает повторного согласования даже при двойном нажатии', async () => {
  const { writes } = setup(undefined, { '/trips': { ...trip, orderId: 'order-01' }, [base]: ready })
  const agree = await screen.findByText('Согласовать маршрут')
  fireEvent.click(agree)
  fireEvent.click(agree)
  expect(await screen.findByText('Оплата подтверждена')).toBeVisible()
  expect(writes.map(w => w.url)).toEqual(['/trips'])
})

it('не заменяет отсутствующий оплаченный заказ новой оплатой', async () => {
  const { writes } = setup(undefined, {
    '/trips/trip-01/orders': Response.json({ code: 'demo_order_missing' }, { status: 409 }),
  })
  fireEvent.click(await screen.findByText('Открыть оплаченный демозаказ'))
  expect(await screen.findByRole('alert')).toHaveTextContent('нет оплаченного демозаказа')
  expect(writes[1]?.body).toMatchObject({ mode: 'prepaid' })
  expect(writes).toHaveLength(2)
})

it('при полной отмене отправляет все услуги один раз и ждет подтверждения возврата', async () => {
  const { writes } = setup(ready, {
    [base + '/cancellations']: {
      ...ready, status: 'cancelled', payment: { ...ready.payment, status: 'refund_pending' },
      services: ready.services.map(s => ({ ...s, status: 'cancelled' })),
    },
  })
  fireEvent.click(await screen.findByText('Выбрать все для отмены'))
  fireEvent.click(screen.getByLabelText(/Подтверждаю отмену/))
  click('Отменить без штрафа')
  expect(await screen.findByText('Возврат в обработке')).toBeVisible()
  expect(button('Начать поездку')).toBeDisabled()
  expect(screen.queryByText('Скачать оригинал PDF')).toBeNull()
  expect(writes).toHaveLength(1)
  expect(writes[0]?.body).toEqual({ quoteVersion: 2, serviceIds: ['s1', 's2', 's3', 's4'] })
})

it('после отказа старта читает обновленный заказ и сохраняет revealed', async () => {
  const { writes, replies } = setup(ready, { '/adventure/start': new Response(null, { status: 409 }) })
  fireEvent.click(await screen.findByText('Начать поездку'))
  replies[base] = partial
  fireEvent.click(await screen.findByText('Обновить данные'))
  expect(await screen.findByText('Обращение № case-01')).toBeVisible()
  expect(button('Начать поездку')).toBeDisabled()
  expect(writes.map(w => w.url)).toEqual(['/adventure/start'])
})

it('проверяет сумму, брони, HTTPS и игровой сегмент независимо от наличия документов', () => {
  const value = order.parse(reserved)
  const pay = payment.parse(operation)
  expect(paymentUrl(value, pay)).toBe(operation.checkoutUrl)
  expect(paymentUrl(value, { ...pay, checkoutUrl: 'javascript:alert(1)' })).toBeUndefined()
  expect(paymentUrl(value, { ...pay, amountKopecks: 1 })).toBeUndefined()
  expect(canPay(value, itinerary, Date.parse(until))).toBe(false)
  expect(canPay(value, itinerary, Date.parse(until) - 1)).toBe(true)
  value.services[0]!.reservation.status = 'pending'
  expect(canPay(value, itinerary, 0)).toBe(false)
  value.services[0]!.reservation.status = 'held'
  value.quote.totalKopecks++
  expect(canPay(value, itinerary, 0)).toBe(false)
  value.quote.totalKopecks = 0
  expect(order.safeParse(value).success).toBe(false)
  const free = order.parse(reserved)
  free.quote.lines[0]!.totalKopecks = 0
  free.quote.totalKopecks -= 240267
  free.quote.adjustments.push({ id: 'promo', amountKopecks: 240267, kind: 'discount', included: false, recipient: 'Демо' })
  expect(canPay(free, itinerary, 0)).toBe(true)
  const hotel = free.services[3]!.details
  if ('guestIds' in hotel) hotel.guestIds.pop()
  expect(canPay(free, itinerary, 0)).toBe(false)
  expect(price(9007199254740899).replace(/\s/g, '')).toBe('90071992547408,99₽')
  expect(price(Number.MAX_SAFE_INTEGER)).toContain(',91')
  const game = order.parse(ready)
  expect(canStart(game)).toBe(true)
  game.services[0]!.status = 'cancelled'
  expect(canStart(game)).toBe(false)
})
