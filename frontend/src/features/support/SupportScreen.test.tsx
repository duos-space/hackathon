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
const ticket = { ...cases.items[0]!, deadline: new Date(Date.now() + 600000).toISOString() }
const activePage = { items: [ticket] }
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

function staff(permissions = ['view', 'edit', 'issue'], role = 'manager', id = 'case-01') {
  const data = {
    order: partial as unknown, page: activePage as unknown, afterOrder: undefined as unknown, session: { ...session, role, permissions },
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
    if (path === '/api/v1/staff/cases?cursor=page%2B2') return Response.json(activePage)
    if (path === '/api/v1/orders/order-01') {
      if (data.afterOrder) data.page = data.afterOrder
      return Response.json(data.order)
    }
    if (path === '/api/v1/staff/cases/case-01/actions' || path === '/api/v1/staff/cases/refund-01/actions') {
      expect(init.method).toBe('POST')
      expect(new Headers(init.headers).get('Idempotency-Key')).toBeTruthy()
      return data.action(JSON.parse(String(init.body)))
    }
    throw new Error('Непредусмотренный запрос')
  })
  vi.stubGlobal('fetch', request)
  history.replaceState({}, '', '/?support=' + id)
  render(<App />)
  expect(request).not.toHaveBeenCalled()
  function frame(type: string, accountId = session.accountId, offlineBinding = session.offlineBinding) {
    act(() => socket.onmessage!(new MessageEvent('message', {
      data: JSON.stringify({ type, accountId, offlineBinding }),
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
  data.page = { items: [{ ...ticket, deadline: new Date(Date.now() + 60000).toISOString() }] }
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

const refundCase = {
  caseId: 'refund-01', orderId: 'order-01', status: 'open', attempts: [], replacements: [],
  refund: { refundId: 'r1', paymentId: 'p1', serviceIds: ['s4'], amountKopecks: 299333, status: 'failed' },
}
const paymentCase = {
  caseId: 'payment-01', orderId: 'order-01', status: 'open', attempts: [], replacements: [],
  payment: { paymentId: 'p2', reason: 'unknown_operation' },
}
const retry = 'Повторить сверку возврата'

it.each([true, false])('находит выписку среди финансовых обращений или за ними (одна страница %s)', async mixed => {
  const { frame, data, request } = staff()
  data.page = { items: mixed ? [refundCase, ticket, paymentCase] : [paymentCase, refundCase], nextCursor: 'page+2' }
  frame('active')
  expect(await screen.findByText('Демо-отель')).toBeVisible()
  expect(request.mock.calls.some(([path]) => path.includes('cursor=page%2B2'))).toBe(!mixed)
})

it('открывает платеж только для чтения из смешанной очереди', async () => {
  const { frame, data, request } = staff([], 'supervisor', '')
  data.page = { items: [refundCase, ticket, paymentCase] }
  frame('active')
  await screen.findByText('Выписка s4', { exact: false })
  expect(screen.getByText(/Возврат r1/)).toBeVisible()
  fireEvent.click(screen.getByText('Обращение payment-01'))
  expect(await screen.findByText(/Срок повтора истек/)).toBeVisible()
  expect(screen.queryByText(retry)).toBeNull()
  expect(screen.queryByText(close)).toBeNull()
  expect(request.mock.calls.some(([path]) => path.includes('/orders/'))).toBe(false)
})

const boarding = { ...ticket, status: 'open', attempts: [], replacements: [] }
const moved = { ...boarding, serviceId: 's1', deadline: '2026-12-20T09:32:15+03:00' }

function boardingOrder(id: string) {
  return { ...ready, services: ready.services.map(s => s.serviceId === id
    ? { ...s, caseId: ticket.caseId, verification: 'invalid' } : s) }
}

it('убирает обращение по посадке, закрытое при чтении заказа', async () => {
  const { frame, data } = staff()
  data.page = { items: [boarding] }
  data.order = ready
  data.afterOrder = { items: [] }
  frame('active')
  expect(await screen.findByRole('alert')).toHaveTextContent(/больше не доступно/)
  expect(screen.queryByText('Демо-отель')).toBeNull()
})

it.each(['открытии', 'обновлении'])('показывает новую услугу и срок при %s обращения по посадке', async mode => {
  const { frame, data } = staff()
  data.page = { items: [boarding] }
  if (mode === 'обновлении') {
    data.order = boardingOrder('s4')
    frame('active')
    await screen.findByText('Демо-отель')
    data.page = { items: [moved] }
  }
  data.order = boardingOrder('s1')
  data.afterOrder = { items: [moved] }
  if (mode === 'обновлении') fireEvent.click(button('Обновить'))
  else frame('active')
  expect(await screen.findByText('Демо-перевозчик')).toBeVisible()
  expect(screen.getByText(/Услуга s1/)).toBeVisible()
  expect(screen.getByText(/09:32:15/)).toBeVisible()
  expect(screen.queryByText('Демо-отель')).toBeNull()
})

it('не показывает услугу при расхождении очереди посадки и заказа', async () => {
  const { frame, data } = staff()
  data.page = { items: [boarding] }
  data.order = boardingOrder('s1')
  frame('active')
  expect(await screen.findByRole('alert')).toBeVisible()
  expect(screen.queryByText('Демо-отель')).toBeNull()
})

it('не предлагает действия выписки при проверке посадки даже супервайзеру', async () => {
  const { frame, data } = staff([], 'supervisor')
  data.page = { items: [boarding] }
  data.order = boardingOrder('s4')
  frame('active')
  await screen.findByText('Проверка посадки')
  for (const name of [issue, close, retry, 'Тестовый звонок', 'Уточнить сведения', 'Переоформить', 'Отменить услугу']) {
    expect(screen.queryByText(name)).toBeNull()
  }
  expect(data.action).not.toHaveBeenCalled()
})

it('сохраняет раннюю ручную выписку после попытки 0, исключает неподдерживаемые действия', async () => {
  const { frame, data } = staff([], 'supervisor')
  const option = ticket.replacements[0]!
  data.page = { items: [{ ...ticket, attempts: ticket.attempts.slice(0, 1), replacements: [
    { ...option, validUntil: new Date(Date.now() + 60000).toISOString() },
    { ...option, validUntil: new Date().toISOString(), replacementId: 'expired' },
  ] }] }
  frame('active')
  expect(await screen.findByText(issue)).toBeEnabled()
  for (const name of [retry, 'Оформить возврат', 'Переоформить', 'Отменить услугу', 'Оформить замену']) {
    expect(screen.queryByText(name)).toBeNull()
  }
  fireEvent.click(button(issue))
  await waitFor(() => expect(data.action.mock.calls).toEqual([[{ action: 'issue' }]]))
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
  ['used', 'unknown', true], ['booked', 'valid', true], ['cancelling', 'unknown', false],
] as const)('не предлагает отмену и проверяет возможность закрытия для %s', async (status, verification, confirmed) => {
  const { frame, data } = staff(['view', 'cancel', 'refund', 'edit'])
  data.order = { ...partial, services: partial.services.map(s => s.serviceId === 's4' ? { ...s, status, verification } : s) }
  frame('active')
  await screen.findByText('Демо-отель')
  expect(screen.queryByText('Отменить услугу')).toBeNull()
  expect(screen.queryByText('Оформить возврат')).toBeNull()
  expect(button(close)).toHaveProperty('disabled', !confirmed)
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
  expect(screen.queryByText('Оформить возврат')).toBeNull()
  expect(screen.queryByText(retry)).toBeNull()
  if (!totalKopecks) {
    fireEvent.click(button(close))
    await waitFor(() => expect(data.action).toHaveBeenCalledWith({ action: 'close' }))
  }
})

function refundScreen(permissions = ['view', 'refund']) {
  const screen = staff(permissions, 'manager', refundCase.caseId)
  screen.data.page = { items: [refundCase] }
  return screen
}

it('подтверждает только сверку неудавшегося возврата по собственному caseId', async () => {
  const { frame, data, request } = refundScreen()
  data.action.mockResolvedValue(Response.json({ ...refundCase, refund: { ...refundCase.refund, status: 'checking' } }))
  frame('active')
  fireEvent.click(await screen.findByText(retry))
  expect(data.action).not.toHaveBeenCalled()
  const submit = button('Подтвердить')
  fireEvent.click(submit)
  fireEvent.click(submit)
  expect(await screen.findByText(/Проверяем$/)).toHaveTextContent(/2\s?993,33 ₽ · Проверяем/)
  expect(screen.queryByText(retry)).toBeNull()
  expect(data.action.mock.calls).toEqual([[{ action: 'refund' }]])
  expect(request.mock.calls.filter(([path]) => path.endsWith('/actions')).map(([path]) => path))
    .toEqual(['/api/v1/staff/cases/refund-01/actions'])
})

it.each(['pending', 'checking', 'confirmed', 'closed', 'no-right'])('не запускает сверку при %s', async state => {
  const { frame, data } = refundScreen(state === 'no-right' ? ['view'] : undefined)
  data.page = { items: [{ ...refundCase, status: state === 'closed' ? 'closed' : 'open',
    refund: { ...refundCase.refund, status: ['closed', 'no-right'].includes(state) ? 'failed' : state } }] }
  frame('active')
  await screen.findByText(/Возврат r1/)
  expect(screen.queryByText(retry)).toBeNull()
  expect(data.action).not.toHaveBeenCalled()
})

it.each(['Обновить', 'Подтвердить'])('сбрасывает подтверждение после обновления или 409 (%s)', async label => {
  const { frame, data, request } = refundScreen()
  data.action.mockResolvedValue(new Response(null, { status: 409 }))
  frame('active')
  fireEvent.click(await screen.findByText(retry))
  expect(button('Подтвердить')).toBeEnabled()
  fireEvent.click(button(label))
  await waitFor(() => expect(button(retry)).toBeEnabled())
  expect(screen.queryByText('Подтвердить')).toBeNull()
  expect(request.mock.calls.filter(([path]) => path.endsWith('/cases'))).toHaveLength(2)
  expect(data.action.mock.calls).toEqual(label === 'Обновить' ? [] : [[{ action: 'refund' }]])
  fireEvent.click(button(retry))
  expect(button('Подтвердить')).toBeEnabled()
})

it('не принимает ответ по постороннему возврату и перечитывает исходное обращение', async () => {
  const { frame, data, request } = refundScreen()
  data.action.mockResolvedValue(Response.json({ ...refundCase, refund: { ...refundCase.refund, refundId: 'wrong' } }))
  frame('active')
  fireEvent.click(await screen.findByText(retry))
  fireEvent.click(button('Подтвердить'))
  await screen.findByText(/Ответ не подтвержден/)
  expect(screen.queryByText(/Возврат wrong/)).toBeNull()
  expect(request.mock.calls.filter(([path]) => path.endsWith('/cases'))).toHaveLength(2)
  expect(data.action).toHaveBeenCalledTimes(1)
})

it('при 422 сохраняет выбор, показывает ошибки полей без повторной отправки', async () => {
  const { frame, data, request } = refundScreen()
  data.action.mockResolvedValue(Response.json({
    code: 'validation_error', message: 'Проверьте данные',
    fields: { action: 'Уточните основание', serviceId: 'Проверьте услугу' },
  }, { status: 422 }))
  frame('active')
  fireEvent.click(await screen.findByText(retry))
  fireEvent.click(button('Подтвердить'))
  const errors = await screen.findByRole('alert')
  expect(errors).toHaveTextContent('Уточните основание')
  expect(errors).toHaveTextContent('Проверьте услугу')
  expect(button('Подтвердить')).toBeEnabled()
  expect(request.mock.calls.filter(([path]) => path.endsWith('/cases'))).toHaveLength(1)
  fireEvent.click(button('Назад'))
  expect(screen.queryByRole('alert')).toBeNull()
  expect(data.action.mock.calls).toEqual([[{ action: 'refund' }]])
})

it('после 422 показывает выбранную команду и сбрасывает ошибку при обновлении', async () => {
  const { frame, data } = staff()
  data.action.mockResolvedValue(Response.json({
    code: 'validation_error', message: 'Ошибка выбора', fields: { action: 'Уточните данные' },
  }, { status: 422 }))
  frame('active')
  fireEvent.click(await screen.findByText(issue))
  const errors = await screen.findByRole('alert')
  expect(errors).toHaveTextContent(issue)
  expect(errors).toHaveTextContent('Уточните данные')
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

it.each(['accountId', 'offlineBinding'])('после расхождения %s заново сверяет канал и сессию', async key => {
  const { frame, request, data } = staff()
  await act(async () => frame('active', key === 'accountId' ? 'other' : session.accountId,
    key === 'offlineBinding' ? 'other' : session.offlineBinding))
  expect(request).toHaveBeenCalledTimes(1)
  frame('active')
  expect(await screen.findByText('Демо-отель')).toBeVisible()
  expect(request.mock.calls.slice(0, 2).map(([path]) => path)).toEqual(['/api/v1/session', '/api/v1/session'])
  expect(data.action).not.toHaveBeenCalled()
})

it('после второго расхождения закрывает доступ без чтения очереди и новых попыток', async () => {
  const { frame, request } = staff()
  await act(async () => frame('active', 'other'))
  await act(async () => frame('active', 'other'))
  await act(async () => frame('active'))
  expect(screen.getByText(/Не удалось подтвердить доступ/)).toBeVisible()
  expect(request.mock.calls.map(([path]) => path)).toEqual(['/api/v1/session', '/api/v1/session'])
})

it('при возврате из кеша страницы проверяет права заново и не повторяет команду', async () => {
  const { frame, data, request } = staff()
  frame('active')
  await screen.findByText('Демо-отель')
  act(() => window.dispatchEvent(new PageTransitionEvent('pagehide', { persisted: true })))
  expect(screen.queryByText('Демо-отель')).toBeNull()
  act(() => window.dispatchEvent(new PageTransitionEvent('pageshow', { persisted: true })))
  frame('active')
  expect(await screen.findByText('Демо-отель')).toBeVisible()
  expect(request.mock.calls.filter(([path]) => path.endsWith('/session'))).toHaveLength(2)
  expect(data.action).not.toHaveBeenCalled()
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

it.each(['очередь', 'карточку'])('после возврата на вкладку открывает выбранную %s без старого подтверждения', async target => {
  const { frame, data } = staff(['view', 'refund'])
  data.page = { items: [ticket, refundCase] }
  frame('active')
  fireEvent.click(await screen.findByText('К очереди'))
  await screen.findByText('Очередь поддержки')
  if (target === 'карточку') {
    fireEvent.click(screen.getByText('Обращение refund-01'))
    fireEvent.click(await screen.findByText(retry))
    expect(button('Подтвердить')).toBeVisible()
  }
  const hidden = vi.spyOn(document, 'hidden', 'get').mockReturnValue(true)
  act(() => document.dispatchEvent(new Event('visibilitychange')))
  hidden.mockRestore()
  act(() => document.dispatchEvent(new Event('visibilitychange')))
  frame('active')
  expect(await screen.findByText(target === 'карточку' ? retry : 'Очередь поддержки')).toBeVisible()
  expect(new URLSearchParams(location.search).get('support')).toBe(target === 'карточку' ? 'refund-01' : '')
  expect(screen.queryByText('Подтвердить')).toBeNull()
  expect(data.action).not.toHaveBeenCalled()
})

it.each(['кадр', 'команда'])('при задержке таймера закрывает доступ до обработки события (%s)', async event => {
  vi.useFakeTimers()
  const { frame, data } = staff()
  frame('active')
  await act(async () => vi.advanceTimersByTimeAsync(0))
  expect(screen.getByText('Демо-отель')).toBeVisible()
  vi.setSystemTime(Date.now() + 12000)
  if (event === 'кадр') frame('active')
  else await act(async () => { fireEvent.click(button(issue)) })
  expect(screen.queryByText('Демо-отель')).toBeNull()
  expect(screen.getByText(/Не удалось подтвердить доступ/)).toBeVisible()
  expect(data.action).not.toHaveBeenCalled()
})

it('продлевает доступ только по своевременному кадру', async () => {
  vi.useFakeTimers()
  const { frame } = staff()
  frame('active')
  await act(async () => vi.advanceTimersByTimeAsync(5000))
  frame('active')
  await act(async () => vi.advanceTimersByTimeAsync(9999))
  expect(screen.getByText('Демо-отель')).toBeVisible()
  await act(async () => vi.advanceTimersByTimeAsync(1))
  expect(screen.queryByText('Демо-отель')).toBeNull()
})

it.each(['invalid', 'unknown'])('сохраняет историю выписки при отдельной проверке посадки (%s)', async verification => {
  const { frame, data } = staff()
  const check = { ...boarding, caseId: 'boarding-02' }
  data.page = { items: [ticket, check] }
  data.order = { ...ready, services: ready.services.map(s => s.serviceId === ticket.serviceId
    ? { ...s, caseId: check.caseId, verification } : s) }
  frame('active')
  expect(await screen.findByText('История попыток')).toBeVisible()
  expect(screen.getByText('Обращение case-01')).toBeVisible()
  expect(screen.getAllByText('Бронь не оформлена')).toHaveLength(6)
  expect(button(close)).toBeDisabled()
  expect(screen.queryByText(issue)).toBeNull()
  expect(data.action).not.toHaveBeenCalled()
})

it('не разрешает выписку по услуге, ожидающей другого обращения', async () => {
  const { frame, data } = staff()
  data.order = { ...partial, services: partial.services.map(s => s.serviceId === ticket.serviceId
    ? { ...s, caseId: 'other' } : s) }
  frame('active')
  expect(await screen.findByRole('alert')).toBeVisible()
  expect(screen.queryByText(issue)).toBeNull()
})

it.each(['checking', 'removed', 'different'])('перепроверяет возврат при выборе из старой очереди (%s)', async state => {
  const { frame, data } = staff(['view', 'refund'], 'manager', '')
  data.page = { items: [refundCase] }
  frame('active')
  const entry = await screen.findByText('Обращение refund-01')
  const refund = state === 'different' ? { ...refundCase.refund, refundId: 'other' } : { ...refundCase.refund, status: 'checking' }
  data.page = { items: state === 'removed' ? [] : [{ ...refundCase, refund }] }
  fireEvent.click(entry)
  if (state === 'checking') expect(await screen.findByText(/Проверяем$/)).toBeVisible()
  else expect(await screen.findByRole('alert')).toBeVisible()
  expect(screen.queryByText(retry)).toBeNull()
  expect(screen.queryByText(/Возврат other/)).toBeNull()
  expect(data.action).not.toHaveBeenCalled()
})

const call = 'Тестовый звонок'

it('убирает звонок в момент истечения срока без обновления карточки', async () => {
  vi.useFakeTimers()
  const { frame, data } = staff()
  data.page = { items: [{ ...ticket, deadline: new Date(Date.now() + 1000).toISOString() }] }
  frame('active')
  await act(async () => vi.advanceTimersByTimeAsync(999))
  expect(button(call)).toBeEnabled()
  await act(async () => vi.advanceTimersByTimeAsync(1))
  expect(screen.queryByText(call)).toBeNull()
  expect(screen.queryByText('Уточнить сведения')).toBeNull()
  expect(screen.queryByText(issue)).toBeNull()
  expect(button('Сверить статус выписки')).toBeEnabled()
  expect(data.action).not.toHaveBeenCalled()
})

it('не отправляет просроченный звонок при задержке таймера', async () => {
  vi.useFakeTimers()
  const { frame, data } = staff()
  data.page = { items: [{ ...ticket, deadline: new Date(Date.now() + 1000).toISOString() }] }
  frame('active')
  await act(async () => vi.advanceTimersByTimeAsync(0))
  const submit = button(call)
  vi.setSystemTime(Date.now() + 1000)
  await act(async () => { fireEvent.click(submit) })
  expect(data.action).not.toHaveBeenCalled()
  expect(screen.queryByText(call)).toBeNull()
})

it('после 409 учитывает уже истекший срок звонка из обновленной очереди', async () => {
  const { frame, data } = staff()
  data.page = { items: [{ ...ticket, deadline: new Date(Date.now() + 60000).toISOString() }] }
  data.action.mockImplementation(async () => {
    data.page = { items: [{ ...ticket, deadline: new Date(Date.now() - 1000).toISOString() }] }
    return new Response(null, { status: 409 })
  })
  frame('active')
  fireEvent.click(await screen.findByText(call))
  await screen.findByText(/Состояние изменилось/)
  expect(screen.queryByText(call)).toBeNull()
  expect(button('Сверить статус выписки')).toBeEnabled()
  expect(screen.queryByText(issue)).toBeNull()
  expect(screen.queryByText('Уточнить сведения')).toBeNull()
  expect(data.action.mock.calls).toEqual([[{ action: 'call' }]])
})

it.each([
  [['view'], null], [['view', 'edit'], 'clarify'], [['view', 'issue'], 'issue'], [['view', 'edit', 'issue'], 'clarify'],
] as const)('после срока оставляет только разрешенную сверку для прав %j', async (permissions, action) => {
  const { frame, data } = staff([...permissions])
  data.page = { items: [{ ...ticket, deadline: new Date(Date.now() - 1).toISOString() }] }
  frame('active')
  await screen.findByText('Демо-отель')
  expect(screen.queryByText(issue)).toBeNull()
  expect(screen.queryByText('Уточнить сведения')).toBeNull()
  const checks = screen.queryAllByRole('button', { name: 'Сверить статус выписки' })
  expect(checks).toHaveLength(action ? 1 : 0)
  if (action) {
    fireEvent.click(checks[0]!)
    await waitFor(() => expect(data.action.mock.calls).toEqual([[{ action, checkOnly: true }]]))
  }
})

it.each(['успех', 'обрыв'])('исключает повтор звонка после запроса и повторного открытия (%s)', async outcome => {
  const { frame, data } = staff()
  data.action.mockImplementation(async () => {
    const current = { ...ticket, callStatus: 'created' }
    data.page = { items: [current] }
    if (outcome === 'обрыв') throw new TypeError()
    return Response.json(current)
  })
  frame('active')
  fireEvent.click(await screen.findByText(call))
  expect(await screen.findByText(/Тестовый звонок · в очереди/)).toBeVisible()
  expect(screen.queryByRole('button', { name: call })).toBeNull()
  fireEvent.click(button('К очереди'))
  const entry = await screen.findByText('Обращение case-01', { selector: 'strong' })
  data.page = { items: [{ ...ticket, callStatus: 'failed' }] }
  fireEvent.click(entry)
  expect(await screen.findByText(/Тестовый звонок · не доставлено/)).toBeVisible()
  expect(screen.queryByRole('button', { name: call })).toBeNull()
  expect(data.action.mock.calls).toEqual([[{ action: 'call' }]])
})

it.each([
  ['invalid', 'Билет недействителен'], ['unknown', 'Статус билета неизвестен'],
] as const)('показывает результат проверки посадки %s и время без реквизитов', async (verification, label) => {
  const { frame, data } = staff()
  const order = boardingOrder('s1')
  data.page = { items: [{ ...boarding, serviceId: 's1' }] }
  data.order = { ...order, services: order.services.map(s => s.serviceId === 's1'
    ? { ...s, verification, details: { ...s.details, ticketNumber: 'secret-number' } } : s) }
  frame('active')
  await screen.findByText('Проверка посадки')
  expect(screen.getByText(label)).toBeVisible()
  expect(screen.getByText(/07:40:00/)).toBeVisible()
  expect(screen.queryByText(/secret-number/)).toBeNull()
})

it.each(['успех', 'обрыв', 'конфликт'])('восстанавливает карточку при сбое контрольного чтения после команды (%s)', async outcome => {
  const { frame, data } = staff()
  data.action.mockImplementation(async () => {
    data.order = null
    if (outcome === 'обрыв') throw new TypeError()
    if (outcome === 'конфликт') return new Response(null, { status: 409 })
    return Response.json(ticket)
  })
  frame('active')
  fireEvent.click(await screen.findByText(issue))
  expect(await screen.findByRole('alert')).toHaveTextContent(ticket.caseId)
  expect(location.search).toBe('?support=case-01')
  expect(screen.queryByText(issue)).toBeNull()
  fireEvent.click(button('Обновить карточку'))
  await waitFor(() => expect(button('Обновить карточку')).toBeEnabled())
  data.order = ready
  fireEvent.click(button('Обновить карточку'))
  expect(await screen.findByText('Услуга проверена')).toBeVisible()
  expect(data.action.mock.calls).toEqual([[{ action: 'issue' }]])
})

it('после 409 сверки не обещает выписку и не повторяет команду', async () => {
  const { frame, data } = staff(['view', 'issue'])
  data.page = { items: [{ ...ticket, deadline: new Date(Date.now() - 1).toISOString() }] }
  data.action.mockResolvedValue(new Response(null, { status: 409 }))
  frame('active')
  fireEvent.click(await screen.findByText('Сверить статус выписки'))
  await waitFor(() => expect(button('Сверить статус выписки')).toBeEnabled())
  expect(screen.getByRole('status')).toHaveTextContent(/Сверка не подтверждена/)
  expect(screen.queryByText(issue)).toBeNull()
  expect(data.action.mock.calls).toEqual([[{ action: 'issue', checkOnly: true }]])
})

it('уточняет статус звонка, если ответ команды еще не содержит его', async () => {
  const { frame, data } = staff()
  data.action.mockImplementation(async () => {
    data.page = { items: [{ ...ticket, callStatus: 'accepted' }] }
    return Response.json(ticket)
  })
  frame('active')
  fireEvent.click(await screen.findByText(call))
  await waitFor(() => expect(button('Обновить')).toBeEnabled())
  expect(screen.queryByRole('button', { name: call })).toBeNull()
  expect(screen.getByText(/Тестовый звонок · принято/)).toBeVisible()
  expect(data.action.mock.calls).toEqual([[{ action: 'call' }]])
})

it('привязывает команду к открытой сессии и при ее смене закрывает карточку без перечитывания с новой cookie', async () => {
  const { request, data, frame } = staff()
  data.action.mockResolvedValue(Response.json({ code: 'revision_conflict' }, { status: 409 }))
  frame('active')
  fireEvent.click(await screen.findByText(issue))
  expect(await screen.findByText(/Не удалось подтвердить доступ/)).toBeVisible()
  const [url, options] = request.mock.calls.at(-1)!
  expect(url).toMatch(/\/actions$/)
  expect(new Headers(options.headers).get('X-Expected-Session-Binding')).toBe(session.offlineBinding)
  expect(data.action).toHaveBeenCalledTimes(1)
  expect(screen.queryByText('Демо-отель')).toBeNull()
})
