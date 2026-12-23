import { act, render, screen, waitFor, within } from '@testing-library/react'
import userEvent from '@testing-library/user-event'
import { afterEach, expect, it, vi } from 'vitest'
import { App } from '@/App'
import { form, generation, journey, readResponse } from '@/test/adventure'
import { deadline, segment } from './client'
import trip from '../../../../docs/api/fixtures/mvp/trip.json'

const denied = () => new Response(null, { status: 401 })
const person = { travellerId: 't1', demoProfileId: 'a', displayName: 'Демо А', category: 'adult' }
const other = { ...person, travellerId: 't2', demoProfileId: 'b', displayName: 'Демо Б' }
function owner() {
  return {
    accountId: 'owner', offlineBinding: 'binding', role: 'user' as const, displayName: 'Владелец',
    permissions: [], expiresAt: new Date(Date.now() + 60000).toISOString(),
    idleExpiresAt: new Date(Date.now() + 30000).toISOString(),
  }
}

function start(path: string, respond: (path: string, request: RequestInit) => Response | Promise<Response>) {
  window.history.replaceState(null, '', path)
  const fetcher = vi.fn(async (url: string, request: RequestInit) => {
    if (url === '/health') return Response.json({ status: 'ok' })
    if (url === '/api/v1/session/activity') return Response.json(owner())
    return respond(url.replace('/api/v1', ''), request)
  })
  vi.stubGlobal('fetch', fetcher)
  render(<App />)
  return fetcher
}
afterEach(() => window.history.replaceState(null, '', '/'))
const button = (name: string) => screen.findByRole('button', { name })
async function signIn(user: ReturnType<typeof userEvent.setup>) {
  await user.type(await screen.findByLabelText('Логин'), 'demo')
  await user.type(screen.getByLabelText('Пароль'), 'test-only')
  await user.click(await button('Войти'))
}

it('возвращает на запрошенную страницу после входа и повторного входа без повторения команд', async () => {
  let trips = 0
  const user = userEvent.setup()
  const requests = start('/#/trips/past', (path, req) => {
    if (path === '/session') return req.method ? Response.json(owner()) : denied()
    if (path === '/trips?period=past') return ++trips === 1 ? denied() : Response.json({ items: [] })
    return denied()
  })
  await signIn(user)
  expect(await screen.findByText(/Срок входа истек/)).toBeVisible()
  expect(location.hash).toBe('#/trips/past')
  await signIn(user)
  expect(await screen.findByText('Прошедших поездок пока нет.')).toBeVisible()
  expect(requests.mock.calls.filter(([, r]) => r.method).map(([url]) => url)).toEqual(['/api/v1/session', '/api/v1/session'])
})

it('регистрирует с парой поколения и ревизии раскрытого конверта, возвращает фокус и сохраняет маршрут', async () => {
  const user = userEvent.setup()
  const requests = start('/?search', path => {
    if (path === '/adventure') return readResponse(journey('revealed'))
    return path === '/accounts' ? Response.json(owner()) : denied()
  })
  await screen.findByText('Ярославль')
  const trigger = await button('Аккаунт')
  await user.click(trigger)
  await user.click(await button('Зарегистрироваться'))
  await user.type(screen.getByLabelText('Логин'), 'demo')
  await user.type(screen.getByLabelText('Пароль'), 'test-only')
  await user.click(await button('Зарегистрироваться'))
  expect(await screen.findByText('Владелец')).toBeVisible()
  const request = requests.mock.calls.find(([url]) => url.endsWith('/accounts'))![1]
  expect(new Headers(request.headers).get('X-Adventure-Generation')).toBe(generation)
  expect(JSON.parse(String(request.body))).toEqual({ login: 'demo', password: 'test-only', guestRevision: 2 })
  expect(request.credentials).toBe('same-origin')
  await user.keyboard('{Escape}')
  await waitFor(() => expect(trigger).toHaveFocus())
  expect(screen.getByText('Ярославль')).toBeVisible()
  expect(location.search).toBe('?search')
})

it('читает следующую страницу, выбирает группу, меняет и удаляет только записи профиля', async () => {
  const user = userEvent.setup()
  const writes: RequestInit[] = []
  const fetcher = start('/#/travellers', (path, req) => {
    if (path === '/session') return Response.json(owner())
    if (path === '/checkout') return Response.json({ profiles: [person, other] })
    if (req.method) {
      writes.push(req)
      if (req.method === 'DELETE') return new Response(null, { status: 204 })
      return Response.json({ ...(req.method === 'PUT' ? other : person), travellerId: 'new' })
    }
    return Response.json(path === '/travellers?cursor=a%2Bb' ? { items: [other] } : { items: [person], nextCursor: 'a+b' })
  })
  await user.click(await screen.findByLabelText(/Демо А/))
  await user.click(await button('Показать еще'))
  await user.click(await screen.findByLabelText(/Демо Б/))
  expect(screen.getByText(/Выбрано путешественников - 2/)).toBeVisible()
  await user.click(await button('Добавить путешественника'))
  await user.selectOptions(await screen.findByRole('combobox'), 'a')
  await user.click(await button('Сохранить'))
  await waitFor(() => expect(screen.getAllByRole('checkbox')).toHaveLength(3))
  await user.click(screen.getAllByText('Изменить')[0]!)
  await user.selectOptions(await screen.findByRole('combobox'), 'b')
  await user.click(await button('Сохранить'))
  await screen.findAllByText('Удалить')
  await user.click(screen.getAllByText('Удалить')[0]!)
  await user.click(await button('Подтвердить удаление'))
  expect(await screen.findAllByRole('checkbox')).toHaveLength(2)
  expect(writes.map(r => r.method)).toEqual(['POST', 'PUT', 'DELETE'])
  expect(writes.map(r => r.body)).toEqual(['{"demoProfileId":"a"}', '{"demoProfileId":"b"}', undefined])
  const keys = writes.map(r => new Headers(r.headers).get('Idempotency-Key'))
  expect(keys.every(Boolean)).toBe(true)
  expect(new Set(keys).size).toBe(3)
  expect(fetcher.mock.calls.some(([url]) => url.includes('/orders'))).toBe(false)
})

