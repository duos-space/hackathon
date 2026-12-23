import { act, fireEvent, render, screen, waitFor } from '@testing-library/react'
import { afterEach, expect, it, vi } from 'vitest'
import { App } from '@/App'
import trip from '../../../../docs/api/fixtures/mvp/trip.json'
import order from '../../../../docs/api/fixtures/mvp/partial.json'
import cases from '../../../../docs/api/fixtures/mvp/cases.json'
import finalGame from '../../../../docs/api/fixtures/finished.json'
import type { Permission } from './staffApi'

const summary = { tripId: trip.tripId, destination: 'Ярославль', stage: 'travelling', orderId: order.orderId }
const draft = {
  ...order, status: 'draft', payment: undefined, paidKopecks: 0, documents: [],
  services: order.services.map(service => ({ ...service, status: 'draft', caseId: undefined })),
}
const revealed = { ...trip, adventure: { ...trip.adventure, stage: 'revealed' } }
const manager = { managerId: 'm1', login: 'demo', permissionsVersion: 1, permissions: [] }
const conflict = () => new Response(null, { status: 409 })

async function setup(permissions: Permission[], supervisor = false) {
  const binding = { accountId: 'staff', offlineBinding: 'binding' }
  const expiresAt = new Date(Date.now() + 60_000).toISOString()
  const session = {
    ...binding, expiresAt, idleExpiresAt: expiresAt, displayName: 'Демо',
    role: supervisor ? 'supervisor' : 'manager', permissions,
  }
  const sockets: Socket[] = []
  class Socket {
    onmessage?: (event: MessageEvent) => void
    constructor() { sockets.push(this) }
    close() {}
  }
  function frame(data: object) {
    return act(async () => sockets.at(-1)?.onmessage?.(new MessageEvent('message', { data: JSON.stringify(data) })))
  }
  const api = vi.fn<(path: string, init: RequestInit) => Promise<Response>>()
  vi.stubGlobal('WebSocket', Socket)
  vi.stubGlobal('fetch', async (path: string, init: RequestInit) =>
    path.startsWith('/api/v1/session') ? Response.json(session) : api(path.slice(7), init))
  history.replaceState({}, '', '/?staff')
  render(<App />)
  await frame({ ...binding, type: 'active' })
  function respond(...results: unknown[]) {
    for (const value of results) api.mockResolvedValueOnce(value instanceof Response ? value : Response.json(value))
  }
  async function open(snapshot: unknown = trip, booking: unknown = order) {
    respond({ items: [summary] }, snapshot, booking)
    await click('Найти поездки')
    await click('Открыть trip-01')
  }
  return { api, respond, open, revoke: () => frame({ type: 'revoked' }) }
}

afterEach(() => history.replaceState({}, '', '/'))

async function click(name: string) {
  fireEvent.click(await screen.findByRole('button', { name }))
  await waitFor(() => expect(screen.queryByText('Проверяем данные…')).toBeNull())
}

it('не дает доступ к поездкам без view даже с правами на отдельные действия', async () => {
  const { api } = await setup(['edit', 'protected'])
  expect(screen.getByText(/Нет права на просмотр/)).toBeVisible()
  expect(api).not.toHaveBeenCalled()
  expect(screen.queryByRole('button')).toBeNull()
})

it('ищет поездки разных владельцев по периоду, фильтру и курсору, обрабатывает пустой список', async () => {
  const { api, respond } = await setup(['view'])
  const second = { ...summary, tripId: 'other', destination: 'Тверь', orderId: undefined }
  respond({ items: [summary, second], nextCursor: 'a+b' }, { items: [] }, { items: [second] })
  await click('Найти поездки')
  expect(screen.getByText('Тверь')).toBeVisible()
  expect(screen.getByText('Ярославль')).toBeVisible()
  await click('Следующая страница')
  expect(screen.getByText(/Поездок не найдено/)).toBeVisible()
  fireEvent.change(screen.getByLabelText('Период'), { target: { value: 'past' } })
  fireEvent.change(screen.getByLabelText('Номер заказа'), { target: { value: ' a&b ' } })
  await click('Найти поездки')
  expect(api.mock.calls.map(([url]) => url)).toEqual([
    '/staff/trips?period=current', '/staff/trips?period=current&cursor=a%2Bb', '/staff/trips?period=past&orderId=a%26b',
  ])
})

