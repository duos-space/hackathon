import { act, fireEvent, render, screen, waitFor } from '@testing-library/react'
import { afterEach, expect, it, vi } from 'vitest'
import { App } from '@/App'
import example from '../../../../docs/api/fixtures/mvp/session.json'
import cases from '../../../../docs/api/fixtures/mvp/cases.json'
import partial from '../../../../docs/api/fixtures/mvp/partial.json'
import ready from '../../../../docs/api/fixtures/mvp/ready.json'
import cancelled from '../../../../docs/api/fixtures/mvp/cancelled.json'

afterEach(() => history.replaceState({}, '', '/'))

const session = {
  ...example, expiresAt: new Date(Date.now() + 600000).toISOString(),
  idleExpiresAt: new Date(Date.now() + 300000).toISOString(),
}
const ticket = cases.items[0]!
const button = (name: string) => screen.getByRole('button', { name })
const close = 'Закрыть обращение'
const issue = 'Оформить вручную'

it('перечитывает заказ после обрыва, обновляет доставку по eventId и не показывает попытки и реквизиты', async () => {
  const first = partial.notifications[0]!
  const urgent = { ...first, eventId: 'new', occurredAt: '2026-12-23T12:00:00+03:00', status: 'Изменение рейса', urgent: true,
    action: 'Проверить расписание', deadline: ticket.deadline }
  const order: { orderId: string; notifications: unknown[] } = { ...partial, notifications: [first] }
  const request = vi.fn(async (path: string) => Response.json(path.endsWith('/session') ? session : order))
  vi.stubGlobal('fetch', request)
  history.replaceState({}, '', '/?notifications=order-01')
  render(<App />)
  expect(await screen.findByText(first.status)).toBeVisible()
  act(() => window.dispatchEvent(new Event('offline')))
  expect(screen.queryByText(first.status)).toBeNull()
  order.notifications = [first, urgent, { ...urgent, deliveries: [{ channel: 'sms', status: 'failed' }] }]
  act(() => window.dispatchEvent(new Event('online')))
  expect(await screen.findByText('SMS · не доставлено')).toBeVisible()
  expect(screen.getAllByText(urgent.status)).toHaveLength(1)
  expect(screen.getByText('Срочно')).toBeVisible()
  expect(screen.getByText(urgent.action)).toBeVisible()
  expect(screen.getAllByRole('listitem')[0]).toHaveTextContent(urgent.status)
  expect(screen.getAllByRole('listitem')).toHaveLength(2)
  expect(screen.queryByText(/Бронь не оформлена|Демо-отель|Паспорт|Повтор/)).toBeNull()
  expect(request.mock.calls.map(([path]) => path)).toEqual([
    '/api/v1/session', '/api/v1/orders/order-01', '/api/v1/session', '/api/v1/orders/order-01',
  ])
})

function staff(permissions = ['view', 'edit', 'issue'], role = 'manager') {
  const data = {
    order: partial as unknown, page: cases as unknown, session: { ...session, role, permissions },
    action: vi.fn<(command: unknown) => Promise<Response>>().mockImplementation(async () => Response.json(ticket)),
  }
  let socket: WebSocket
  vi.stubGlobal('WebSocket', class {
    constructor() { socket = this as unknown as WebSocket }
    close() {}
  })
  const request = vi.fn(async (path: string, init: RequestInit) => {
    if (path.endsWith('/session') || path.endsWith('/activity')) return Response.json(data.session)
    if (path === '/api/v1/staff/cases') return Response.json(data.page)
    if (path === '/api/v1/staff/cases?cursor=page%2B2') return Response.json(cases)
    if (path === '/api/v1/orders/order-01') return Response.json(data.order)
    if (path === '/api/v1/staff/cases/case-01/actions') {
      expect(init.method).toBe('POST')
      expect(new Headers(init.headers).get('Idempotency-Key')).toBeTruthy()
      return data.action(JSON.parse(String(init.body)))
    }
    throw new Error('Непредусмотренный запрос')
  })
  vi.stubGlobal('fetch', request)
  history.replaceState({}, '', '/?support=case-01')
  render(<App />)
  expect(request).not.toHaveBeenCalled()
  function frame(type: string, accountId = session.accountId) {
    act(() => socket.onmessage!(new MessageEvent('message', {
      data: JSON.stringify({ type, accountId, offlineBinding: session.offlineBinding }),
    })))
  }
  return { data, frame, request }
}