it('при выходе игнорирует запоздалый ответ первого владельца даже при возврате по ссылке', async () => {
  const user = userEvent.setup()
  const pending = Promise.withResolvers<Response>()
  const fetcher = start('/#/travellers', (path, req) => {
    if (req.method === 'DELETE') return new Response(null, { status: 204 })
    if (path === '/session') return Response.json(owner())
    return pending.promise
  })
  await user.click(await button('Выйти'))
  await waitFor(() => expect(screen.queryByRole('dialog')).toBeNull())
  expect(fetcher.mock.calls.some(([url, req]) => url === '/api/v1/session' && req.method === 'DELETE')).toBe(true)
  await act(async () => {
    pending.resolve(Response.json({ items: [person] }))
    location.hash = '/travellers'
  })
  expect(await button('Войти')).toBeVisible()
  expect(screen.queryByText(/Демо А/)).toBeNull()
})

it('при 409 перечитывает обе сессии без повторной привязки', async () => {
  const user = userEvent.setup()
  const requests = start('/?search#/profile', (path, req) => {
    if (path === '/adventure') return readResponse(form)
    return req.method ? new Response(null, { status: 409 }) : denied()
  })
  await screen.findByText('Войти')
  await waitFor(() => expect(requests).toHaveBeenCalledTimes(2))
  await signIn(user)
  expect(await screen.findByText(/Данные изменились/)).toBeVisible()
  expect(requests.mock.calls.filter(([, req]) => !!req.method)).toHaveLength(1)
  expect(requests.mock.calls.filter(([url]) => url.endsWith('/adventure'))).toHaveLength(2)
  const login = requests.mock.calls.find(([, req]) => req.method === 'POST')![1]
  expect(new Headers(login.headers).has('X-Adventure-Generation')).toBe(false)
  expect(JSON.parse(String(login.body))).not.toHaveProperty('guestRevision')
})

it('сохраняет выбранную поездку при просмотре профиля и продолжает только по явному действию', async () => {
  const user = userEvent.setup()
  let resumed = false
  const requests = start('/?search#/trips/current/trip-01', (path, request) => {
    if (path === '/session') return Response.json(owner())
    if (path === '/adventure') return readResponse(resumed ? trip.adventure : form)
    if (path === '/trips/trip-01/resume' && request.method === 'POST') resumed = true
    return Response.json({ ...trip, orderId: undefined })
  })
  await button('Продолжить поездку')
  await user.click(await button('Профиль'))
  await user.click(await button('Мои поездки'))
  expect(location.hash).toBe('#/trips/current/trip-01')
  expect(resumed).toBe(false)
  await user.click(await button('Продолжить поездку'))
  await waitFor(() => expect(screen.queryByRole('dialog')).toBeNull())
  const writes = requests.mock.calls.filter(([url]) => url.endsWith('/resume'))
  expect(writes).toHaveLength(1)
  const options = writes[0]![1]
  expect(JSON.parse(String(options.body))).toEqual({ expectedAccountId: 'owner', revision: 0 })
  expect(new Headers(options.headers).get('X-Adventure-Generation')).toBe(generation)
  expect(new Headers(options.headers).has('Idempotency-Key')).toBe(true)
})

it('закрывает данные при сбое выхода и позволяет подтвердить отзыв сессии повторно', async () => {
  const user = userEvent.setup()
  let count = 0
  start('/#/profile', (_, req) => req.method === 'DELETE'
    ? new Response(null, { status: ++count === 1 ? 503 : 204 })
    : Response.json(owner()))
  await user.click(await button('Выйти'))
  expect(await screen.findByRole('alert')).toHaveTextContent('Не удалось подтвердить выход')
  expect(screen.queryByText('Владелец')).toBeNull()
  await user.click(await button('Повторить выход'))
  await waitFor(() => expect(screen.queryByRole('dialog')).toBeNull())
  expect(count).toBe(2)
})

it('использует более ранний срок и закрывает профиль на границе без фонового продления', async () => {
  vi.useFakeTimers({ toFake: ['Date', 'setTimeout', 'clearTimeout'] })
  const session = owner()
  expect(deadline(session)).toBe(Date.now() + 30000)
  session.expiresAt = new Date(Date.now() + 5000).toISOString()
  const requests = start('/#/profile', () => Response.json(session))
  await act(async () => { await vi.advanceTimersByTimeAsync(4999) })
  expect(within(screen.getByRole('dialog')).getByText('Владелец')).toBeVisible()
  await act(async () => { await vi.advanceTimersByTimeAsync(1) })
  expect(screen.queryByText('Владелец')).toBeNull()
  expect(screen.getByRole('button', { name: 'Войти' })).toBeVisible()
  expect(requests.mock.calls.map(([url]) => url)).toEqual(['/health', '/api/v1/session'])
  expect(() => segment('..')).toThrow()
})
