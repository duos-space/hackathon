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
  expect(screen.getByRole('link', { name: 'Открыть карточку обращения' })).toHaveAttribute('href', '/?support=case-01')
  expect(screen.getByText(/В работе/)).toBeVisible()
  expect(api.mock.calls.map(([url]) => url)).toEqual([
    '/staff/trips?period=current', '/trips/trip-01', '/orders/order-01', '/staff/cases', '/staff/cases?cursor=next',
  ])
})

it('показывает сотруднику ограничение отмены вместо условий возврата по тарифу', async () => {
  const { open } = await setup(['view'])
  await open(trip, { ...order, canCancel: false })
  expect(screen.getByText('Отмена для этого заказа недоступна.')).toBeVisible()
  expect(screen.queryAllByText(/без штрафа/i)).toHaveLength(0)
})

const refundCase = {
  caseId: 'payment-case', orderId: order.orderId, status: 'open', attempts: [], replacements: [],
  refund: { refundId: 'r1', paymentId: 'p1', serviceIds: ['s4'], amountKopecks: 299333, status: 'failed' },
}

const paymentCase = {
  caseId: 'payment-unknown', orderId: order.orderId, status: 'open', attempts: [], replacements: [],
  payment: { paymentId: 'p2', reason: 'unknown_operation' },
}

it('показывает в очереди возврат и причины обращений по платежу без задания выписки', async () => {
  const { api, respond } = await setup(['view'])
  respond({ items: [refundCase, ...cases.items, paymentCase], nextCursor: 'a+b' },
    { items: [{ ...paymentCase, caseId: 'release', payment: { paymentId: 'p3', reason: 'release_unknown' } }] })
  await click('Открыть очередь обращений')
  expect(screen.getByText(/Обращение case-01/)).toBeVisible()
  expect(screen.getByText(/Платеж p1 · Возврат r1/)).toBeVisible()
  expect(screen.getByText(/2\s?993,33 ₽ · Ошибка возврата/)).toBeVisible()
  expect(screen.getByText('Платеж p2')).toBeVisible()
  expect(screen.getAllByRole('link', { name: 'Открыть карточку обращения' }).map(a => a.getAttribute('href')))
    .toEqual(['/?support=payment-case', '/?support=case-01', '/?support=payment-unknown'])
  expect(screen.getByText(/Срок повтора истек/)).toBeVisible()
  await click('Следующая страница обращений')
  expect(screen.getByText('Снятие брони не подтверждено')).toBeVisible()
  expect(screen.getByText('Платеж p3')).toBeVisible()
  expect(api.mock.lastCall?.[0]).toBe('/staff/cases?cursor=a%2Bb')
  await click('К поиску поездок')
  expect(screen.getByRole('button', { name: 'Найти поездки' })).toBeVisible()
})

it('открывает проверку посадки без попыток выписки рядом с финансовыми обращениями', async () => {
  const { respond, open, api } = await setup(['view', 'issue'])
  const boarding = {
    caseId: 'boarding', orderId: order.orderId, serviceId: order.gameServiceId,
    status: 'open', deadline: cases.items[0]!.deadline, attempts: [], replacements: [],
  }
  await open(trip, {
    ...order, services: order.services.map(service => service.serviceId === boarding.serviceId
      ? { ...service, caseId: boarding.caseId, verification: 'unknown' } : service),
  })
  respond({ items: [refundCase, boarding, paymentCase, ...cases.items] })
  await click('Обращение boarding')
  expect(screen.getByText('Обращение boarding')).toBeVisible()
  expect(screen.getByText(/Попыток оформления/)).toHaveTextContent('0')
  expect(screen.queryByRole('button', { name: /Выписать/ })).toBeNull()
  expect(api.mock.lastCall?.[0]).toBe('/staff/cases')
})

it('находит обращение по выписке среди финансовых обращений на разных страницах', async () => {
  const { respond, open, api } = await setup(['view'])
  await open()
  respond({ items: [refundCase, paymentCase], nextCursor: 'next' },
    { items: [{ ...refundCase, caseId: 'closed', status: 'closed' }, ...cases.items] })
  await click('Обращение case-01')
  expect(screen.getByText(/В работе/)).toBeVisible()
  expect(api.mock.lastCall?.[0]).toBe('/staff/cases?cursor=next')
})