it('ищет обращение на следующей странице и оформляет услугу один раз до закрытия', async () => {
  const { data, frame, request } = staff()
  data.page = { items: [], nextCursor: 'page+2' }
  data.action.mockImplementation(async command => {
    data.order = ready
    return Response.json((command as { action: string }).action === 'close' ? { ...ticket, status: 'closed' } : ticket)
  })
  frame('active')
  expect(await screen.findByText('Демо-отель')).toBeVisible()
  expect(screen.getAllByText('Бронь не оформлена')).toHaveLength(6)
  expect(button(close)).toBeDisabled()
  const submit = button(issue)
  fireEvent.click(submit)
  fireEvent.click(submit)
  expect(await screen.findByText('Услуга проверена')).toBeVisible()
  expect(data.action.mock.calls).toEqual([[{ action: 'issue' }]])
  expect(screen.queryByText(issue)).toBeNull()
  expect(button(close)).toBeEnabled()
  fireEvent.click(button(close))
  expect(await screen.findByText(/Закрыто ·/)).toBeVisible()
  expect(screen.queryByText(close)).toBeNull()
  const writes = request.mock.calls.filter(([path]) => path.endsWith('/actions'))
  expect(new Set(writes.map(([, init]) => new Headers(init.headers).get('Idempotency-Key'))).size).toBe(2)
})

it.each(['конфликт', 'обрыв'])('перечитывает очередь и заказ без повтора команды после сбоя (%s)', async reason => {
  const { data, frame, request } = staff()
  data.action.mockImplementation(async () => {
    data.order = ready
    if (reason === 'обрыв') throw new TypeError()
    return new Response(null, { status: 409 })
  })
  frame('active')
  fireEvent.click(await screen.findByText(issue))
  expect(await screen.findByText('Услуга проверена')).toBeVisible()
  expect(screen.queryByText(issue)).toBeNull()
  expect(data.action).toHaveBeenCalledTimes(1)
  expect(request.mock.calls.slice(-2).map(([path]) => path)).toEqual(['/api/v1/staff/cases', '/api/v1/orders/order-01'])
})

it('оставляет только чтение с view и прекращает показ при отзыве', async () => {
  const { frame, data } = staff(['view'])
  frame('active')
  expect(await screen.findByText('Демо-отель')).toBeVisible()
  expect(screen.queryByText(issue)).toBeNull()
  expect(screen.queryByText('Оформить замену')).toBeNull()
  expect(screen.queryByText(close)).toBeNull()
  frame('revoked')
  expect(screen.queryByText('Демо-отель')).toBeNull()
  expect(data.action).not.toHaveBeenCalled()
})

it('не отправляет действие при изменении прав в открытой вкладке', async () => {
  const { frame, data } = staff()
  frame('active')
  const submit = await screen.findByText(issue)
  data.session.permissions = ['view']
  fireEvent.click(submit)
  expect(await screen.findByText(/Не удалось подтвердить доступ/)).toBeVisible()
  expect(data.action).not.toHaveBeenCalled()
  expect(screen.queryByText('Демо-отель')).toBeNull()
})

it('игнорирует ответ действия после отзыва и не читает заказ повторно', async () => {
  const { frame, data, request } = staff()
  const deferred = Promise.withResolvers<Response>()
  data.action.mockReturnValue(deferred.promise)
  frame('active')
  fireEvent.click(await screen.findByText('Тестовый звонок'))
  await waitFor(() => expect(data.action).toHaveBeenCalledWith({ action: 'call' }))
  frame('revoked')
  await act(async () => deferred.resolve(Response.json(ticket)))
  expect(request.mock.calls.filter(([path]) => path.includes('/orders/'))).toHaveLength(1)
  expect(screen.queryByText('Демо-отель')).toBeNull()
})

it.each([401, 403])('скрывает данные после HTTP %i', async status => {
  const { frame, data } = staff()
  data.action.mockResolvedValue(new Response(null, { status }))
  frame('active')
  fireEvent.click(await screen.findByText('Уточнить сведения'))
  expect(await screen.findByText(/Не удалось подтвердить доступ/)).toBeVisible()
  expect(screen.queryByText('Демо-отель')).toBeNull()
})

