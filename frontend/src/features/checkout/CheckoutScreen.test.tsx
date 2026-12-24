import { act, fireEvent, render, screen, waitFor } from '@testing-library/react'
import { expect, it, vi } from 'vitest'
import { App } from '@/App'
import { SearchScreen } from '@/features/search/SearchScreen'
import { createAdventureClient } from '@/api/client'
import { form, generation, journey, readResponse } from '@/test/adventure'
import { order, payment } from '@/api/order'
import { marker, ownerKey } from '@/features/offline/storage'
import * as offline from '@/features/offline/sync'
import { canPay, canStart, paymentUrl, price } from './rules'
import itinerary from '../../../../docs/api/fixtures/mvp/itinerary.json'
import partial from '../../../../docs/api/fixtures/mvp/partial.json'
import ready from '../../../../docs/api/fixtures/mvp/ready.json'
import cancelled from '../../../../docs/api/fixtures/mvp/cancelled.json'
import account from '../../../../docs/api/fixtures/mvp/session.json'
import movement from '../../../../docs/api/fixtures/mvp/trip.json'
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
    details: s.details.segments
      ? { ...s.details, segments: s.details.segments.map(seg => ({ ...seg, status: 'reserved' })) }
      : s.details,
    verification: 'pending', reservation: { status: 'held', expiresAt: until } })),
}
const paying = { ...reserved, status: 'paying', acceptedVersion: reserved.quote.version, payment: operation }
const draft = { ...reserved, status: 'draft', quote: { ...reserved.quote, version: 1 }, passengers: [], consents: [] }
const base = '/orders/order-01'
const button = (name: string) => screen.getByRole('button', { name })
const click = (name: string) => fireEvent.click(button(name))

function setup(initial?: unknown, overrides: Record<string, unknown> = {}, app = false) {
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
    if (url === '/adventure') return readResponse(replies[url] ?? revealed)
    if (url === '/session/activity') return Response.json(replies['/session'])
    if (options?.method === 'POST') {
      writes.push({ url, body: JSON.parse(String(options.body)), headers: new Headers(options.headers) })
    }
    const reply = replies[url]
    if (reply instanceof Promise) return reply
    if (reply instanceof Error || reply === undefined) throw new Error(url)
    if (url === '/adventure/start' && !(reply instanceof Response)) {
      const tripId = (replies['/session'] as { tripId?: string })?.tripId ?? trip.tripId
      const path = '/trips/' + tripId
      const { revision, position } = reply as ReturnType<typeof journey>
      replies[path] = { ...trip, tripId, adventure: reply, sequence: position }
      replies[path + '/position'] = { ...movement, tripId, routeVersion: trip.routeVersion, revision, sequence: position }
    }
    return reply instanceof Response ? reply : Response.json(reply)
  })
  vi.stubGlobal('fetch', request)
  if (app) window.history.replaceState(null, '', '/?search')
  const client = createAdventureClient()
  const view = render(app ? <App /> : <SearchScreen client={client} aboutOpen={false} />)
  return { replies, request, writes, client, ...view }
}

function select(label: string, index: number) {
  fireEvent.change(screen.getByLabelText(label), { target: { value: 'traveller-' + index } })
  fireEvent.click(screen.getByLabelText(new RegExp('обработку данных .*Пассажир ' + index)))
}

function cachedPage(event: 'pagehide' | 'pageshow') {
  act(() => { window.dispatchEvent(new PageTransitionEvent(event, { persisted: true })) })
}

function loseAccess(detail?: offline.LostAccess) {
  act(() => { window.dispatchEvent(new CustomEvent('offline-access-lost', { detail })) })
}

it.each(['session', 'trip', 'logout'])('при отзыве доступа скрывает заказ и черновик (%s)', async reason => {
  const { writes } = setup(reserved)
  await screen.findByLabelText('Взрослый 1')
  select('Взрослый 1', 2)
  const { accountId, offlineBinding } = session
  loseAccess(reason === 'logout' ? undefined : reason === 'trip' ? session : { accountId, offlineBinding })
  expect(screen.queryByText('Заказ № order-01')).toBeNull()
  expect(screen.queryByLabelText('Взрослый 1')).toBeNull()
  expect(screen.queryByRole('region', { name: 'Маршрут' })).toBeNull()
  expect(screen.getByRole('alert')).toHaveTextContent('Доступ к поездке закрыт')
  expect(writes).toHaveLength(0)
})

it.each(['accountId', 'offlineBinding', 'tripId'])('сохраняет готовый заказ при отзыве другого %s', async field => {
  setup(ready)
  await screen.findByText('Заказ № order-01')
  loseAccess({ ...session, [field]: 'other' })
  expect(button('Начать поездку')).toBeEnabled()
})

it.each(['initial', 'refresh', 'unrelated'])('учитывает отзыв во время чтения и запоздалый ответ (%s)', async mode => {
  const gate = Promise.withResolvers<Response>()
  const { request, writes } = setup(ready)
  if (mode === 'refresh') await screen.findByText('Заказ № order-01')
  const original = request.getMockImplementation()!
  request.mockImplementation((url, options) => url === '/api/v1' + base ? gate.promise : original(url, options))
  if (mode === 'refresh') click('Обновить заказ')
  await waitFor(() => expect(request.mock.calls.at(-1)?.[0]).toBe('/api/v1' + base))
  const signal = request.mock.calls.at(-1)?.[1]?.signal
  loseAccess(mode === 'unrelated' ? { ...session, offlineBinding: 'other' } : session)
  if (mode === 'refresh') expect(signal?.aborted).toBe(true)
  await act(async () => { gate.resolve(Response.json(ready)) })
  if (mode === 'unrelated') expect(await screen.findByText('Заказ № order-01')).toBeVisible()
  else {
    expect(screen.queryByText('Заказ № order-01')).toBeNull()
    expect(screen.getByRole('alert')).toHaveTextContent('Доступ к поездке закрыт')
  }
  expect(writes).toHaveLength(0)
})

it.each(['тот же заказ', 'другая привязка', 'другой заказ', 'сбой чтения', 'отказ в доступе', 'другой расчет'])(
  'в приложении после возврата из кеша проверяет черновик пассажиров - %s', async scenario => {
    const { replies, request, writes } = setup(reserved, {}, true)
    try {
      await screen.findByLabelText('Взрослый 1')
      select('Взрослый 1', 2)
      cachedPage('pagehide')
      expect(screen.queryByLabelText('Взрослый 1')).toBeNull()
      if (scenario === 'другая привязка') replies['/session'] = { ...session, offlineBinding: 'other' }
      const orderId = scenario === 'другой заказ' ? 'order-02' : 'order-01'
      replies['/trips/trip-01'] = { ...trip, orderId }
      const gate = Promise.withResolvers<Response>()
      const url = '/orders/' + orderId
      replies[url] = gate.promise
      request.mockClear()
      cachedPage('pageshow')
      await waitFor(() => expect(request.mock.calls.some(([path]) => path === '/api/v1' + url)).toBe(true))
      expect(screen.queryByText(/Заказ №/)).toBeNull()
      expect(screen.queryByLabelText('Взрослый 1')).toBeNull()
      if (scenario === 'сбой чтения' || scenario === 'отказ в доступе') {
        gate.resolve(new Response(null, { status: scenario === 'сбой чтения' ? 503 : 403 }))
        await screen.findByText(/Не удалось подтвердить результат|Доступ к поездке закрыт/)
        replies[url] = reserved
        click('Обновить заказ')
      } else {
        const quote = scenario === 'другой расчет' ? { ...reserved.quote, version: 3 } : reserved.quote
        gate.resolve(Response.json({ ...reserved, orderId, quote }))
      }
      const passenger = await screen.findByLabelText('Взрослый 1')
      if (scenario === 'тот же заказ') {
        expect(passenger).toHaveValue('traveller-2')
        expect(screen.getByLabelText(/обработку данных .*Пассажир 2/)).toBeChecked()
        expect(screen.queryByText('Перейти к тестовой оплате')).toBeNull()
      } else expect(passenger).toHaveValue('')
      expect(writes).toHaveLength(0)
    } finally {
      window.history.replaceState(null, '', '/')
    }
  },
)

