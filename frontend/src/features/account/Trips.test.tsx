import { BroadcastChannel } from 'node:worker_threads'
import { act, fireEvent, render, screen, waitFor, within } from '@testing-library/react'
import { afterEach, expect, it, vi } from 'vitest'
import { Dialog } from 'radix-ui'
import trip from '../../../../docs/api/fixtures/mvp/trip.json'
import order from '../../../../docs/api/fixtures/mvp/cancelled.json'
import partial from '../../../../docs/api/fixtures/mvp/partial.json'
import finished from '../../../../docs/api/fixtures/finished.json'
import { Trips } from './Trips'
import { publishDocumentAccess } from './documentRevocation'
import * as storage from '@/features/offline/storage'
import * as sync from '@/features/offline/sync'
import * as vault from '@/features/offline/vault'
import { OfflineBoundary } from '@/features/offline/OfflineBoundary'
import { permitted, project, type Order } from '@/features/offline/snapshot'
import { parseAdventure, type Journey } from '@/api/adventure'
import ready from '../../../../docs/api/fixtures/mvp/ready.json'

const owner = { accountId: 'owner', offlineBinding: 'auth' }

afterEach(() => {
  vi.restoreAllMocks()
  localStorage.removeItem(storage.marker)
})

function open(tripId?: string, period: 'current' | 'past' = 'current') {
  const navigate = vi.fn()
  const onResume = vi.fn()
  const view = render(<Trips owner={owner} {...{ tripId, period, navigate, onResume }} />)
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

it('различает поездки с одинаковыми городом и статусом по номеру заказа', async () => {
  const items = ['A', 'B'].map(id => ({
    tripId: 'trip-' + id, destination: 'Ярославль', stage: 'revealed', orderId: 'order-' + id, orderStatus: 'complete',
  }))
  vi.stubGlobal('fetch', vi.fn().mockResolvedValueOnce(Response.json({ items })))
  const { navigate } = open()
  await screen.findAllByText('Ярославль')
  fireEvent.click(screen.getByRole('button', { name: /Ярославль.*order-B/ }))
  expect(navigate).toHaveBeenCalledWith('/trips/current/trip-B')
})

it('показывает фактический итог, отмененную услугу и только подтвержденную сумму возврата', async () => {
  const pending = { ...order.refunds[0], refundId: 'r2', status: 'pending', serviceIds: ['s1'], amountKopecks: 100 }
  const request = vi.fn()
    .mockResolvedValueOnce(Response.json({ ...trip, adventure: finished }))
    .mockResolvedValueOnce(Response.json({ ...order, refunds: [...order.refunds, pending] }))
  vi.stubGlobal('fetch', request)
  open(trip.tripId, 'past')
  expect(await screen.findByText(/Возвращено 2 993,33 ₽/)).toBeVisible()
  expect(screen.getByText(/Остаток 6 006,67 ₽/)).toBeVisible()
  expect(screen.getByText('Частичный возврат')).toBeVisible()
  expect(screen.getByText(/Ожидается возврат/)).toBeVisible()
  expect(screen.getByText(/Отменено · 2 993,33 ₽/)).toBeVisible()
  expect(screen.queryByText(/case-01/)).toBeNull()
  expect(screen.getByText('Выполнено заданий 2 из 5')).toBeVisible()
  const cards = screen.getByRole('list', { name: 'Собранные открытки' })
  expect(within(cards).getAllByRole('listitem')).toHaveLength(2)
  expect(screen.queryByText('Продолжить поездку')).toBeNull()
  expect(request).toHaveBeenCalledTimes(2)
})

it('отделяет историю от сохраненного задания и не принимает ответы из кабинета', async () => {
  const request = vi.fn().mockResolvedValueOnce(Response.json({ ...trip, adventure: finished, orderId: undefined }))
  vi.stubGlobal('fetch', request)
  render(
    <Dialog.Root defaultOpen>
      <Dialog.Content aria-describedby={undefined}>
        <Dialog.Title>Мои поездки</Dialog.Title>
        <Trips owner={owner} tripId={trip.tripId} period="past" navigate={vi.fn()} onResume={vi.fn()} />
      </Dialog.Content>
    </Dialog.Root>,
  )
  const point = finished.route.points[0]!
  const trigger = await screen.findByRole('button', { name: /История и задание.*Утренний перрон/ })
  fireEvent.click(trigger)
  expect(screen.getByText(point.story)).toBeVisible()
  expect(screen.queryByText(point.task.question)).toBeNull()
  fireEvent.click(screen.getByRole('button', { name: 'К заданию' }))
  expect(screen.queryByText(point.story)).toBeNull()
  expect(screen.getByText(point.task.question)).toBeVisible()
  expect(screen.queryByRole('radio')).toBeNull()
  fireEvent.click(screen.getByRole('button', { name: 'К маршруту' }))
  expect(screen.getByRole('dialog', { name: 'Мои поездки' })).toBeVisible()
  fireEvent.click(trigger)
  fireEvent.keyDown(screen.getByRole('button', { name: 'К заданию' }), { key: 'Escape' })
  await waitFor(() => expect(trigger).toHaveFocus())
  expect(screen.getByRole('dialog', { name: 'Мои поездки' })).toBeVisible()
  expect(request).toHaveBeenCalledTimes(1)
})

it('оставляет статус платежа и историю уведомлений после полной отмены', async () => {
  const data = {
    ...order, payment: { ...order.payment, status: 'refund_pending' }, status: 'cancelled', documents: [],
    services: order.services.map(service => ({ ...service, status: 'cancelled' })),
    notifications: [{ eventId: 'refund', occurredAt: '2026-12-23T10:12:00+03:00',
      status: 'Заявка принята', action: 'Проверить возврат' }],
  }
  vi.stubGlobal('fetch', vi.fn().mockResolvedValueOnce(Response.json(trip)).mockResolvedValueOnce(Response.json(data)))
  open(trip.tripId, 'past')
  await screen.findByText(/Заказ order-01/)
  expect(screen.queryByText('Продолжить поездку')).toBeNull()
  expect(screen.getByText('Возврат в обработке')).toBeVisible()
  fireEvent.click(screen.getByText('История уведомлений'))
  const note = screen.getByText(/Заявка принята/)
  expect(note).toBeVisible()
  expect(note).toHaveTextContent('Проверить возврат')
  expect(note.querySelector('time')).toHaveAttribute('dateTime', data.notifications[0]!.occurredAt)
})

it.each([
  ['s1', 'unknown', 'Поставщик недоступен'],
  ['s4', 'invalid', 'Данные услуги не прошли проверку'],
])('предупреждает о проблеме проверки %s и показывает время и обращение', async (serviceId, verification, reason) => {
  const services = ready.services.map(s => s.serviceId === serviceId ? { ...s, verification, caseId: 'boarding-1' } : s)
  const data = { ...ready, services, documents: ready.documents.filter(doc => doc.serviceId !== serviceId),
    readiness: { ...ready.readiness, canStart: false, reasons: ['verification_failed'] } }
  vi.stubGlobal('fetch', vi.fn().mockResolvedValueOnce(Response.json(trip)).mockResolvedValueOnce(Response.json(data)))
  open(trip.tripId)
  await screen.findByText(/Заказ order-01/)
  const service = screen.getByText(new RegExp(reason)).closest('p')!
  expect(service).toHaveTextContent('Обращение к менеджеру № boarding-1')
  expect(service.querySelector('time')).toHaveAttribute('dateTime', ready.services[0]!.checkedAt)
  expect(screen.getByText(/Проверка документов не пройдена/)).toBeVisible()
})

it('показывает обращение менеджеру у ожидающей услуги вместо времени повтора', async () => {
  vi.stubGlobal('fetch', vi.fn().mockResolvedValueOnce(Response.json(trip)).mockResolvedValueOnce(Response.json(partial)))
  open(trip.tripId)
  const hotel = await screen.findByText(/В ожидании · 2 993,33 ₽/)
  expect(hotel).toHaveTextContent('Обращение к менеджеру № case-01')
  expect(screen.queryByText(/Следующая попытка/)).toBeNull()
})

it('показывает время следующей попытки для ожидающей услуги до обращения к менеджеру', async () => {
  const services = partial.services.map(service => service.serviceId === 's4'
    ? { ...service, retries: 0, caseId: undefined, nextRetryAt: '2026-12-23T10:13:01+03:00' }
    : service)
  vi.stubGlobal('fetch', vi.fn().mockResolvedValueOnce(Response.json(trip))
    .mockResolvedValueOnce(Response.json({ ...partial, services })))
  open(trip.tripId)
  const hotel = await screen.findByText(/В ожидании · 2 993,33 ₽/)
  expect(hotel).toHaveTextContent('Следующая попытка 2026-12-23 10:13:01+03:00')
  expect(screen.queryByText(/Обращение к менеджеру/)).toBeNull()
})

it('предупреждает о раскрытии только у оригиналов с ранним доступом по идентификатору услуги', async () => {
  const services = partial.services.map(service => {
    if (service.serviceId === 's2') return { ...service, access: 'boarding' }
    if (service.serviceId === 's3') return { ...service, access: 'immediate' }
    return service
  }).reverse()
  const request = vi.fn().mockResolvedValueOnce(Response.json(trip))
    .mockResolvedValueOnce(Response.json({ ...partial, services }))
  vi.stubGlobal('fetch', request)
  open(trip.tripId)
  const warning = 'Оригинал может раскрыть направление поездки.'
  const buttons = await screen.findAllByRole('button', { name: /Открыть оригинал/ })
  expect(buttons[0]).toHaveAccessibleDescription(warning)
  expect(buttons[1]).not.toHaveAccessibleDescription()
  expect(buttons[2]).toHaveAccessibleDescription(warning)
  expect(screen.getAllByText(warning)).toHaveLength(2)
  expect(request).toHaveBeenCalledTimes(2)
})

it('не предупреждает о раскрытии, когда маршрут исключает такой риск', async () => {
  const itinerary = { ...trip.itinerary, earlyDisclosure: false }
  vi.stubGlobal('fetch', vi.fn().mockResolvedValueOnce(Response.json({ ...trip, itinerary }))
    .mockResolvedValueOnce(Response.json(partial)))
  open(trip.tripId)
  expect(await screen.findAllByRole('button', { name: /Открыть оригинал/ })).toHaveLength(3)
  expect(screen.queryByText(/раскрыть направление/)).toBeNull()
})

it.each(['application/pdf', 'text/plain; charset=utf-8'])('открывает оригинал %s и отзывает адрес при закрытии поездки', async type => {
  const revoke = vi.fn()
  vi.stubGlobal('URL', class extends URL {
    static createObjectURL = vi.fn(() => 'blob:demo')
    static revokeObjectURL = revoke
  })
  const request = vi.fn()
    .mockResolvedValueOnce(Response.json(trip))
    .mockResolvedValueOnce(Response.json(order))
    .mockResolvedValueOnce(new Response('Документ', { headers: { 'Content-Type': type } }))
  vi.stubGlobal('fetch', request)
  const { unmount, onResume } = open(trip.tripId)
  const resume = await screen.findByText('Продолжить поездку')
  expect(screen.queryByText('История и задание')).toBeNull()
  expect(request).toHaveBeenCalledTimes(2)
  fireEvent.click(screen.getByText(/Открыть оригинал .* Пассажир 1/))
  if (type === 'application/pdf') {
    expect(await screen.findByLabelText('Оригинал документа')).toHaveAttribute('data', 'blob:demo')
  } else {
    const link = await screen.findByRole('link', { name: 'Скачать оригинал' })
    expect(link).toHaveAttribute('download', 'document.txt')
    expect(link).toHaveAttribute('href', 'blob:demo')
  }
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

it('сохраняет маршрут и продолжение старой игры без расчета и заказа', async () => {
  const request = vi.fn().mockResolvedValueOnce(Response.json({
    ...trip, itinerary: undefined, orderId: undefined, gameOnly: true,
  }))
  vi.stubGlobal('fetch', request)
  const { onResume } = open(trip.tripId)
  fireEvent.click(await screen.findByText('Продолжить поездку'))
  expect(onResume).toHaveBeenCalledWith(trip.tripId)
  expect(screen.getByText(/Для оформления нужен новый подбор/)).toBeVisible()
  expect(screen.getByRole('list', { name: 'Маршрут' }).children).toHaveLength(5)
  expect(request).toHaveBeenCalledTimes(1)
})

it.each([
  { itinerary: undefined, orderId: undefined },
  { gameOnly: true, orderId: undefined },
  { gameOnly: true, itinerary: undefined },
])('отклоняет несогласованный снимок поездки без чтения заказа, случай %#', async fields => {
  const request = vi.fn().mockResolvedValueOnce(Response.json({ ...trip, ...fields }))
  vi.stubGlobal('fetch', request)
  open(trip.tripId)
  expect(await screen.findByRole('alert')).toBeVisible()
  expect(screen.queryByText('Продолжить поездку')).toBeNull()
  expect(request).toHaveBeenCalledTimes(1)
})

it('отклоняет снимок с заданием будущей точки до запроса заказа', async () => {
  const adventure = { ...trip.adventure, route: finished.route }
  const request = vi.fn().mockResolvedValueOnce(Response.json({ ...trip, adventure }))
  vi.stubGlobal('fetch', request)
  open(trip.tripId)
  expect(await screen.findByRole('alert')).toBeVisible()
  expect(screen.queryByText('История и задание')).toBeNull()
  expect(request).toHaveBeenCalledTimes(1)
})

it('показывает события оплаты, возврата и использования билета в истории заказа по-русски', async () => {
  const codes = ['payment_confirmed', 'payment_failed', 'refund_refund_pending', 'refund_confirmed',
    'support_payment_unconfirmed', 'support_refund_unconfirmed', 'cancellation_reservation_changed']
  const occurredAt = '2026-12-23T10:12:00+03:00'
  const history = [...codes.map(status => ({ status, occurredAt })),
    { status: 'partially_used', serviceId: 's1', occurredAt }]
  vi.stubGlobal('fetch', vi.fn().mockResolvedValueOnce(Response.json(trip))
    .mockResolvedValueOnce(Response.json({ ...order, history })))
  open(trip.tripId)
  const summary = await screen.findByText('История заказа')
  fireEvent.click(summary)
  const details = summary.closest('details')!
  for (const label of ['Оплата подтверждена', 'Оплата отклонена', 'Возврат в обработке', 'Возврат подтвержден',
    'Поддержка проверяет оплату', 'Поддержка проверяет возврат', 'Оформление отменено', 'Билет использован частично']) {
    expect(details).toHaveTextContent(label)
  }
  for (const code of codes) expect(details).not.toHaveTextContent(code)
})

function viewOriginal(deferred?: Promise<Response>) {
  const revoke = vi.fn()
  const create = vi.fn(() => 'blob:demo')
  vi.stubGlobal('URL', class extends URL {
    static createObjectURL = create
    static revokeObjectURL = revoke
  })
  const request = vi.fn().mockResolvedValueOnce(Response.json(trip)).mockResolvedValueOnce(Response.json(ready))
    .mockReturnValueOnce(deferred ?? Promise.resolve(new Response('Документ', { headers: { 'Content-Type': 'text/plain' } })))
  vi.stubGlobal('fetch', request)
  open(trip.tripId)
  return { create, revoke, request }
}

it.each(['403', 'отсутствие в заказе'])('закрывает открытый оригинал без офлайн-копии при отзыве в другой вкладке - %s', async mode => {
  vi.stubGlobal('BroadcastChannel', BroadcastChannel)
  const { revoke } = viewOriginal()
  fireEvent.click(await screen.findByText('Открыть оригинал · Квитанция · Пассажир 1'))
  await screen.findByText('Скачать оригинал')
  const data = ready as Order
  await act(async () => {
    if (mode === '403') await sync.revokeUnavailableFiles(owner, data, { denied: data.documents[0]! })
    else await sync.revokeUnavailableFiles(owner, { ...data, documents: data.documents.slice(1) }, { revision: null })
  })
  await waitFor(() => expect(revoke).toHaveBeenCalledWith('blob:demo'))
  expect(screen.queryByText('Скачать оригинал')).toBeNull()
  expect(screen.getByText(/Документ недоступен/)).toBeVisible()
})

it('закрывает оригинал по событию соседней вкладки при отсутствии BroadcastChannel', async () => {
  vi.stubGlobal('BroadcastChannel', undefined)
  const store = vi.spyOn(Storage.prototype, 'setItem')
  const data = ready as Order
  publishDocumentAccess(owner, data, { denied: data.documents[0]! })
  const [key, newValue] = store.mock.calls[0]!
  expect(localStorage.getItem(key)).toBeNull()
  const { revoke } = viewOriginal()
  fireEvent.click(await screen.findByText('Открыть оригинал · Квитанция · Пассажир 1'))
  await screen.findByText('Скачать оригинал')
  await act(async () => { window.dispatchEvent(new StorageEvent('storage', { key, newValue })) })
  expect(revoke).toHaveBeenCalledWith('blob:demo')
  expect(screen.queryByText('Скачать оригинал')).toBeNull()
})

it('закрывает просмотр при отказе канала связи и недоступности хранилища', async () => {
  vi.stubGlobal('BroadcastChannel', class {
    postMessage() { throw new Error('Канал недоступен') }
    close() {}
  })
  vi.spyOn(Storage.prototype, 'setItem').mockImplementation(() => { throw new Error('Хранилище недоступно') })
  const { revoke } = viewOriginal()
  fireEvent.click(await screen.findByText('Открыть оригинал · Квитанция · Пассажир 1'))
  await screen.findByText('Скачать оригинал')
  const data = ready as Order
  await act(async () => {
    await sync.revokeUnavailableFiles(owner, data, { denied: data.documents[0]! })
  })
  expect(revoke).toHaveBeenCalledWith('blob:demo')
})

it('не показывает запоздалый ответ на открытие после отзыва конкретной версии', async () => {
  vi.stubGlobal('BroadcastChannel', undefined)
  const pending = Promise.withResolvers<Response>()
  const { create, request } = viewOriginal(pending.promise)
  fireEvent.click(await screen.findByText('Открыть оригинал · Квитанция · Пассажир 1'))
  const signal = request.mock.calls[2]![1].signal as AbortSignal
  const data = ready as Order
  const denied = data.documents[0]!
  await act(async () => {
    await sync.revokeUnavailableFiles({ ...owner, offlineBinding: 'other' }, data, { denied })
    await sync.revokeUnavailableFiles({ ...owner, accountId: 'other' }, data, { denied })
    await sync.revokeUnavailableFiles(owner, { ...data, tripId: 'other' }, { denied })
    await sync.revokeUnavailableFiles(owner, { ...data, orderId: 'other' }, { denied })
    await sync.revokeUnavailableFiles(owner, data, { denied: { ...denied, version: 2 } })
    await sync.revokeUnavailableFiles(owner, data, { denied: data.documents[1]! })
    await sync.revokeUnavailableFiles(owner, data, { revision: null })
  })
  expect(signal.aborted).toBe(false)
  await act(async () => {
    await sync.revokeUnavailableFiles(owner, data, { denied })
    pending.resolve(new Response('Документ', { headers: { 'Content-Type': 'application/pdf' } }))
  })
  expect(signal.aborted).toBe(true)
  expect(create).not.toHaveBeenCalled()
  expect(screen.queryByLabelText('Оригинал документа')).toBeNull()
})

function savedOrder() {
  const documents = permitted(ready as Order)
  const copy: storage.Copy = {
    owner: { ...owner, until: Date.now() + 60_000 }, savedAt: Date.now(),
    trip: project({ ...trip, adventure: parseAdventure(trip.adventure) as Journey }, ready as Order),
    files: documents.map(doc => ({ doc, salt: new Uint8Array(), iv: new Uint8Array(), data: new ArrayBuffer(0) })),
  }
  localStorage.setItem(storage.marker, storage.binding(copy.owner) + ':1')
  vi.spyOn(storage, 'readCopy').mockResolvedValue(copy)
  const write = vi.spyOn(storage, 'writeCopy').mockImplementation(async next => {
    vi.mocked(storage.readCopy).mockResolvedValue(next)
    localStorage.setItem(storage.marker, storage.binding(next.owner) + ':2')
  })
  const request = vi.fn().mockResolvedValueOnce(Response.json(trip))
  vi.stubGlobal('fetch', request)
  return { copy, write, request }
}

it('до показа заказа удаляет из копии отозванную версию и сохраняет остальные документы', async () => {
  const { copy, write, request } = savedOrder()
  request.mockResolvedValueOnce(Response.json({ ...ready, documents: ready.documents.slice(1) }))
  open(trip.tripId)
  await screen.findByText(/Заказ order-01/)
  expect(write).toHaveBeenCalledExactlyOnceWith({ ...copy, files: copy.files.slice(1) })
})

it.each([403, 503])('сверяет копию при ответе %i на запрос оригинала', async status => {
  const { copy, write, request } = savedOrder()
  request.mockResolvedValueOnce(Response.json(ready)).mockResolvedValueOnce(new Response(null, { status }))
  open(trip.tripId)
  fireEvent.click(await screen.findByText('Открыть оригинал · Квитанция · Пассажир 1'))
  await screen.findByText(/Документ недоступен/)
  if (status === 403) expect(write).toHaveBeenCalledExactlyOnceWith({ ...copy, files: copy.files.slice(1) })
  else expect(write).not.toHaveBeenCalled()
})

it.each(['accountId', 'offlineBinding', 'tripId', 'orderId', 'version'] as const)('при отказе в доступе сохраняет копию с другим %s', async field => {
  const { copy, write, request } = savedOrder()
  request.mockResolvedValueOnce(Response.json(ready)).mockImplementationOnce(async () => {
    if (field === 'version') copy.files[0]!.doc.version++
    else if (field === 'tripId') copy.trip.tripId = 'other'
    else if (field === 'orderId') copy.trip.order!.orderId = 'other'
    else copy.owner[field] = 'other'
    return new Response(null, { status: 403 })
  })
  open(trip.tripId)
  fireEvent.click(await screen.findByText('Открыть оригинал · Квитанция · Пассажир 1'))
  await screen.findByText(/Документ недоступен/)
  expect(write).not.toHaveBeenCalled()
})

it('при смене версии копии блокирует файлы до повторного чтения заказа и возвращает подтвержденные версии', async () => {
  const { copy, write, request } = savedOrder()
  request.mockImplementationOnce(async () => {
    localStorage.setItem(storage.marker, storage.ownerKey(owner) + '2:new')
    return Response.json({ ...ready, documents: [] })
  }).mockResolvedValueOnce(Response.json(ready))
  open(trip.tripId)
  await screen.findByText(/Заказ order-01/)
  expect(request.mock.calls.map(([url]) => url)).toEqual([
    '/api/v1/trips/trip-01', '/api/v1/orders/order-01', '/api/v1/orders/order-01',
  ])
  expect(write).toHaveBeenCalledTimes(2)
  expect(write).toHaveBeenNthCalledWith(1, { ...copy, files: [], held: copy.files })
  expect(write).toHaveBeenNthCalledWith(2, { ...copy, held: undefined })
  expect(await storage.readCopy()).toEqual(copy)
})

it('сохраняет разблокировку при обновлении профиля и закрывает документ при отзыве в той же вкладке', async () => {
  const { copy, request } = savedOrder()
  vi.spyOn(sync, 'synchronize').mockResolvedValue({ copy })
  const unlock = Promise.withResolvers<ArrayBuffer>()
  vi.spyOn(vault, 'unlock').mockReturnValue(unlock.promise)
  const view = render(<OfflineBoundary offline><span /></OfflineBoundary>)
  const buttons = await screen.findAllByText('Разблокировать')
  fireEvent.submit(buttons[0]!.closest('form')!)
  view.rerender(<OfflineBoundary offline><span /></OfflineBoundary>)
  await act(async () => { unlock.resolve(new TextEncoder().encode('\0Сохраненный билет').buffer) })
  expect(screen.getByText('Сохраненный билет')).toBeVisible()
  request.mockResolvedValueOnce(Response.json({ ...ready, documents: ready.documents.slice(1) }))
  open(trip.tripId)
  await screen.findByText(/Заказ order-01/)
  expect(await screen.findAllByText('Разблокировать')).toHaveLength(3)
  expect(screen.queryByText('Сохраненный билет')).toBeNull()
})

it('после отзыва в игре не удаляет оставшиеся файлы при возврате во вкладку', async () => {
  const { copy, request, write } = savedOrder()
  vi.spyOn(sync, 'synchronize').mockResolvedValue({ copy })
  const clear = vi.spyOn(storage, 'clearCopy').mockResolvedValue()
  await act(async () => { render(<OfflineBoundary offline={false}><span /></OfflineBoundary>) })
  request.mockResolvedValueOnce(Response.json({ ...ready, documents: ready.documents.slice(1) }))
  open(trip.tripId)
  await screen.findByText(/Заказ order-01/)
  await act(async () => { document.dispatchEvent(new Event('visibilitychange')) })
  expect(write).toHaveBeenCalledOnce()
  expect(clear).not.toHaveBeenCalled()
})

it.each([403, 503])('при сохранении в копию учитывает отказ поставщика по версии - HTTP %i', async status => {
  vi.stubGlobal('BroadcastChannel', undefined)
  const { copy } = savedOrder()
  const doc = copy.files[0]!.doc
  copy.files = copy.files.slice(1)
  const { revoke, request } = viewOriginal()
  fireEvent.click(await screen.findByText('Открыть оригинал · Квитанция · Пассажир 1'))
  await screen.findByText('Скачать оригинал')
  const until = new Date(copy.owner.until).toISOString()
  request.mockResolvedValueOnce(Response.json({ ...owner, role: 'user', expiresAt: until, idleExpiresAt: until }))
    .mockResolvedValueOnce(Response.json(trip))
    .mockResolvedValueOnce(Response.json(ready))
    .mockResolvedValueOnce(new Response(null, { status }))
  await act(async () => {
    await sync.synchronize(new AbortController().signal, { session: copy.owner, add: { doc, password: 'local-only-demo' } })
  })
  expect(request.mock.calls.at(-1)![0]).toContain('/documents/d1/versions/1')
  if (status === 403) {
    expect(revoke).toHaveBeenCalledWith('blob:demo')
    expect(screen.queryByText('Скачать оригинал')).toBeNull()
  } else expect(screen.getByText('Скачать оригинал')).toBeVisible()
})