it('у супервайзера доступна только действующая согласованная замена', async () => {
  const { frame, data } = staff([], 'supervisor')
  const option = ticket.replacements[0]!
  data.page = { items: [{ ...ticket, replacements: [
    { ...option, validUntil: new Date(Date.now() + 60000).toISOString() },
    { ...option, validUntil: new Date(Date.now()).toISOString(), replacementId: 'expired' },
  ] }] }
  frame('active')
  expect(await screen.findByText('Срок замены истек')).toBeDisabled()
  fireEvent.click(button('Оформить замену'))
  await waitFor(() => expect(data.action).toHaveBeenCalledWith({ action: 'replace', replacementId: option.replacementId }))
})

it.each([
  ['pending', 's4', false], ['confirmed', 's3', false], ['confirmed', 's4', true],
] as const)('проверяет результат возврата %s для %s', async (status, id, enabled) => {
  const { frame, data } = staff(['view', 'edit', 'refund'])
  data.order = { ...cancelled, refunds: [{ status, serviceIds: [id] }] }
  frame('active')
  const submit = await screen.findByText(close)
  expect(submit).toHaveProperty('disabled', !enabled)
  if (status === 'pending') expect(screen.queryByText('Оформить возврат')).toBeNull()
})

it.each([
  ['cancel', 'Отменить услугу'], ['refund', 'Оформить возврат'], ['reissue', 'Переоформить'],
] as const)('отправляет разрешенную команду %s только по выбору сотрудника', async (action, label) => {
  const { frame, data } = staff(['view', action])
  frame('active')
  fireEvent.click(await screen.findByText(label))
  if (action !== 'reissue') {
    expect(data.action).not.toHaveBeenCalled()
    fireEvent.click(button('Подтвердить'))
  }
  await waitFor(() => expect(data.action).toHaveBeenCalledWith({ action }))
})

it.each([
  ['used', 'unknown', false], ['booked', 'valid', true], ['cancelling', 'unknown', false],
] as const)('проверяет отмену по состоянию услуги %s независимо от проверки документа', async (status, verification, allowed) => {
  const { frame, data } = staff(['view', 'cancel', 'refund'])
  data.order = { ...partial, services: partial.services.map(s => s.serviceId === 's4' ? { ...s, status, verification } : s) }
  frame('active')
  await screen.findByText('Демо-отель')
  expect(!!screen.queryByText('Отменить услугу')).toBe(allowed)
  expect(screen.queryByText('Оформить возврат')).toBeNull()
})

it('блокирует отмену билета с уже использованным сегментом', async () => {
  const { frame, data } = staff(['view', 'cancel'])
  const details = { carrier: 'Тестовый перевозчик', segments: [{ status: 'used' }, { status: 'issued' }] }
  data.order = { ...partial, services: partial.services.map(s => s.serviceId === 's4' ? { ...s, status: 'issued', details } : s) }
  frame('active')
  await screen.findByText(details.carrier)
  expect(screen.queryByText('Отменить услугу')).toBeNull()
})

it.each([0, 1])('сверяет итог отмененной услуги по ее ID при сумме %i коп.', async totalKopecks => {
  const { frame, data } = staff(['view', 'edit', 'refund'])
  const lines = cancelled.quote.lines.map(line => line.serviceId === 's4' ? { ...line, totalKopecks } : line).reverse()
  data.order = { ...cancelled, quote: { ...cancelled.quote, lines }, refunds: [] }
  frame('active')
  await screen.findByText('Демо-отель')
  expect(button(close)).toHaveProperty('disabled', totalKopecks > 0)
  expect(!!screen.queryByText('Оформить возврат')).toBe(totalKopecks > 0)
  if (!totalKopecks) {
    fireEvent.click(button(close))
    await waitFor(() => expect(data.action).toHaveBeenCalledWith({ action: 'close' }))
  }
})

it.each(['Обновить', issue])('сбрасывает подтверждение возврата при выборе «%s» и обновлении карточки', async label => {
  const { frame, data } = staff(['view', 'issue', 'refund'])
  data.action.mockResolvedValue(new Response(null, { status: 409 }))
  frame('active')
  fireEvent.click(await screen.findByText('Оформить возврат'))
  expect(button('Подтвердить')).toBeEnabled()
  data.order = { ...cancelled, refunds: [] }
  fireEvent.click(button(label))
  await screen.findByText('Отменено')
  expect(screen.queryByText('Подтвердить')).toBeNull()
  expect(data.action.mock.calls).toEqual(label === issue ? [[{ action: 'issue' }]] : [])
  fireEvent.click(button('Оформить возврат'))
  expect(button('Подтвердить')).toBeEnabled()
})