it('сохраняет правки, если при уходе в кеш аккаунт успел закрыть оформление до его pagehide', async () => {
  const { client, writes } = setup(reserved)
  await screen.findByLabelText('Взрослый 1')
  select('Взрослый 1', 2)
  act(() => client.forget(true))
  expect(screen.queryByLabelText('Взрослый 1')).toBeNull()
  await act(() => client.load())
  expect(await screen.findByLabelText('Взрослый 1')).toHaveValue('traveller-2')
  expect(screen.getByLabelText(/обработку данных .*Пассажир 2/)).toBeChecked()
  expect(writes).toHaveLength(0)
})

it('не восстанавливает правку, если аккаунт и оформление видят разные привязки при возврате из кеша', async () => {
  const { request } = setup(reserved, {}, true)
  try {
    await screen.findByLabelText('Взрослый 1')
    select('Взрослый 1', 2)
    cachedPage('pagehide')
    request.mockResolvedValueOnce(Response.json({ ...session, offlineBinding: 'other' }))
    cachedPage('pageshow')
    await screen.findByText(/Сессия изменилась/)
    expect(screen.queryByText('Заказ № order-01')).toBeNull()
    expect(screen.queryByLabelText('Взрослый 1')).toBeNull()
  } finally {
    window.history.replaceState(null, '', '/')
  }
})

it('после возврата из кеша с правкой скрывает заказ до проверки и очищает его при 401', async () => {
  const { request, writes } = setup(reserved)
  await screen.findByLabelText('Взрослый 1')
  select('Взрослый 1', 2)
  const gate = Promise.withResolvers<Response>()
  request.mockResolvedValueOnce(Response.json(itinerary)).mockImplementationOnce(() => gate.promise)
  cachedPage('pageshow')
  expect(screen.queryByText('Заказ № order-01')).toBeNull()
  expect(screen.queryByLabelText('Взрослый 1')).toBeNull()
  await waitFor(() => expect(request.mock.calls.at(-1)?.[0]).toBe('/api/v1/session'))
  gate.resolve(new Response(null, { status: 401 }))
  expect(await screen.findByText(/Войдите в аккаунт/)).toBeVisible()
  expect(screen.queryByText('Заказ № order-01')).toBeNull()
  expect(screen.queryByText('Пассажир 2')).toBeNull()
  expect(writes).toHaveLength(0)
})

it('при возврате из кеша восстанавливает правку только после проверки прав на тот же заказ', async () => {
  const { request, writes } = setup(reserved)
  await screen.findByLabelText('Взрослый 1')
  select('Взрослый 1', 2)
  cachedPage('pagehide')
  expect(screen.queryByRole('region', { name: 'Маршрут' })).toBeNull()
  expect(screen.queryByLabelText('Взрослый 1')).toBeNull()
  const gate = Promise.withResolvers<Response>()
  request.mockResolvedValueOnce(Response.json(itinerary)).mockResolvedValueOnce(Response.json(session))
    .mockResolvedValueOnce(Response.json({ ...trip, orderId: 'order-01' })).mockImplementationOnce(() => gate.promise)
  cachedPage('pageshow')
  await waitFor(() => expect(request.mock.calls.at(-1)?.[0]).toBe('/api/v1' + base))
  expect(screen.queryByText('Заказ № order-01')).toBeNull()
  expect(screen.queryByLabelText('Взрослый 1')).toBeNull()
  gate.resolve(Response.json(reserved))
  expect(await screen.findByLabelText('Взрослый 1')).toHaveValue('traveller-2')
  expect(screen.queryByText('Перейти к тестовой оплате')).toBeNull()
  expect(writes).toHaveLength(0)
})

it.each([403, 503])('при возврате из кеша и ответе %i на чтение заказа скрывает старые данные', async status => {
  const { replies, writes } = setup(ready)
  await screen.findByText('Заказ № order-01')
  replies[base] = new Response(null, { status })
  cachedPage('pageshow')
  await screen.findByRole('alert')
  expect(screen.queryByText('Заказ № order-01')).toBeNull()
  expect(screen.queryByText('Скачать оригинал')).toBeNull()
  expect(writes).toHaveLength(0)
})

it('после смены владельца в другой вкладке не запрашивает прежнюю поездку и сбрасывает правку', async () => {
  const { replies, request } = setup(reserved)
  await screen.findByLabelText('Взрослый 1')
  select('Взрослый 1', 2)
  replies['/session'] = { ...session, accountId: 'owner-2', displayName: 'Другой пользователь', tripId: undefined }
  request.mockClear()
  cachedPage('pageshow')
  await screen.findByText(/Другой пользователь/)
  expect(screen.queryByText('Заказ № order-01')).toBeNull()
  expect(screen.queryByLabelText('Взрослый 1')).toBeNull()
  expect(request.mock.calls.map(([url]) => url)).toEqual(['/api/v1/adventure/itinerary?revision=2', '/api/v1/session'])
})

it.each(['accountId', 'offlineBinding'])('при смене %s без tripId закрывает копию до показа нового покупателя', async field => {
  const { replies, request } = setup(ready)
  await screen.findByText('Заказ № order-01')
  const expired = vi.fn()
  window.addEventListener('account-expired', expired)
  localStorage.setItem(marker, ownerKey(session) + '1:copy')
  try {
    replies['/session'] = { ...session, [field]: 'new', displayName: 'Другой покупатель', tripId: undefined }
    request.mockClear()
    click('Обновить заказ')
    await screen.findByText(/Другой покупатель/)
    expect(expired).toHaveBeenCalledTimes(1)
    expect(request.mock.calls.at(-1)?.[0]).toBe('/api/v1/session')
    expect(screen.queryByText('Заказ № order-01')).toBeNull()
  } finally {
    window.removeEventListener('account-expired', expired)
    localStorage.removeItem(marker)
  }
})

it.each(['обновление заказа', 'возврат из кеша'])(
  'при снятии привязки в том же входе не открывает сохраненный заказ повторно, действие - %s', async action => {
    const { replies, request, writes } = setup(ready)
    await screen.findByText('Заказ № order-01')
    replies['/session'] = { ...session, tripId: undefined }
    request.mockClear()
    if (action === 'обновление заказа') click('Обновить заказ')
    else cachedPage('pageshow')
    expect(await screen.findByRole('alert')).toHaveTextContent('Изменилась активная поездка')
    expect(request.mock.calls.map(([url]) => url)).toEqual(['/api/v1/adventure/itinerary?revision=2', '/api/v1/session'])
    expect(screen.queryByText('Заказ № order-01')).toBeNull()
    expect(screen.queryByText('Выбрать все для отмены')).toBeNull()
    expect(screen.queryByText('Начать поездку')).toBeNull()
    replies['/adventure'] = { ...form, revision: 3 }
    click('Обновить заказ')
    await screen.findByLabelText('Начало поездки')
    expect(writes).toHaveLength(0)
  },
)