it('с view скрывает данные и команды, находит обращение только своей услуги на следующей странице', async () => {
  const { api, respond, open } = await setup(['view'])
  await open()
  expect(screen.queryByText(/DEMO-1|Пассажир 1|Открыть документ|Сохранить состав|Управление доступом/)).toBeNull()
  respond({ items: [{ ...cases.items[0], serviceId: 'other', status: 'closed' }], nextCursor: 'next' }, cases)
  await click('Обращение case-01')
  expect(screen.getByText(/В работе/)).toBeVisible()
  expect(api.mock.calls.map(([url]) => url)).toEqual([
    '/staff/trips?period=current', '/trips/trip-01', '/orders/order-01', '/staff/cases', '/staff/cases?cursor=next',
  ])
})

it('после отзыва убирает защищенные данные, закрывает документ и освобождает URL', async () => {
  const createObjectURL = vi.fn(() => 'blob:demo')
  const revokeObjectURL = vi.fn()
  vi.stubGlobal('URL', class extends URL {
    static createObjectURL = createObjectURL
    static revokeObjectURL = revokeObjectURL
  })
  const { open, respond, revoke, api } = await setup(['view', 'protected', 'edit'])
  await open()
  expect(screen.getByText(/DEMO-1/)).toBeVisible()
  expect(screen.queryByText('Сохранить состав')).toBeNull()
  respond(new Response('demo', { headers: { 'Content-Type': 'application/pdf' } }))
  await click('Открыть документ d1')
  expect(api.mock.lastCall?.[0]).toBe('/orders/order-01/documents/d1/versions/1')
  expect(screen.getByTitle('Оригинал документа')).toBeVisible()
  await revoke()
  expect(screen.queryByTitle('Оригинал документа')).toBeNull()
  expect(revokeObjectURL).toHaveBeenCalledWith('blob:demo')
})

it.each(['только просмотр', 'оплата начата', 'поездка завершена'])('не предлагает редактирование, если %s', async reason => {
  const { open } = await setup(reason === 'только просмотр' ? ['view'] : ['view', 'edit'])
  const finished = { ...trip, adventure: finalGame }
  await open(reason === 'поездка завершена' ? finished : revealed, reason === 'оплата начата' ?
    { ...draft, payment: order.payment } : draft)
  expect(screen.getByText(/Заказ order-01 · Черновик/)).toBeVisible()
  expect(screen.queryByText('Сохранить состав')).toBeNull()
})

it('сохраняет состав один раз с двумя версиями, затем читает новый расчет', async () => {
  const { api, open, respond } = await setup(['view', 'edit'])
  await open(revealed, draft)
  expect(screen.getByText('Сохранить состав')).toBeDisabled()
  fireEvent.click(screen.getByLabelText(/s4/))
  respond(revealed, { ...draft, services: draft.services.slice(0, 3), quote: { ...draft.quote, version: 3 } })
  const save = screen.getByText('Сохранить состав')
  fireEvent.click(save)
  fireEvent.click(save)
  expect(await screen.findByText(/новое согласование/)).toBeVisible()
  expect(screen.getByText(/Расчет №3/)).toBeVisible()
  const writes = api.mock.calls.filter(([, init]) => init.method === 'PATCH')
  expect(writes).toHaveLength(1)
  const [path, init] = writes[0]!
  expect(path).toBe('/staff/trips/trip-01')
  expect(new Headers(init.headers).get('Idempotency-Key')).toBeTruthy()
  expect(JSON.parse(String(init.body))).toEqual({ serviceIds: ['s1', 's2', 's3'], quoteVersion: 2, revision: 3 })
  expect(api.mock.lastCall?.[0]).toBe('/orders/order-01')
})

it('после 409 читает обе версии, после потери ответа блокирует запись', async () => {
  const { api, open, respond } = await setup(['view', 'edit'])
  await open(revealed, draft)
  fireEvent.click(screen.getByLabelText(/s4/))
  respond(conflict(), revealed, draft)
  await click('Сохранить состав')
  expect(screen.getByText(/Конфликт/)).toBeVisible()
  expect(screen.getByLabelText(/s4/)).toBeChecked()
  fireEvent.click(screen.getByLabelText(/s4/))
  api.mockRejectedValueOnce(new Error())
  await click('Сохранить состав')
  expect(screen.getByRole('alert')).toHaveTextContent(/проверьте их перед повтором/)
  expect(screen.queryByText('Сохранить состав')).toBeNull()
  expect(api.mock.calls.filter(([, init]) => init.method === 'PATCH')).toHaveLength(2)
})