it('при 422 сохраняет выбор, показывает ошибки полей и не перечитывает заказ', async () => {
  const { frame, data, request } = staff(['view', 'cancel', 'refund'])
  data.action.mockResolvedValue(Response.json({
    code: 'validation_error', message: 'Проверьте данные',
    fields: { action: 'Уточните основание', serviceId: 'Проверьте услугу' },
  }, { status: 422 }))
  frame('active')
  fireEvent.click(await screen.findByText('Оформить возврат'))
  fireEvent.click(button('Подтвердить'))
  const errors = await screen.findByRole('alert')
  expect(errors).toHaveTextContent('Уточните основание')
  expect(errors).toHaveTextContent('Проверьте услугу')
  expect(button('Подтвердить')).toBeEnabled()
  expect(request.mock.calls.filter(([path]) => path.includes('/orders/'))).toHaveLength(1)
  fireEvent.click(button('Отменить услугу'))
  expect(screen.queryByRole('alert')).toBeNull()
  expect(data.action.mock.calls).toEqual([[{ action: 'refund' }]])
})

it('после 422 показывает выбранную замену и сбрасывает ошибку при обновлении', async () => {
  const { frame, data } = staff(['view', 'reissue'])
  const option = { ...ticket.replacements[0]!, validUntil: new Date(Date.now() + 60000).toISOString() }
  data.page = { items: [{ ...ticket, replacements: [option] }] }
  data.action.mockResolvedValue(Response.json({
    code: 'validation_error', message: 'Ошибка выбора', fields: { replacementId: 'Уточните вариант замены' },
  }, { status: 422 }))
  frame('active')
  fireEvent.click(await screen.findByText('Оформить замену'))
  const errors = await screen.findByRole('alert')
  expect(errors).toHaveTextContent(option.description)
  expect(errors).toHaveTextContent('Уточните вариант замены')
  fireEvent.click(button('Обновить'))
  await waitFor(() => expect(button('Обновить')).toBeEnabled())
  expect(screen.queryByRole('alert')).toBeNull()
  expect(data.action).toHaveBeenCalledTimes(1)
})

it('скрывает историю в видимом окне и прерывает чтение при смене аккаунта в другом окне', async () => {
  const channels = new Set<BroadcastChannel>()
  vi.stubGlobal('BroadcastChannel', class {
    constructor(name: string) {
      if (name === 'tutu:account') channels.add(this as unknown as BroadcastChannel)
    }
    close() { channels.delete(this as unknown as BroadcastChannel) }
  })
  const late = Promise.withResolvers<Response>()
  const request = vi.fn<(path: string, init: RequestInit) => Promise<Response>>()
    .mockResolvedValueOnce(Response.json(session)).mockResolvedValueOnce(Response.json(partial))
    .mockResolvedValueOnce(Response.json(session)).mockReturnValue(late.promise)
  vi.stubGlobal('fetch', request)
  history.replaceState({}, '', '/?notifications=order-01')
  render(<App />)
  await screen.findByText('Оплачено')
  fireEvent.click(button('Обновить'))
  await waitFor(() => expect(request).toHaveBeenCalledTimes(4))
  act(() => {
    for (const channel of channels) channel.onmessage?.(new MessageEvent('message', { data: 'changed' }))
  })
  expect(screen.queryByText('Оплачено')).toBeNull()
  expect(request.mock.calls[3]?.[1].signal?.aborted).toBe(true)
  await act(async () => late.resolve(Response.json(ready)))
  expect(screen.queryByText('Оплачено')).toBeNull()
})

it('не читает очередь при несовпадении аккаунта в канале и сессии', async () => {
  const { frame, request } = staff()
  frame('active', 'other')
  expect(await screen.findByText(/Не удалось подтвердить доступ/)).toBeVisible()
  expect(request).toHaveBeenCalledTimes(1)
})

it('закрывает карточку через 10 секунд без подтверждения канала', async () => {
  vi.useFakeTimers()
  const { frame } = staff()
  frame('active')
  await act(async () => vi.advanceTimersByTimeAsync(9999))
  expect(screen.getByText('Демо-отель')).toBeVisible()
  await act(async () => vi.advanceTimersByTimeAsync(1))
  expect(screen.queryByText('Демо-отель')).toBeNull()
  expect(screen.getByText(/Не удалось подтвердить доступ/)).toBeVisible()
})