it('не открывает прежнюю поездку при смене владельца даже при совпадении tripId', async () => {
  const { replies, request } = setup(reserved)
  await screen.findByLabelText('Взрослый 1')
  select('Взрослый 1', 2)
  replies['/session'] = { ...session, accountId: 'owner-2' }
  request.mockClear()
  cachedPage('pageshow')
  expect(await screen.findByRole('alert')).toHaveTextContent('Изменился владелец')
  expect(screen.queryByText('Заказ № order-01')).toBeNull()
  expect(request.mock.calls.at(-1)?.[0]).toBe('/api/v1/session')
})

it('при повторном изменении копии после отмены один раз читает заказ и не повторяет POST', async () => {
  const { replies, request, writes } = setup(ready)
  await screen.findByText('Заказ № order-01')
  replies[base] = cancelled
  request.mockClear()
  const revoke = vi.spyOn(offline, 'revokeUnavailableFiles').mockResolvedValue('recheck')
  try {
    fireEvent.click(screen.getByLabelText(/Отменить услугу «Демо-отель/))
    fireEvent.click(screen.getByLabelText(/Подтверждаю отмену/))
    click('Отменить без штрафа')
    expect(await screen.findByRole('alert')).toHaveTextContent('Копия поездки снова изменилась')
    expect(request.mock.calls.map(([url, options]) => [url, options?.method])).toEqual([
      ['/api/v1/orders/order-01/cancellations', 'POST'], ['/api/v1/orders/order-01', 'GET'],
    ])
    expect(writes).toHaveLength(1)
  } finally {
    revoke.mockRestore()
  }
})

it('не переносит правки в другой заказ того же владельца', async () => {
  const { replies, writes } = setup(reserved)
  await screen.findByLabelText('Взрослый 1')
  select('Взрослый 1', 2)
  replies['/trips/trip-01'] = { ...trip, orderId: 'order-02' }
  replies['/orders/order-02'] = { ...reserved, orderId: 'order-02' }
  cachedPage('pageshow')
  await screen.findByText('Заказ № order-02')
  expect(screen.getByLabelText('Взрослый 1')).toHaveValue('')
  expect(screen.getByLabelText(/Подтверждаю условия/)).not.toBeChecked()
  expect(writes).toHaveLength(0)
})

it('отбрасывает запоздалый ответ, если при возврате из кеша доступ уже отозван', async () => {
  const { request, replies } = setup(reserved)
  await screen.findByText('Заказ № order-01')
  const gate = Promise.withResolvers<Response>()
  request.mockImplementationOnce(() => gate.promise)
  click('Обновить заказ')
  const pending = request.mock.calls.at(-1)?.[1]?.signal
  replies['/adventure/itinerary?revision=2'] = new Response(null, { status: 401 })
  cachedPage('pageshow')
  expect(pending?.aborted).toBe(true)
  await screen.findByRole('alert')
  await act(async () => { gate.resolve(Response.json(itinerary)) })
  expect(screen.queryByText('Заказ № order-01')).toBeNull()
  expect(screen.queryByLabelText('Взрослый 1')).toBeNull()
})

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
  click('Продолжить у провайдера')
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
  const send = vi.fn()
  vi.stubGlobal('WebSocket', class {
    send = send
    onopen?: () => void
    constructor() { queueMicrotask(() => this.onopen?.()) }
    close() {}
  })
  const { writes, replies } = setup(partial)
  await screen.findByText('Обращение № case-01')
  expect(screen.queryByRole('button', { name: 'Начать путешествие' })).toBeNull()
  expect(button('Начать поездку')).toBeDisabled()
  expect(screen.getAllByText('Скачать оригинал')).toHaveLength(3)
  fireEvent.click(screen.getByLabelText(/Отменить услугу «Демо-отель/))
  expect(button('Отменить без штрафа')).toBeDisabled()
  fireEvent.click(screen.getByLabelText(/Подтверждаю отмену/))
  click('Отменить без штрафа')
  await screen.findByText('Частичный возврат')
  expect(screen.getByText(/Возвращен$/)).toHaveTextContent('2 993,33')
  expect(writes[0]?.body).toEqual({ quoteVersion: 2, serviceIds: ['s4'] })
  replies['/session'] = { ...session, tripId: undefined }
  click('Начать поездку')
  expect(await screen.findByRole('heading', { name: 'Поездка идет' })).toBeVisible()
  expect(writes[1]).toMatchObject({ url: '/adventure/start', body: { revision: 2 } })
  expect(writes[1]?.headers.get('X-Adventure-Generation')).toBe(generation)
  expect(send).toHaveBeenCalledWith(JSON.stringify({ type: 'subscribe', tripId: 'trip-01', after: 0 }))
  expect(button('Дальше')).toBeEnabled()
})

it.each([
  ['text/plain; charset=utf-8', 'document.txt', 'ДЕМО\nКвитанция <билет>'],
  ['application/pdf', 'document.pdf', '%PDF-1.7'],
])('скачивает %s без изменения содержимого и раскрытия маршрута в имени', async (type, filename, content) => {
  const createObjectURL = vi.fn<(file: Blob) => string>(() => 'blob:original')
  vi.stubGlobal('URL', class extends URL {
    static createObjectURL = createObjectURL
    static revokeObjectURL = vi.fn()
  })
  const link = vi.spyOn(HTMLAnchorElement.prototype, 'click').mockImplementation(() => {})
  try {
    const url = base + '/documents/d1/versions/1'
    const { request } = setup(ready, {
      [url]: new Response(content, { headers: { 'Content-Type': type, 'Content-Disposition': 'attachment; filename=city.pdf' } }),
    })
    fireEvent.click(await screen.findByText('Квитанция · Пассажир 1'))
    expect(screen.getAllByText(/Оригинал может раскрыть направление/)[0]).toBeVisible()
    expect(request.mock.calls.some(([path]) => String(path).includes('/documents/'))).toBe(false)
    fireEvent.click(screen.getAllByText('Скачать оригинал')[0]!)
    await waitFor(() => expect(link).toHaveBeenCalledTimes(1))
    expect(request.mock.calls.at(-1)?.[0]).toBe('/api/v1' + url)
    expect(link.mock.contexts[0]).toMatchObject({ download: filename, href: 'blob:original' })
    const file = createObjectURL.mock.calls[0]![0]
    expect([...new Uint8Array(await file.arrayBuffer())]).toEqual([...new TextEncoder().encode(content)])
  } finally {
    link.mockRestore()
  }
})

it.each([
  ['text/html', '<b>ДЕМО</b>'], ['image/svg+xml', '<svg/>'], ['text/plain; charset=utf-16', 'ДЕМО'],
  ['text/plain', ''], ['application/pdf', ''],
])('отклоняет недопустимый или пустой файл %s', async (type, content) => {
  const createObjectURL = vi.fn()
  vi.stubGlobal('URL', class extends URL { static createObjectURL = createObjectURL })
  setup(ready, { [base + '/documents/d1/versions/1']: new Response(content, { headers: { 'Content-Type': type } }) })
  fireEvent.click(await screen.findByText('Квитанция · Пассажир 1'))
  fireEvent.click(screen.getAllByText('Скачать оригинал')[0]!)
  expect(await screen.findByRole('alert')).toBeVisible()
  expect(createObjectURL).not.toHaveBeenCalled()
})