it('не разрешает повторить успешный PATCH при ошибке чтения нового расчета', async () => {
  const { open, respond } = await setup(['view', 'edit'])
  await open(revealed, draft)
  fireEvent.click(screen.getByLabelText(/s4/))
  respond(revealed, Response.json({ fields: { order: 'Нет расчета' } }, { status: 422 }))
  await click('Сохранить состав')
  expect(screen.getByRole('alert')).toBeVisible()
  expect(screen.queryByText('Сохранить состав')).toBeNull()
})

it('игнорирует ответ заказа после отзыва доступа', async () => {
  const { api, respond, revoke } = await setup(['view', 'protected'])
  const pending = Promise.withResolvers<Response>()
  respond({ items: [summary] }, trip)
  api.mockReturnValueOnce(pending.promise)
  await click('Найти поездки')
  fireEvent.click(screen.getByText('Открыть trip-01'))
  await waitFor(() => expect(api).toHaveBeenCalledTimes(3))
  await revoke()
  await act(async () => pending.resolve(Response.json(order)))
  expect(screen.getByRole('alert')).toHaveTextContent(/доступ закрыт/)
  expect(screen.queryByText(/Ярославль|DEMO-1/)).toBeNull()
})

it('не показывает карточку, если заказ принадлежит другой поездке', async () => {
  const { open } = await setup(['view', 'protected'])
  await open(trip, { ...order, tripId: 'other' })
  expect(screen.getByRole('alert')).toHaveTextContent(/Не удалось подтвердить/)
  expect(screen.queryByText(/DEMO-1/)).toBeNull()
})

it('создает без прав, меняет только выбранного менеджера с версией и подтверждает удаление', async () => {
  const { api, respond } = await setup([], true)
  await click('Управление доступом')
  fireEvent.change(screen.getByLabelText('Логин'), { target: { value: 'demo' } })
  fireEvent.change(screen.getByLabelText('Пароль'), { target: { value: 'demo-only' } })
  respond(Response.json({ fields: { login: 'Логин уже занят' } }, { status: 422 }), manager,
    { ...manager, permissions: ['view'], permissionsVersion: 2 }, new Response(null, { status: 204 }), { items: [] })
  await click('Создать без прав')
  expect(screen.getByText('Логин уже занят')).toBeVisible()
  expect(screen.getByLabelText('Логин')).toHaveValue('demo')
  await click('Создать без прав')
  expect(screen.getByLabelText('Пароль')).toHaveValue('')
  expect(screen.getByLabelText('Просмотр поездок')).not.toBeChecked()
  fireEvent.click(screen.getByLabelText('Просмотр поездок'))
  await click('Сохранить права')
  expect(screen.getByText(/Версия прав 2/)).toBeVisible()
  await click('Удалить')
  expect(api).toHaveBeenCalledTimes(3)
  await click('Подтвердить удаление')
  expect(screen.getByText('Менеджеров пока нет.')).toBeVisible()
  expect(api.mock.calls.map(([url, init]) => init.method + ' ' + url)).toEqual([
    'POST /staff/managers', 'POST /staff/managers', 'PUT /staff/managers/m1/permissions',
    'DELETE /staff/managers/m1', 'GET /staff/managers',
  ])
  expect(JSON.parse(String(api.mock.calls[2]![1].body))).toEqual({ permissions: ['view'], permissionsVersion: 1 })
})

it('после конфликта прав заменяет черновик актуальным набором, при 403 закрывает экран', async () => {
  const { api, respond } = await setup([], true)
  await click('Управление доступом')
  respond({ items: [manager] }, conflict(), { items: [{ ...manager, permissionsVersion: 2 }] },
    new Response(null, { status: 403 }))
  await click('Все менеджеры')
  fireEvent.click(screen.getByLabelText('Просмотр поездок'))
  await click('Сохранить права')
  expect(screen.getByLabelText('Просмотр поездок')).not.toBeChecked()
  expect(api.mock.calls.filter(([, init]) => init.method === 'PUT')).toHaveLength(1)
  await click('Все менеджеры')
  expect(screen.getByRole('alert')).toHaveTextContent(/доступ закрыт/)
  expect(screen.queryByText('demo')).toBeNull()
})