it.each([
  { ...refundCase, payment: paymentCase.payment },
  { ...paymentCase, payment: { paymentId: 'p2', reason: 'invalid' } },
  { ...refundCase, serviceId: 's4', deadline: cases.items[0]!.deadline },
  { ...refundCase, refund: { ...refundCase.refund, serviceIds: [] } },
])('отклоняет страницу с противоречивым или неполным обращением', async invalid => {
  const { respond, open } = await setup(['view'])
  await open()
  respond({ items: [invalid, ...cases.items] })
  await click('Обращение case-01')
  expect(screen.getByRole('alert')).toHaveTextContent('Не удалось подтвердить результат')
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

it('предупреждает до запроса и показывает текст симулятора без исполнения разметки', async () => {
  const { open, respond, revoke, api } = await setup(['view', 'protected'])
  await open()
  expect(api.mock.calls.some(([path]) => path.includes('/documents/'))).toBe(false)
  expect(screen.getByRole('button', { name: 'Открыть документ d1' })).toHaveAccessibleDescription(/раскрыть направление/)
  const content = 'ДЕМО\n<img src="invalid"> Билет 1'
  const reply = () => new Response(content, { headers: { 'Content-Type': 'text/plain; charset=utf-8' } })
  respond(reply(), reply())
  await click('Открыть документ d1')
  const original = screen.getByTitle('Оригинал документа')
  expect(original.textContent).toBe(content)
  expect(original.childElementCount).toBe(0)
  await click('Закрыть документ')
  expect(screen.queryByTitle('Оригинал документа')).toBeNull()
  await click('Открыть документ d1')
  await revoke()
  expect(screen.queryByTitle('Оригинал документа')).toBeNull()
})

it.each(['text/html', 'text/plain; charset=utf-16', 'image/svg+xml'])('отклоняет тип оригинала %s', async type => {
  const { open, respond } = await setup(['view', 'protected'])
  await open()
  respond(new Response('<b>ДЕМО</b>', { headers: { 'Content-Type': type } }))
  await click('Открыть документ d1')
  expect(screen.getByRole('alert')).toBeVisible()
  expect(screen.queryByTitle('Оригинал документа')).toBeNull()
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
  expect(screen.getByRole('status')).toHaveTextContent('Логин - Логин уже занят')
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

it('перед выдачей edit сообщает супервайзеру о доступе к платежным обращениям', async () => {
  const { api, respond } = await setup([], true)
  await click('Управление доступом')
  respond({ items: [{ ...manager, permissions: ['view'] }] }, { ...manager, permissions: ['view', 'edit'], permissionsVersion: 2 })
  await click('Все менеджеры')
  const edit = screen.getByLabelText(/Изменение состава.*платежных обращений/)
  expect(edit).not.toBeChecked()
  fireEvent.click(edit)
  await click('Сохранить права')
  expect(JSON.parse(String(api.mock.lastCall?.[1].body))).toEqual({ permissions: ['view', 'edit'], permissionsVersion: 1 })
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

it.each([true, false])('после 409 ищет созданного менеджера по ID, найден на второй странице - %s', async found => {
  const { api, respond } = await setup([], true)
  await click('Управление доступом')
  fireEvent.change(screen.getByLabelText('Логин'), { target: { value: manager.login } })
  fireEvent.change(screen.getByLabelText('Пароль'), { target: { value: 'demo-only' } })
  const other = { ...manager, managerId: 'm2', login: 'other' }
  const current = { ...manager, permissionsVersion: 3, permissions: ['view'] }
  respond(manager, conflict(), { items: [other], nextCursor: 'a+b' }, { items: found ? [current] : [] })
  await click('Создать без прав')
  fireEvent.click(screen.getByLabelText('Возврат'))
  await click('Сохранить права')
  expect(api.mock.calls.map(([path, init]) => init.method + ' ' + path)).toEqual([
    'POST /staff/managers', 'PUT /staff/managers/m1/permissions', 'GET /staff/managers', 'GET /staff/managers?cursor=a%2Bb',
  ])
  expect(screen.queryByText('other')).toBeNull()
  if (found) {
    expect(screen.getByRole('form', { name: 'demo' })).toHaveTextContent('Версия прав 3')
    expect(screen.getByLabelText('Просмотр поездок')).toBeChecked()
    expect(screen.getByLabelText('Возврат')).not.toBeChecked()
  } else {
    expect(screen.getByRole('status')).toHaveTextContent(/Менеджер demo не найден/)
    expect(screen.queryByText('Сохранить права')).toBeNull()
  }
})

it('при 422 сохраняет ввод и называет поле с ошибкой', async () => {
  const { respond } = await setup([], true)
  await click('Управление доступом')
  fireEvent.change(screen.getByLabelText('Логин'), { target: { value: 'demo' } })
  fireEvent.change(screen.getByLabelText('Пароль'), { target: { value: 'test' } })
  respond(Response.json({ fields: { password: 'Слишком короткий ввод' } }, { status: 422 }))
  await click('Создать без прав')
  expect(screen.getByRole('status')).toHaveTextContent(/Пароль.*Слишком короткий ввод/)
  expect(screen.getByLabelText('Пароль')).toHaveValue('test')
  expect(screen.getByLabelText('Логин')).toHaveValue('demo')
})

it('при 422 поиска оставляет новые фильтры без прошлой выдачи и курсора', async () => {
  const { respond } = await setup(['view'])
  respond({ items: [summary], nextCursor: 'old' }, Response.json({ fields: { orderId: 'Ошибка ввода' } }, { status: 422 }))
  await click('Найти поездки')
  expect(screen.getByText('Следующая страница')).toBeVisible()
  fireEvent.change(screen.getByLabelText('Период'), { target: { value: 'past' } })
  fireEvent.change(screen.getByLabelText('Номер заказа'), { target: { value: 'bad' } })
  await click('Найти поездки')
  expect(screen.queryByText('Ярославль')).toBeNull()
  expect(screen.queryByText('Открыть trip-01')).toBeNull()
  expect(screen.queryByText('Следующая страница')).toBeNull()
  expect(screen.getByLabelText('Период')).toHaveValue('past')
  expect(screen.getByLabelText('Номер заказа')).toHaveValue('bad')
  expect(screen.getByRole('status')).toHaveTextContent(/Номер заказа.*Ошибка ввода/)
})

const group = [
  { passengerId: 'a3', displayName: 'Демо Гамма' },
  { passengerId: 'a1', displayName: 'Демо Альфа' },
  { passengerId: 'a2', displayName: 'Демо Бета' },
]

it('связывает билет с пассажиром по ID независимо от порядка в брони', async () => {
  const { open, api, respond } = await setup(['view', 'protected', 'edit'])
  const booking = { ...draft, status: 'reserved', passengers: group }
  await open(revealed, booking)
  expect(screen.getByLabelText(/s1/)).toHaveAccessibleName(/Демо Альфа/)
  expect(screen.getByLabelText(/s2/)).toHaveAccessibleName(/Демо Бета/)
  expect(screen.getByLabelText(/s3/)).toHaveAccessibleName(/Демо Гамма/)
  fireEvent.click(screen.getByLabelText(/Демо Бета/))
  respond(revealed, { ...booking, services: booking.services.filter(item => item.serviceId !== 's2'),
    quote: { ...booking.quote, version: 3 } })
  await click('Сохранить состав')
  const patch = api.mock.calls.find(([, init]) => init.method === 'PATCH')
  expect(JSON.parse(String(patch?.[1].body)).serviceIds).toEqual(['s1', 's3', 's4'])
})

it('без protected показывает только номер пассажира, в черновике без пассажиров - место группы', async () => {
  const { open } = await setup(['view', 'edit'])
  await open(revealed, { ...draft, passengers: group })
  expect(screen.getByLabelText(/s2/)).toHaveAccessibleName(/Пассажир №3/)
  expect(screen.queryByText(/Альфа|Бета|Гамма|DEMO-1/)).toBeNull()
  await click('К результатам')
  await open(revealed, { ...draft, passengers: [] })
  expect(screen.getByLabelText(/s2/)).toHaveAccessibleName(/Место в группе №2/)
  expect(screen.getByLabelText(/s4/)).not.toHaveAccessibleName(/Место в группе/)
})

it('не дает редактировать билет с неизвестным пассажиром', async () => {
  const { open } = await setup(['view', 'edit', 'protected'])
  await open(revealed, { ...draft, passengers: group.slice(1) })
  expect(screen.getByRole('alert')).toBeVisible()
  expect(screen.queryByText('Сохранить состав')).toBeNull()
})

const openPaymentCase = {
  caseId: 'pc1', orderId: 'order-01', reason: 'payment_unconfirmed', occurredAt: '2026-12-23T12:00:00Z',
  status: 'open', mine: false, resolved: false,
}
const claimed = { ...openPaymentCase, status: 'in_progress', mine: true }

it('с правом просмотра читает платежные обращения постранично без команд записи', async () => {
  const { respond, api } = await setup(['view'])
  respond({ items: [openPaymentCase], nextCursor: 'pc1' }, {
    items: [{ ...claimed, caseId: 'pc2', reason: 'refund_unconfirmed', resolved: true }],
  }, { items: [] })
  await click('Платежные обращения')
  expect(screen.getByText('Оплата не подтверждена')).toBeVisible()
  expect(screen.queryByText('Взять в работу')).toBeNull()
  await click('Следующая страница')
  expect(screen.getByText('Возврат не подтвержден')).toBeVisible()
  expect(screen.queryByText('Закрыть обращение')).toBeNull()
  await click('Обновить список')
  expect(screen.getByText('Обращений нет.')).toBeVisible()
  await click('К поездкам')
  expect(screen.getByText('Найти поездки')).toBeVisible()
  expect(api.mock.calls.map(([url]) => url)).toEqual([
    '/staff/payment-cases', '/staff/payment-cases?cursor=pc1', '/staff/payment-cases?cursor=pc1',
  ])
})

it('берет платежное обращение один раз и закрывает только свое после сверки', async () => {
  const { respond, api } = await setup(['view', 'edit'])
  const resolved = { ...claimed, resolved: true }
  const other = { ...resolved, mine: false, caseId: 'pc2', reason: 'release_unknown' }
  respond({ items: [openPaymentCase, other] }, claimed, { items: [resolved, other] }, { ...resolved, status: 'closed' })
  await click('Платежные обращения')
  const take = screen.getByRole('button', { name: 'Взять в работу pc1' })
  fireEvent.click(take)
  fireEvent.click(take)
  expect(await screen.findByText('Обращение принято в работу.')).toBeVisible()
  expect(screen.queryByText('Закрыть обращение')).toBeNull()
  await click('Обновить список')
  expect(screen.queryByRole('button', { name: 'Закрыть обращение pc2' })).toBeNull()
  await click('Закрыть обращение pc1')
  expect(screen.getByText('Обращение закрыто.')).toBeVisible()
  expect(screen.queryByText('Закрыть обращение')).toBeNull()
  const writes = api.mock.calls.filter(([, init]) => init.method === 'POST')
  expect(writes.map(([url, init]) => [url, JSON.parse(String(init.body))])).toEqual([
    ['/staff/payment-cases/pc1/actions', { action: 'claim' }],
    ['/staff/payment-cases/pc1/actions', { action: 'close' }],
  ])
  expect(new Set(writes.map(([, init]) => new Headers(init.headers).get('Idempotency-Key')).filter(Boolean))).toHaveLength(2)
})

it('после отзыва прав прежнего исполнителя берет сверенный возврат и закрывает его без новой операции', async () => {
  const { respond, api } = await setup(['view', 'edit'])
  const refund = { ...openPaymentCase, reason: 'refund_unconfirmed', resolved: true }
  const assigned = { ...refund, status: 'in_progress', mine: true }
  respond({ items: [{ ...assigned, mine: false }] }, { items: [refund] }, assigned, { ...assigned, status: 'closed' })
  await click('Платежные обращения')
  expect(screen.queryByText('Взять в работу')).toBeNull()
  expect(screen.queryByText('Закрыть обращение')).toBeNull()
  await click('Обновить список')
  expect(screen.getByText('Результат подтвержден')).toBeVisible()
  await click('Взять в работу pc1')
  await click('Закрыть обращение pc1')
  expect(screen.getByText('Обращение закрыто.')).toBeVisible()
  expect(api.mock.calls.filter(([, init]) => init.method === 'POST').map(([url, init]) =>
    [url, JSON.parse(String(init.body))])).toEqual([
    ['/staff/payment-cases/pc1/actions', { action: 'claim' }],
    ['/staff/payment-cases/pc1/actions', { action: 'close' }],
  ])
})

it('после конфликта обновляет список платежных обращений, не повторяя команду', async () => {
  const { respond, api } = await setup([], true)
  respond({ items: [openPaymentCase] }, conflict(), { items: [{ ...claimed, mine: false }] })
  await click('Платежные обращения')
  await click('Взять в работу pc1')
  expect(screen.getByRole('status')).toHaveTextContent(/Конфликт/)
  expect(screen.queryByText('Взять в работу')).toBeNull()
  expect(api.mock.calls.map(([, init]) => init.method)).toEqual(['GET', 'POST', 'GET'])
})

it('при 422 показывает причину отказа, при потере ответа блокирует повтор платежной команды', async () => {
  const { respond, api } = await setup(['view', 'edit'])
  respond({ items: [openPaymentCase] }, Response.json({ fields: { action: 'Неверная команда' } }, { status: 422 }))
  await click('Платежные обращения')
  await click('Взять в работу pc1')
  expect(screen.getByRole('status')).toHaveTextContent('Неверная команда')
  api.mockRejectedValueOnce(new Error())
  await click('Взять в работу pc1')
  expect(screen.getByRole('alert')).toHaveTextContent(/проверьте их перед повтором/)
  expect(screen.queryByText('Взять в работу')).toBeNull()
})