it('после использования отеля скрывает ожидание ваучера и сохраняет допуск к поездке', async () => {
  const value = order.parse(ready)
  const hotel = value.services.find(s => 'property' in s.details)!
  hotel.status = 'used'
  hotel.verification = 'pending'
  setup(value)
  await screen.findByText('Использовано')
  expect(screen.queryByText(/Ваучер откроется|Ваучер ·|Проверяем$/)).toBeNull()
  expect(button('Начать поездку')).toBeEnabled()
})

it.each([403, 422, 503])('при ответе %i на скачивание отзывает версию только при отказе в доступе', async status => {
  const response = new Response(null, { status })
  const { request } = setup(ready, { [base + '/documents/d1/versions/1']: response })
  await screen.findByText('Заказ № order-01')
  const revoke = vi.spyOn(offline, 'revokeUnavailableFiles')
  try {
    request.mockClear()
    fireEvent.click(screen.getByText('Квитанция · Пассажир 1'))
    fireEvent.click(screen.getAllByText('Скачать оригинал')[0]!)
    await screen.findByRole('alert')
    expect(request.mock.calls.map(([url]) => url)).toEqual(['/api/v1/orders/order-01/documents/d1/versions/1'])
    if (status === 403) {
      expect(revoke).toHaveBeenCalledExactlyOnceWith(
        expect.objectContaining({ accountId: session.accountId, offlineBinding: session.offlineBinding }),
        expect.objectContaining({ tripId: session.tripId, orderId: 'order-01' }),
        { denied: expect.objectContaining({ documentId: 'd1', version: 1 }) },
      )
    } else expect(revoke).not.toHaveBeenCalled()
  } finally {
    revoke.mockRestore()
  }
})

it('отозванный оригинал закрывает заказ, перезапуск игры не отменяет его', async () => {
  const { writes, replies } = setup(ready, {
    [base + '/documents/d1/versions/1']: new Response(null, { status: 403 }),
  })
  await screen.findByText('Заказ № order-01')
  const file = screen.getAllByText('Скачать оригинал')[0]!
  expect(file).not.toBeVisible()
  fireEvent.click(screen.getByText('Квитанция · Пассажир 1'))
  expect(file).toBeVisible()
  fireEvent.click(file)
  expect(await screen.findByRole('alert')).toHaveTextContent('Доступ')
  expect(screen.queryByText('Заказ № order-01')).toBeNull()
  replies[base] = partial
  click('Обновить заказ')
  fireEvent.click(await screen.findByText('Начать новую игру'))
  expect(await screen.findByRole('alertdialog')).toHaveAccessibleDescription(/не отменит заказ/)
  expect(writes).toHaveLength(0)
  fireEvent.click(screen.getByRole('button', { name: 'Начать заново' }))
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

it('не дает повторить оплату отклоненного расчета, даже если бронь еще действует', async () => {
  const { writes } = setup({ ...reserved, payment: { ...operation, status: 'failed' } })
  await screen.findByText('Заказ № order-01')
  expect(screen.queryByLabelText(/Подтверждаю условия/)).toBeNull()
  expect(screen.queryByText('Продолжить тестовую оплату')).toBeNull()
  expect(screen.getByText('Обновить все брони')).toBeVisible()
  expect(writes).toHaveLength(0)
})

it.each(['pending', 'checking', 'confirmed', 'refund_pending', 'partially_refunded', 'refunded'])(
  'не разрешает менять брони и создавать новый платеж при статусе %s', async status => {
    const { writes } = setup({ ...reserved, payment: { ...operation, status }, quote: { ...reserved.quote, version: 3 } })
    await screen.findByText('Заказ № order-01')
    expect(screen.queryByText('Обновить все брони')).toBeNull()
    expect(screen.queryByText('Перейти к тестовой оплате')).toBeNull()
    expect(writes).toHaveLength(0)
  },
)

it('после конфликта оплаты и обрыва сети не использует прежнее подтверждение', async () => {
  const { writes } = setup(reserved, { [base + '/payments']: new Response(null, { status: 409 }) })
  fireEvent.click(await screen.findByLabelText(/Подтверждаю условия/))
  click('Перейти к тестовой оплате')
  click('Продолжить у провайдера')
  await screen.findByRole('alert')
  click('Обновить заказ')
  expect(await screen.findByLabelText(/Подтверждаю условия/)).not.toBeChecked()
  act(() => { window.dispatchEvent(new Event('offline')) })
  expect(button('Обновить все брони')).toBeDisabled()
  act(() => { window.dispatchEvent(new Event('online')) })
  await waitFor(() => expect(screen.queryByRole('alert')).toBeNull())
  expect(writes).toHaveLength(1)
})

it('после правок и 422 сохраняет пассажиров, но исключает оплату прежней версии', async () => {
  const { replies, writes } = setup(reserved, {
    [base + '/refresh']: Response.json({ fields: { consents: 'Уточните полномочия' } }, { status: 422 }),
  })
  fireEvent.click(await screen.findByLabelText(/Подтверждаю условия/))
  select('Взрослый 1', 2)
  select('Взрослый 2', 1)
  select('Ребенок 1', 3)
  click('Обновить все брони')
  expect(await screen.findByRole('alert')).toHaveTextContent('Уточните полномочия')
  expect(screen.getByLabelText('Взрослый 1')).toHaveValue('traveller-2')
  expect(screen.queryByLabelText(/Подтверждаю условия/)).toBeNull()
  expect(screen.queryByText('Перейти к тестовой оплате')).toBeNull()
  replies[base + '/refresh'] = { ...reserved, quote: { ...reserved.quote, version: 3 } }
  click('Обновить все брони')
  expect(await screen.findByLabelText(/Подтверждаю условия.*№ 3/)).not.toBeChecked()
  expect(button('Перейти к тестовой оплате')).toBeDisabled()
  expect(writes.map(w => w.url)).toEqual([base + '/refresh', base + '/refresh'])
})

it('после первой правки позволяет явно сбросить ввод без повторного подтверждения за пользователя', async () => {
  const { writes } = setup(reserved)
  fireEvent.click(await screen.findByLabelText(/Подтверждаю условия/))
  fireEvent.change(screen.getByLabelText('Взрослый 1'), { target: { value: 'traveller-2' } })
  expect(screen.queryByLabelText(/Подтверждаю условия/)).toBeNull()
  click('Сбросить правки')
  expect(screen.getByLabelText('Взрослый 1')).toHaveValue('')
  expect(screen.getByLabelText(/Подтверждаю условия/)).not.toBeChecked()
  expect(writes).toHaveLength(0)
})

it.each(['ночь', 'участок', 'повтор', 'подмена', 'дата выезда'] as const)(
  'не разрешает оплату неполного маршрута, случай %s', defect => {
    const value = order.parse(reserved)
    const hotel = value.services[3]!.details
    const ticket = value.services[1]!.details
    if (!('nights' in hotel && 'segments' in ticket)) throw new Error('Нужны отель и билет')
    if (defect === 'ночь') hotel.nights.pop()
    if (defect === 'дата выезда') hotel.nights[1]!.date = itinerary.checkOut
    if (defect === 'участок') ticket.segments[1]!.status = 'cancelled'
    if (defect === 'повтор') ticket.segments[1] = { ...ticket.segments[0]! }
    if (defect === 'подмена') ticket.segments[1]!.number = 'Другой поезд'
    expect(canPay(value, itinerary, Date.now())).toBe(false)
  },
)

it.each(['сумма', 'бронь', 'версия', 'состав'] as const)(
  'запрещает продолжить pending при расхождении, случай %s', async defect => {
    const value = order.parse(paying)
    if (defect === 'сумма') value.quote.lines[0]!.totalKopecks++
    if (defect === 'бронь') value.services[1]!.reservation.expiresAt = '2000-01-01T00:00:00Z'
    if (defect === 'версия') value.acceptedVersion = 1
    if (defect === 'состав') value.consents.pop()
    const { writes } = setup(value)
    await screen.findByText('Ожидаем оплату')
    expect(screen.queryByText('Продолжить тестовую оплату')).toBeNull()
    expect(writes).toHaveLength(0)
  },
)

it('показывает продолжение корректного pending без создания второго платежа', async () => {
  const { writes } = setup(paying)
  expect(await screen.findByText('Продолжить тестовую оплату')).toBeEnabled()
  expect(screen.queryByText('Перейти к тестовой оплате')).toBeNull()
  expect(writes).toHaveLength(0)
})

async function prepareResume() {
  const view = setup(paying)
  const resume = await screen.findByText('Продолжить тестовую оплату')
  const assign = vi.fn()
  vi.stubGlobal('location', { origin: location.origin, assign })
  return { ...view, resume, assign }
}

it('продолжает оплату только по заново полученной ссылке без повторного POST', async () => {
  const { replies, request, writes, resume, assign } = await prepareResume()
  const fresh = 'https://payments.example.invalid/demo/fresh'
  replies[base] = { ...paying, payment: { ...operation, checkoutUrl: fresh } }
  fireEvent.click(resume)
  fireEvent.click(resume)
  await waitFor(() => expect(assign).toHaveBeenCalledWith(fresh))
  expect(assign).toHaveBeenCalledOnce()
  expect(request.mock.calls.filter(([url]) => url === '/api/v1' + base)).toHaveLength(2)
  expect(writes).toHaveLength(0)
})

it('при потере брони до нажатия не открывает старую форму', async () => {
  const { replies, writes, resume, assign } = await prepareResume()
  replies[base] = { ...paying, payment: { ...operation, checkoutUrl: undefined } }
  fireEvent.click(resume)
  expect(await screen.findByText(/Не удалось подтвердить условия оплаты/)).toBeVisible()
  expect(screen.queryByText('Продолжить тестовую оплату')).toBeNull()
  expect(assign).not.toHaveBeenCalled()
  expect(writes).toHaveLength(0)
})

it.each(['владелец', 'сессия', 'привязка', 'игра без заказа', 'заказ', 'расчет', 'сумма', 'платеж', 'обрыв', 'нет доступа'] as const)(
  'прерывает переход к оплате при изменении данных или сбое, случай %s', async defect => {
    const { replies, writes, resume, assign } = await prepareResume()
    if (defect === 'владелец') replies['/session'] = { ...session, accountId: 'other' }
    if (defect === 'сессия') replies['/session'] = { ...session, offlineBinding: 'other' }
    if (defect === 'игра без заказа') {
      replies['/adventure/itinerary?revision=2'] = Response.json({ code: 'action_unavailable' }, { status: 409 })
      replies['/trips/trip-01'] = { ...trip, itinerary: undefined, gameOnly: true }
    }
    if (defect === 'привязка') replies['/session'] = { ...session, tripId: undefined }
    if (defect === 'заказ') {
      replies['/trips/trip-01'] = { ...trip, orderId: 'other' }
      replies['/orders/other'] = { ...paying, orderId: 'other' }
    }
    if (defect === 'сумма') {
      const updated = structuredClone(paying)
      updated.quote.totalKopecks++
      updated.quote.lines[0]!.baseKopecks++
      updated.quote.lines[0]!.totalKopecks++
      updated.payment.amountKopecks++
      replies[base] = updated
    }
    if (defect === 'расчет') replies[base] = {
      ...paying, quote: { ...paying.quote, version: 3 }, acceptedVersion: 3, payment: { ...operation, quoteVersion: 3 },
    }
    if (defect === 'платеж') replies[base] = { ...paying, payment: { ...operation, paymentId: 'other' } }
    if (defect === 'обрыв') replies[base] = new Error('Обрыв')
    if (defect === 'нет доступа') replies[base] = new Response(null, { status: 403 })
    fireEvent.click(resume)
    await screen.findByRole('alert')
    expect(assign).not.toHaveBeenCalled()
    expect(writes).toHaveLength(0)
  },
)

it('при завершении платежа вместо перехода показывает новый статус', async () => {
  const { replies, writes, resume, assign } = await prepareResume()
  replies[base] = ready
  fireEvent.click(resume)
  expect(await screen.findByText('Оплата подтверждена')).toBeVisible()
  expect(assign).not.toHaveBeenCalled()
  expect(writes).toHaveLength(0)
})

it('игнорирует запоздавшую ссылку после потери связи', async () => {
  const { request, writes, resume, assign } = await prepareResume()
  const gate = Promise.withResolvers<Response>()
  request.mockResolvedValueOnce(Response.json(itinerary)).mockResolvedValueOnce(Response.json(session))
    .mockResolvedValueOnce(Response.json({ ...trip, orderId: 'order-01' })).mockImplementationOnce(() => gate.promise)
  request.mockClear()
  fireEvent.click(resume)
  await waitFor(() => expect(request.mock.calls.at(-1)?.[0]).toBe('/api/v1' + base))
  act(() => { window.dispatchEvent(new Event('offline')) })
  expect(request.mock.calls.at(-1)?.[1]?.signal?.aborted).toBe(true)
  await act(async () => { gate.resolve(Response.json(paying)) })
  expect(assign).not.toHaveBeenCalled()
  expect(writes).toHaveLength(0)
})

const failed = { ...operation, status: 'failed', checkoutUrl: undefined }

it('после отказа обновляет брони и разрешает оплату только по новому подтвержденному расчету', async () => {
  const quote = { ...reserved.quote, version: 3 }
  const notifications = [{ eventId: 'failed', occurredAt: until, status: 'Оплата отклонена', action: 'Проверить заказ' }]
  const payment = { ...operation, quoteVersion: 3, paymentId: 'next', status: 'checking', checkoutUrl: undefined }
  const { writes, replies } = setup({ ...reserved, status: 'draft', payment: failed, notifications }, {
    [base + '/refresh']: { ...reserved, quote, notifications },
    [base + '/payments']: payment,
  })
  expect(await screen.findByText('Оплата отклонена')).toBeVisible()
  expect(screen.getByText(/Для повторной оплаты обновите/)).toBeVisible()
  expect(screen.queryByText('Перейти к тестовой оплате')).toBeNull()
  select('Взрослый 1', 1)
  select('Взрослый 2', 2)
  select('Ребенок 1', 3)
  click('Обновить все брони')
  const agree = await screen.findByLabelText(/Подтверждаю условия.*№ 3/)
  expect(agree).not.toBeChecked()
  expect(button('Перейти к тестовой оплате')).toBeDisabled()
  fireEvent.click(screen.getByText('История уведомлений'))
  expect(screen.getByRole('link', { name: /Открыть историю/ })).toHaveAttribute('href', '/?notifications=order-01')
  expect(screen.getByText(/Оплата отклонена\. Проверить заказ/)).toBeVisible()
  replies[base] = { ...paying, quote, acceptedVersion: 3, payment }
  fireEvent.click(agree)
  click('Перейти к тестовой оплате')
  click('Продолжить у провайдера')
  expect(await screen.findByText('Проверяем оплату')).toBeVisible()
  expect(writes).toMatchObject([
    { url: base + '/refresh', body: { quoteVersion: 2 } },
    { url: base + '/payments', body: { quoteVersion: 3, totalKopecks: quote.totalKopecks, currency: 'RUB' } },
  ])
})

it('не повторяет отклоненный платеж на той же версии даже при действующих бронях', () => {
  const value = order.parse({ ...reserved, payment: failed })
  expect(canPay(value, itinerary, Date.now())).toBe(false)
  value.quote.version++
  expect(canPay(value, itinerary, Date.now())).toBe(true)
})

it('после 401 маршрута восстанавливает игру и принимает новую гостевую сессию', async () => {
  const { request, writes } = setup(ready, { '/adventure/itinerary?revision=2': new Response(null, { status: 401 }) })
  await screen.findByRole('alert')
  request.mockResolvedValueOnce(readResponse(form, 'b'.repeat(43)))
  click('Обновить заказ')
  expect(await screen.findByLabelText('Бюджет на всех, ₽')).toBeVisible()
  expect(request.mock.calls.map(([url]) => url)).toEqual([
    '/api/v1/adventure', '/api/v1/adventure/itinerary?revision=2', '/api/v1/adventure',
  ])
  expect(writes).toHaveLength(0)
})

it('после 401 маршрута использует новое поколение и отличает гостевой 401 аккаунта', async () => {
  const events = vi.spyOn(window, 'dispatchEvent')
  const expired = expect.objectContaining({ type: 'account-expired' })
  const { request, replies } = setup(undefined, {
    '/adventure/itinerary?revision=2': new Response(null, { status: 401 }),
    '/session': new Response(null, { status: 401 }),
  })
  await screen.findByRole('alert')
  const nextGeneration = 'c'.repeat(43)
  expect(events).not.toHaveBeenCalledWith(expired)
  request.mockResolvedValueOnce(readResponse({ ...revealed, revision: 7 }, nextGeneration))
  replies['/adventure/itinerary?revision=7'] = itinerary
  click('Обновить заказ')
  expect(await screen.findByText(/Войдите в аккаунт/)).toBeVisible()
  const [url, options] = request.mock.calls.at(-2)!
  expect(url).toBe('/api/v1/adventure/itinerary?revision=7')
  expect(new Headers(options?.headers).get('X-Adventure-Generation')).toBe(nextGeneration)
  expect(events).toHaveBeenCalledWith(expired)
  events.mockRestore()
  expect(screen.queryByRole('alert')).toBeNull()
})

it('обрыв ответа о сессии в оформлении не отзывает локальную копию', async () => {
  const events = vi.spyOn(window, 'dispatchEvent')
  const response = Response.json(session)
  vi.spyOn(response, 'json').mockRejectedValue(new TypeError('network'))
  setup(ready, { '/session': response })
  expect(await screen.findByRole('alert')).toHaveTextContent('Не удалось подтвердить результат')
  expect(events).not.toHaveBeenCalledWith(expect.objectContaining({ type: 'account-expired' }))
  events.mockRestore()
})

it('привязка с существующим заказом не вызывает повторного согласования даже при двойном нажатии', async () => {
  const { writes } = setup(undefined, { '/trips': { ...trip, orderId: 'order-01' }, [base]: ready })
  const agree = await screen.findByText('Согласовать маршрут')
  fireEvent.click(agree)
  fireEvent.click(agree)
  expect(await screen.findByText('Оплата подтверждена')).toBeVisible()
  expect(writes.map(w => w.url)).toEqual(['/trips'])
})

const prepaid = { ...ready, tripId: 'trip-paid', orderId: 'paid-01' }
const resumed = { ...trip, tripId: prepaid.tripId, orderId: prepaid.orderId, adventure: { ...revealed, revision: 8 } }
const resumePath = '/trips/trip-paid/resume'

it('открывает исходную оплаченную поездку и перечитывает ее с новой ревизией', async () => {
  const { replies, writes, request } = setup(undefined, {
    '/trips/trip-01/orders': prepaid, [resumePath]: resumed,
    '/adventure/itinerary?revision=8': itinerary,
    '/trips/trip-paid': resumed, '/orders/paid-01': prepaid,
  })
  const open = await screen.findByText('Открыть оплаченный демозаказ')
  replies['/session'] = { ...session, tripId: prepaid.tripId }
  replies['/adventure'] = resumed.adventure
  fireEvent.click(open)
  expect(await screen.findByText('Заказ № paid-01')).toBeVisible()
  expect(writes.map(w => w.url)).toEqual(['/trips', '/trips/trip-01/orders', resumePath])
  expect(writes[2]?.body).toEqual({ expectedAccountId: session.accountId, revision: 2 })
  expect(writes[2]?.headers.get('X-Adventure-Generation')).toBe(generation)
  click('Обновить заказ')
  await waitFor(() => expect(request.mock.calls.filter(([url]) => url === '/api/v1/orders/paid-01')).toHaveLength(2))
  expect(screen.getByText('Оплата подтверждена')).toBeVisible()
  expect(writes).toHaveLength(3)
})

it.each([
  ['чужая поездка', new Response(null, { status: 403 })],
  ['подмена заказа', { ...resumed, orderId: 'other' }],
  ['подмена поездки', { ...resumed, tripId: 'other' }],
  ['устаревшая ревизия', { ...resumed, adventure: revealed }],
  ['смена владельца', new Response(null, { status: 409 })],
] as const)('не показывает демозаказ после ошибки привязки, случай %s', async (_, result) => {
  const { writes, request } = setup(undefined, { '/trips/trip-01/orders': prepaid, [resumePath]: result })
  fireEvent.click(await screen.findByText('Открыть оплаченный демозаказ'))
  await screen.findByRole('alert')
  expect(writes.at(-1)?.url).toBe(resumePath)
  expect(request.mock.calls.at(-1)?.[0]).toBe('/api/v1' + resumePath)
  expect(screen.queryByText('Заказ № paid-01')).toBeNull()
})

it('при обычном согласовании не переключается на другую поездку', async () => {
  const { writes } = setup(undefined, { '/trips/trip-01/orders': prepaid })
  fireEvent.click(await screen.findByText('Согласовать маршрут'))
  await screen.findByRole('alert')
  expect(writes).toHaveLength(2)
  expect(screen.queryByText('Заказ № paid-01')).toBeNull()
})

it('после отказа заново бронирует тот же заказ и оплачивает только новый расчет', async () => {
  const failed = { ...operation, status: 'failed', checkoutUrl: undefined }
  const notifications = [{ eventId: 'failed-1', occurredAt: until, status: 'Оплата отклонена', action: 'Проверить заказ' }]
  const next = { ...reserved, payment: failed, notifications, quote: { ...reserved.quote, version: 3 } }
  const { writes, replies } = setup({ ...reserved, status: 'draft', payment: failed, notifications }, {
    [base + '/refresh']: next, [base + '/payments']: { ...operation, status: 'checking', quoteVersion: 3 },
  })
  await screen.findByLabelText('Взрослый 1')
  expect(screen.queryByText('Перейти к тестовой оплате')).toBeNull()
  select('Взрослый 1', 1)
  select('Взрослый 2', 2)
  select('Ребенок 1', 3)
  click('Обновить все брони')
  const accept = await screen.findByLabelText(/Подтверждаю условия.*№ 3/)
  expect(button('Перейти к тестовой оплате')).toBeDisabled()
  fireEvent.click(screen.getByText('История уведомлений'))
  expect(screen.getByText(/Оплата отклонена. Проверить заказ/)).toBeVisible()
  fireEvent.click(accept)
  replies[base] = { ...next, status: 'paying', payment: { ...operation, status: 'checking', quoteVersion: 3 } }
  const gate = Promise.withResolvers<Response>()
  replies[base + '/payments'] = gate.promise
  const link = { name: /Открыть историю/ }
  expect(screen.getByRole('link', link)).toHaveAttribute('href', '/?notifications=order-01')
  click('Перейти к тестовой оплате')
  click('Продолжить у провайдера')
  await waitFor(() => expect(writes).toHaveLength(2))
  expect(screen.queryByRole('link', link)).toBeNull()
  await act(async () => gate.resolve(Response.json({ ...operation, status: 'checking', quoteVersion: 3 })))
  expect(await screen.findByText('Проверяем оплату')).toBeVisible()
  expect(writes.map(w => w.url)).toEqual([base + '/refresh', base + '/payments'])
  expect(writes[1]?.body).toEqual({ quoteVersion: 3, totalKopecks: 900000, currency: 'RUB' })
  expect(canPay(order.parse({ ...reserved, payment: failed }), itinerary, Date.now())).toBe(false)
  expect(canPay(order.parse({ ...next, payment: operation }), itinerary, Date.now())).toBe(false)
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

const originalPrepaid = { ...ready, tripId: 'original-trip', canCancel: false }
const resumedTrip = { ...trip, tripId: originalPrepaid.tripId, orderId: originalPrepaid.orderId, adventure: { ...revealed, revision: 7 } }
const originalResumePath = '/trips/original-trip/resume'

it('при изменении офлайн-копии после восстановления перечитывает демозаказ без повторного resume', async () => {
  const { request, writes } = setup(undefined, {
    '/trips/trip-01/orders': originalPrepaid, [originalResumePath]: resumedTrip, [base]: originalPrepaid,
  })
  const open = await screen.findByText('Открыть оплаченный демозаказ')
  const revoke = vi.spyOn(offline, 'revokeUnavailableFiles').mockResolvedValue('recheck')
  try {
    fireEvent.click(open)
    expect(await screen.findByRole('alert')).toHaveTextContent('Копия поездки снова изменилась')
    expect(writes.map(w => w.url)).toEqual(['/trips', '/trips/trip-01/orders', originalResumePath])
    expect(request.mock.calls.filter(([url]) => url === '/api/v1' + base).map(([, options]) => options?.method))
      .toEqual(['GET'])
  } finally {
    revoke.mockRestore()
  }
})

it('после нового раскрытия продолжает исходную оплаченную поездку с новой ревизией игры', async () => {
  const { writes, replies } = setup(undefined, {
    '/trips/trip-01/orders': originalPrepaid, [originalResumePath]: resumedTrip, [base]: originalPrepaid,
    '/trips/original-trip': resumedTrip, '/adventure/itinerary?revision=7': itinerary,
    '/adventure/start': { ...journey('travelling'), revision: 8 },
  })
  const open = await screen.findByText('Открыть оплаченный демозаказ')
  replies['/adventure'] = resumedTrip.adventure
  replies['/session'] = { ...session, tripId: originalPrepaid.tripId }
  fireEvent.click(open)
  fireEvent.click(open)
  expect(await screen.findByText('Оплата подтверждена')).toBeVisible()
  expect(screen.getByText('Отмена для этого заказа недоступна.')).toBeVisible()
  expect(screen.queryByLabelText(/Отменить услугу/)).toBeNull()
  expect(screen.queryByText('Выбрать все для отмены')).toBeNull()
  expect(screen.queryAllByText(/без штрафа|к возврату/i)).toHaveLength(0)
  expect(button('Начать поездку')).toBeEnabled()
  expect(writes.map(w => w.url)).toEqual(['/trips', '/trips/trip-01/orders', originalResumePath])
  expect(writes[2]?.body).toEqual({ expectedAccountId: session.accountId, revision: 2 })
  expect(writes[2]?.headers.get('X-Adventure-Generation')).toBe(generation)
  expect(writes[2]?.headers.get('Idempotency-Key')).toBeTruthy()
  click('Начать поездку')
  await screen.findByRole('heading', { name: 'Поездка идет' })
  expect(writes[3]).toMatchObject({ url: '/adventure/start', body: { revision: 7 } })
})

it.each([
  ['смене аккаунта', new Response(null, { status: 409 })],
  ['другой поездке', { ...resumedTrip, tripId: 'other' }],
  ['чужом заказе', { ...resumedTrip, orderId: 'other' }],
  ['старой ревизии', { ...resumedTrip, adventure: revealed }],
])('при %s не открывает демозаказ и не повторяет восстановление', async (_, result) => {
  const { writes } = setup(undefined, { '/trips/trip-01/orders': originalPrepaid, [originalResumePath]: result })
  fireEvent.click(await screen.findByText('Открыть оплаченный демозаказ'))
  await screen.findByRole('alert')
  expect(screen.queryByText('Заказ № order-01')).toBeNull()
  expect(writes.map(w => w.url)).toEqual(['/trips', '/trips/trip-01/orders', originalResumePath])
})

it.each([
  { ...prepaid, status: 'issuing' },
  { ...prepaid, status: 'partial' },
  { ...prepaid, payment: { ...prepaid.payment, amountKopecks: prepaid.paidKopecks - 1 } },
])('не переносит неготовый демозаказ со статусом $status', async value => {
  const { writes } = setup(undefined, { '/trips/trip-01/orders': value })
  fireEvent.click(await screen.findByText('Открыть оплаченный демозаказ'))
  await screen.findByRole('alert')
  expect(screen.queryByText('Заказ № order-01')).toBeNull()
  expect(writes.map(w => w.url)).toEqual(['/trips', '/trips/trip-01/orders'])
})

it('при обычном согласовании не переносит заказ с другой поездки', async () => {
  const { writes } = setup(undefined, { '/trips/trip-01/orders': originalPrepaid })
  fireEvent.click(await screen.findByText('Согласовать маршрут'))
  await screen.findByRole('alert')
  expect(screen.queryByText('Заказ № order-01')).toBeNull()
  expect(writes.map(w => w.url)).toEqual(['/trips', '/trips/trip-01/orders'])
})

it('не предлагает отмену во время сверки оплаченной брони до начала выписки', async () => {
  const { replies, writes } = setup({ ...paying, canCancel: true, payment: ready.payment, paidKopecks: ready.paidKopecks })
  expect(await screen.findByText('Оплата подтверждена')).toBeVisible()
  expect(screen.getByText('Проверяем брони перед выпиской')).toBeVisible()
  expect(screen.queryByText('Выбрать все для отмены')).toBeNull()
  expect(screen.queryByLabelText(/Отменить услугу/)).toBeNull()
  replies[base] = partial
  click('Обновить заказ')
  expect(await screen.findByText('Выбрать все для отмены')).toBeVisible()
  expect(writes).toHaveLength(0)
})

it.each([undefined, true])('отменяет услуги один раз и ждет подтверждения возврата при canCancel=%s', async canCancel => {
  const { writes } = setup({ ...ready, canCancel }, {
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
  expect(screen.queryByText('Скачать оригинал')).toBeNull()
  expect(writes).toHaveLength(1)
  expect(writes[0]?.body).toEqual({ quoteVersion: 2, serviceIds: ['s1', 's2', 's3', 's4'] })
})

it.each([
  { ...session, accountId: 'owner-2', tripId: undefined },
  { ...session, tripId: 'trip-02' },
  Response.json({ code: 'login_required' }, { status: 401 }),
])('при смене владельца, поездки или потере входа во время старта закрывает заказ и карту [шаг %#]', async changed => {
  const { request, replies } = setup(ready)
  const start = await screen.findByText('Начать поездку')
  replies['/session'] = changed
  request.mockClear()
  fireEvent.click(start)
  expect(await screen.findByRole('alert')).toHaveTextContent('Доступ к поездке завершен')
  expect(screen.queryByText('Заказ № order-01')).toBeNull()
  expect(screen.queryByText('Поездка идет')).toBeNull()
  expect(request.mock.calls.map(([url]) => url)).toEqual(['/api/v1/adventure/start', '/api/v1/session'])
})

it.each([
  ['отзыв сессии', 401, session, true],
  ['смена привязки', 200, session, true],
  ['копия нового входа', 401, { ...session, offlineBinding: 'new' }, false],
  ['копия другого владельца', 401, { ...session, accountId: 'other' }, false],
  ['временный сбой', 503, session, false],
] as const)('после старта сверяет копию с владельцем заказа до открытия карты - %s', async (_, status, saved, revoke) => {
  const { replies, writes } = setup(ready)
  const start = await screen.findByText('Начать поездку')
  const expired = vi.fn()
  window.addEventListener('account-expired', expired)
  localStorage.setItem(marker, ownerKey(saved) + '1:copy')
  try {
    replies['/session'] = status === 200 ? { ...session, offlineBinding: 'new' } : new Response(null, { status })
    fireEvent.click(start)
    const alert = await screen.findByRole('alert')
    expect(alert).toHaveTextContent(status === 503 ? 'Не удалось подтвердить действие' : 'Доступ к поездке завершен')
    expect(screen.queryByText('Поездка идет')).toBeNull()
    expect(expired).toHaveBeenCalledTimes(revoke ? 1 : 0)
    expect(writes.map(w => w.body)).toEqual([{ revision: 2 }])
  } finally {
    window.removeEventListener('account-expired', expired)
    localStorage.removeItem(marker)
  }
})

it.each([200, 401])('при отказе игровой сессии на старте сверяет доступ к копии через GET /session (%i)', async status => {
  const { request, replies } = setup(ready, { '/adventure/start': new Response(null, { status: 401 }) })
  const start = await screen.findByText('Начать поездку')
  const expired = vi.fn()
  window.addEventListener('account-expired', expired)
  localStorage.setItem(marker, ownerKey(session) + '1:copy')
  try {
    if (status === 401) replies['/session'] = new Response(null, { status })
    request.mockClear()
    fireEvent.click(start)
    expect(await screen.findByRole('alert')).toHaveTextContent('Доступ к поездке завершен')
    expect(request.mock.calls.map(([url]) => url)).toEqual(['/api/v1/adventure/start', '/api/v1/session'])
    expect(expired).toHaveBeenCalledTimes(status === 401 ? 1 : 0)
  } finally {
    window.removeEventListener('account-expired', expired)
    localStorage.removeItem(marker)
  }
})

it('разрешает начать старую игру только после подтверждения поездки без расчета', async () => {
  const { writes } = setup(undefined, {
    '/adventure/itinerary?revision=2': Response.json({ code: 'action_unavailable' }, { status: 409 }),
    '/session': session,
    '/trips/trip-01': { ...trip, itinerary: undefined, gameOnly: true },
  })
  fireEvent.click(await screen.findByRole('button', { name: 'Начать игру' }))
  expect(await screen.findByText('Поездка идет')).toBeVisible()
  expect(writes.map(write => write.url)).toEqual(['/adventure/start'])
})

it.each([
  ['revision_conflict', {}],
  ['action_unavailable', { tripId: 'other' }],
  ['action_unavailable', { adventure: { ...revealed, revision: 3 } }],
  ['action_unavailable', { orderId: 'order-01' }],
] as const)('не дает начать игру без подтверждения поездки и ревизии, случай %#', async (code, change) => {
  const { writes, request } = setup(undefined, {
    '/adventure/itinerary?revision=2': Response.json({ code }, { status: 409 }),
    '/session': session,
    '/trips/trip-01': { ...trip, itinerary: undefined, gameOnly: true, ...change },
  })
  expect(await screen.findByRole('alert')).toBeVisible()
  expect(screen.queryByRole('button', { name: 'Начать игру' })).toBeNull()
  if (code === 'revision_conflict') expect(request).toHaveBeenCalledTimes(2)
  expect(writes).toHaveLength(0)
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

it('сохраняет старт по бесплатному билету после возврата за остальные услуги', () => {
  const game = order.parse(ready)
  game.payment!.status = 'refunded'
  game.refundedKopecks = game.paidKopecks
  game.balanceKopecks = 0
  expect(canStart(game)).toBe(false)
  for (const service of game.services) {
    if (service.serviceId !== game.gameServiceId) service.status = 'cancelled'
  }
  game.quote.lines.find(line => line.serviceId === game.gameServiceId)!.totalKopecks = 0
  expect(canStart(game)).toBe(true)
  game.readiness.canStart = false
  expect(canStart(game)).toBe(false)
})

it('при отзыве из другой вкладки закрывает заказ, прерывает загрузку и игнорирует поздний ответ', async () => {
  const { request } = setup(ready)
  await screen.findByText('Заказ № order-01')
  const late = Promise.withResolvers<Response>()
  request.mockImplementationOnce(() => late.promise)
  click('Обновить заказ')
  const signal = request.mock.calls.at(-1)?.[1]?.signal
  const key = 'tutu:account:binding'
  localStorage.setItem(key, '')
  act(() => { window.dispatchEvent(new StorageEvent('storage', { key, newValue: '' })) })
  expect(signal?.aborted).toBe(true)
  expect(screen.queryByText('Заказ № order-01')).toBeNull()
  await act(async () => late.resolve(Response.json(itinerary)))
  expect(screen.queryByText('Заказ № order-01')).toBeNull()
})

it('сбрасывает старую игру только после подтверждения нового подбора', async () => {
  const { writes } = setup(undefined, {
    '/adventure/itinerary?revision=2': Response.json({ code: 'action_unavailable' }, { status: 409 }),
    '/session': session,
    '/trips/trip-01': { ...trip, itinerary: undefined, gameOnly: true },
  })
  fireEvent.click(await screen.findByRole('button', { name: 'Новый подбор' }))
  expect(writes).toHaveLength(0)
  click('Отмена')
  expect(screen.getByRole('heading', { name: revealed.route.destination })).toBeVisible()
  expect(button('Начать игру')).toBeEnabled()
  expect(writes).toHaveLength(0)
  click('Новый подбор')
  click('Начать заново')
  expect(await screen.findByLabelText('Бюджет на всех, ₽')).toHaveValue('')
  expect(writes).toHaveLength(1)
  expect(writes[0]).toMatchObject({ url: '/adventure/restart', body: { revision: revealed.revision } })
  expect(writes[0]?.headers.get('X-Adventure-Generation')).toBe(generation)
})
