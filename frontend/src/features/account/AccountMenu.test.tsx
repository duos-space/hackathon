import { act, cleanup, fireEvent, render, screen, waitFor, within } from '@testing-library/react'
import userEvent from '@testing-library/user-event'
import { afterEach, expect, it, vi } from 'vitest'
import * as storage from '@/features/offline/storage'
import { App } from '@/App'
import { form, generation, journey, newSessionResponse, readResponse } from '@/test/adventure'
import { deadline, segment } from './client'
import trip from '../../../../docs/api/fixtures/mvp/trip.json'
import itinerary from '../../../../docs/api/fixtures/mvp/itinerary.json'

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

function activeTrip() {
  const response = readResponse(trip.adventure)
  response.headers.set('X-Adventure-Trip', trip.tripId)
  return response
}

function start(path: string, respond: (path: string, request: RequestInit) => Response | Promise<Response>,
  activity: () => Response | Promise<Response> = () => Response.json(owner())) {
  vi.stubGlobal('WebSocket', class {
    onopen?: () => void
    constructor() { queueMicrotask(() => this.onopen?.()) }
    send = vi.fn()
    close = vi.fn()
  })
  window.history.replaceState(null, '', path)
  const fetcher = vi.fn(async (url: string, request: RequestInit) => {
    if (url === '/api/v1/trips/trip-01/position') return Response.json({ ...trip, revision: trip.adventure.revision })
    if (url === '/health') return Response.json({ status: 'ok' })
    if (url === '/api/v1/session/activity') return activity()
    return respond(url.replace('/api/v1', ''), request)
  })
  vi.stubGlobal('fetch', fetcher)
  render(<App />)
  return fetcher
}
afterEach(() => {
  vi.restoreAllMocks()
  localStorage.clear()
  sessionStorage.clear()
  window.history.replaceState(null, '', '/')
})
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

it.each([true, false])('блокирует форму до проверки владельца, смена аккаунта %s', async changed => {
  const user = userEvent.setup()
  const check = Promise.withResolvers<Response>()
  const activity = Promise.withResolvers<Response>()
  let checking = false
  const requests = start('/#/travellers', (path, req) => {
    if (path === '/session') return checking ? check.promise : Response.json(owner())
    if (path === '/checkout') return Response.json({ profiles: [person] })
    return Response.json(req.method ? person : { items: [] })
  }, () => checking ? activity.promise : Response.json(owner()))
  await user.click(await button('Добавить путешественника'))
  await user.selectOptions(await screen.findByRole('combobox'), 'a')
  const save = await button('Сохранить')
  checking = true
  act(() => { document.dispatchEvent(new Event('visibilitychange')) })
  expect(save).toBeDisabled()
  await user.click(save)
  fireEvent.submit(save.closest('form')!)
  const writes = () => requests.mock.calls.filter(([url, req]) => url.endsWith('/travellers') && req.method)
  expect(writes()).toHaveLength(0)
  const next = changed ? { ...owner(), accountId: 'other', offlineBinding: 'new' } : owner()
  await act(async () => { check.resolve(Response.json(next)) })
  if (changed) {
    expect(screen.queryByRole('combobox')).toBeNull()
    expect(await button('Добавить путешественника')).toBeEnabled()
  } else {
    expect(save).toBeEnabled()
    expect(screen.getByRole('combobox')).toHaveValue('a')
  }
  await act(async () => { activity.resolve(Response.json(owner())) })
  expect(writes()).toHaveLength(0)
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
    if (path === '/adventure') return resumed ? activeTrip() : readResponse(form)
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

it.each([
  { changed: false, checkFirst: true },
  { changed: false, checkFirst: false },
  { changed: true, checkFirst: true },
  { changed: true, checkFirst: false },
])('возврат во вкладку во время продолжения поездки, смена владельца $changed, сначала проверка $checkFirst',
  async ({ changed, checkFirst }) => {
    const user = userEvent.setup()
    const check = Promise.withResolvers<Response>()
    const resume = Promise.withResolvers<Response>()
    let checks = 0
    let reads = 0
    const requests = start('/?search#/trips/current/trip-01', path => {
      if (path === '/session') return ++checks === 1 ? Response.json(owner()) : check.promise
      if (path === '/adventure') return ++reads === 1 || changed ? readResponse(form) : activeTrip()
      if (path.endsWith('/resume')) return resume.promise
      if (changed && checks > 1) return new Response(null, { status: 403 })
      return Response.json({ ...trip, orderId: undefined })
    })
    const submit = await button('Продолжить поездку')
    await user.click(submit)
    await act(async () => { document.dispatchEvent(new Event('visibilitychange')) })
    expect(checks).toBe(2)
    const finishCheck = () => check.resolve(Response.json(changed
      ? { ...owner(), accountId: 'other', offlineBinding: 'new' } : owner()))
    const finishResume = () => resume.resolve(Response.json(trip))
    await act(async () => { if (checkFirst) finishCheck(); else finishResume() })
    if (!checkFirst || !changed) {
      expect(submit).toBeDisabled()
      expect(reads).toBe(1)
    }
    await act(async () => { if (checkFirst) finishResume(); else finishCheck() })
    await waitFor(() => expect(reads).toBe(2))
    if (changed) {
      expect(await screen.findByText(/Не удалось открыть поездки/)).toBeVisible()
      expect(within(screen.getByRole('dialog')).queryByText('Ярославль')).toBeNull()
    } else {
      await waitFor(() => expect(screen.queryByRole('dialog')).toBeNull())
      expect(location.hash).toBe('')
    }
    expect(requests.mock.calls.filter(([url]) => url.endsWith('/resume'))).toHaveLength(1)
  })

it.each([
  [null, false], [0, false], [999, false], [1000, false], [1100, false], [1100, true],
] as const)('сохраняет продление при продолжении поездки, задержка GET в мс %s, сначала resume %s', async (delay, resumeFirst) => {
  vi.useFakeTimers({ toFake: ['Date', 'setTimeout', 'clearTimeout'] })
  const session = owner()
  const resume = Promise.withResolvers<Response>()
  const activity = Promise.withResolvers<Response>()
  const check = Promise.withResolvers<Response>()
  let checks = 0
  const requests = start('/?search#/trips/current/trip-01', path => {
    if (path === '/session') return ++checks === 1 ? Response.json(session) : check.promise
    if (path === '/adventure') return readResponse(form)
    if (path.endsWith('/resume')) return resume.promise
    return Response.json({ ...trip, orderId: undefined })
  }, () => activity.promise)
  await act(async () => { await vi.advanceTimersByTimeAsync(29000) })
  const submit = screen.getByRole('button', { name: 'Продолжить поездку' })
  fireEvent.click(submit)
  const command = requests.mock.calls.find(([url]) => url.endsWith('/resume'))![1]
  if (delay !== null) act(() => { document.dispatchEvent(new Event('visibilitychange')) })
  await act(async () => {
    activity.resolve(Response.json({ ...session, idleExpiresAt: new Date(Date.now() + 30000).toISOString() }))
  })
  const finishResume = () => act(async () => { resume.resolve(Response.json(trip)) })
  if (resumeFirst) await finishResume()
  if (delay !== null) {
    await act(async () => { await vi.advanceTimersByTimeAsync(delay) })
    expect(screen.getByRole('dialog')).toBeVisible()
    expect(submit).toBeDisabled()
    await act(async () => { check.resolve(Response.json(session)) })
  }
  const elapsed = Math.max(1000, delay ?? 0)
  await act(async () => { await vi.advanceTimersByTimeAsync(elapsed - (delay ?? 0)) })
  expect(command.signal?.aborted).toBe(false)
  expect(screen.queryByLabelText('Логин')).toBeNull()
  if (!resumeFirst) {
    expect(submit).toBeDisabled()
    await finishResume()
  }
  expect(requests.mock.calls.filter(([url]) => url.endsWith('/resume'))).toHaveLength(1)
  expect(screen.queryByRole('dialog')).toBeNull()
  await act(async () => { await vi.advanceTimersByTimeAsync(30000 - elapsed) })
  expect(screen.getByText(/Срок входа истек/)).toBeVisible()
})

it.each(['401', 'другая привязка', 'абсолютный срок'])('закрывает доступ после продления, причина - %s', async reason => {
  vi.useFakeTimers({ toFake: ['Date', 'setTimeout', 'clearTimeout'] })
  const session = owner()
  const check = Promise.withResolvers<Response>()
  const activity = Promise.withResolvers<Response>()
  let reads = 0
  start('/#/profile', () => ++reads === 1 ? Response.json(session) : check.promise, () => activity.promise)
  await act(async () => { await vi.advanceTimersByTimeAsync(29000) })
  fireEvent.click(screen.getByRole('button', { name: 'Профиль' }))
  act(() => { document.dispatchEvent(new Event('visibilitychange')) })
  await act(async () => { activity.resolve(Response.json({ ...session, idleExpiresAt: session.expiresAt })) })
  await act(async () => { await vi.advanceTimersByTimeAsync(1000) })
  expect(screen.getByText('Владелец')).toBeVisible()
  await act(async () => {
    if (reason === '401') check.resolve(denied())
    else if (reason === 'другая привязка') check.resolve(Response.json({ ...session, offlineBinding: 'other' }))
    else check.resolve(Response.json({ ...session, expiresAt: session.idleExpiresAt }))
  })
  expect(screen.queryByText('Владелец')).toBeNull()
  expect(screen.getByLabelText('Логин')).toBeVisible()
})

it('после 401 и 503 дает перечитать игру в диалоге без автоматической команды продолжения', async () => {
  const user = userEvent.setup()
  let reads = 0
  const attempts: RequestInit[] = []
  const url = '/?search#/trips/current/trip-01'
  start(url, (path, req) => {
    if (path === '/session') return Response.json(owner())
    if (path === '/adventure') {
      reads++
      if (reads === 1) return readResponse(form)
      if (reads === 2) return new Response(null, { status: 503 })
      return reads === 3 ? newSessionResponse() : readResponse(trip.adventure, 'b'.repeat(43))
    }
    if (path.endsWith('/resume')) {
      attempts.push(req)
      return attempts.length === 1
        ? Response.json({ code: 'session_required' }, { status: 401 }) : Response.json(trip)
    }
    return Response.json({ ...trip, orderId: undefined })
  })
  await user.click(await button('Продолжить поездку'))
  const dialog = within(screen.getByRole('dialog'))
  await user.click(await dialog.findByRole('button', { name: 'Обновить данные игры' }))
  const submit = await dialog.findByRole('button', { name: 'Продолжить поездку' })
  expect(location.pathname + location.search + location.hash).toBe(url)
  expect(reads).toBe(3)
  expect(attempts).toHaveLength(1)
  await user.click(submit)
  expect(attempts).toHaveLength(2)
  expect(new Headers(attempts[1]!.headers).get('X-Adventure-Generation')).toBe('b'.repeat(43))
})

it('при потере игровой cookie сохраняет раздел и продолжает с новой версией только по второму нажатию', async () => {
  const user = userEvent.setup()
  let reads = 0
  const attempts: RequestInit[] = []
  const requests = start('/?search#/trips/current/trip-01', (path, req) => {
    if (path === '/session') return Response.json(owner())
    if (path === '/adventure') return ++reads === 1 ? readResponse(journey('revealed')) : newSessionResponse()
    if (path.endsWith('/resume')) {
      attempts.push(req)
      return attempts.length === 1
        ? Response.json({ code: 'session_required' }, { status: 401 }) : Response.json(trip)
    }
    return Response.json({ ...trip, orderId: undefined })
  })
  await user.click(await button('Продолжить поездку'))
  expect(await screen.findByRole('alert')).toHaveTextContent('Продолжите поездку еще раз')
  expect(screen.queryByLabelText('Логин')).toBeNull()
  expect(location.hash).toBe('#/trips/current/trip-01')
  expect(requests.mock.calls.filter(([url]) => url.endsWith('/session'))).toHaveLength(2)
  expect(reads).toBe(2)
  expect(attempts).toHaveLength(1)
  await user.click(await button('Продолжить поездку'))
  expect(attempts).toHaveLength(2)
  expect(new Headers(attempts[1]!.headers).get('X-Adventure-Generation')).toBe('b'.repeat(43))
  expect(JSON.parse(String(attempts[1]!.body))).toEqual({ revision: 0, expectedAccountId: 'owner' })
})

it.each(['login_required', 'session_required'])('закрывает личное при потере аккаунта и ответе %s', async code => {
  const user = userEvent.setup()
  let checks = 0
  start('/?search#/trips/current/trip-01', path => {
    if (path === '/session') return ++checks === 1 ? Response.json(owner()) : denied()
    if (path === '/adventure') return readResponse(form)
    if (path.endsWith('/resume')) return Response.json({ code }, { status: 401 })
    return Response.json({ ...trip, orderId: undefined })
  })
  await user.click(await button('Продолжить поездку'))
  expect(await screen.findByLabelText('Логин')).toBeVisible()
  expect(within(screen.getByRole('dialog')).queryByText('Ярославль')).toBeNull()
  expect(checks).toBe(code === 'login_required' ? 1 : 2)
})

it.each(['до', 'после'])('дает повторить выход из игры при закрытии диалога %s ответа 503', async when => {
  const user = userEvent.setup()
  const failure = Promise.withResolvers<Response>()
  let count = 0
  let reads = 0
  start('/?search#/profile', (path, req) => {
    if (req.method === 'DELETE') return ++count === 1 ? failure.promise : new Response(null, { status: 204 })
    if (path === '/session') return Response.json(owner())
    if (path === '/adventure/itinerary?revision=2') return Response.json(itinerary)
    if (path !== '/adventure') throw new Error('Неожиданный запрос ' + path)
    return ++reads === 1 ? readResponse(journey('revealed')) : newSessionResponse()
  })
  await screen.findByText('Ярославль')
  await user.click(await button('Выйти'))
  if (when === 'до') await user.keyboard('{Escape}')
  await act(async () => { failure.resolve(new Response(null, { status: 503 })) })
  if (when === 'после') await user.keyboard('{Escape}')
  expect(screen.queryByRole('dialog')).toBeNull()
  expect(screen.queryByText('Ярославль')).toBeNull()
  expect(screen.queryByText(/Загружаем условия/)).toBeNull()
  expect(screen.getByRole('alert')).toHaveTextContent('Не удалось подтвердить выход')
  expect(reads).toBe(1)
  await user.click(await button('Повторить выход'))
  expect(await button('Заполнить демоанкету')).toBeVisible()
  expect(count).toBe(2)
  expect(reads).toBe(2)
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

it('сохраняет продление входа в старой игре после закрытия профиля до абсолютного срока', async () => {
  vi.useFakeTimers({ toFake: ['Date', 'setTimeout', 'clearTimeout'] })
  const session = { ...owner(), tripId: trip.tripId }
  const adventure = journey('revealed')
  const requests = start('/?search', path => {
    if (path === '/session') return Response.json(session)
    if (path === '/adventure') return readResponse(adventure)
    if (path.startsWith('/adventure/itinerary')) return Response.json({ code: 'action_unavailable' }, { status: 409 })
    if (path === '/trips/' + trip.tripId) return Response.json({
      tripId: trip.tripId, routeVersion: 'winter', gameOnly: true, adventure,
    })
    return denied()
  }, () => Response.json({ ...session, idleExpiresAt: session.expiresAt }))
  await act(async () => { await vi.advanceTimersByTimeAsync(29000) })
  expect(screen.getByRole('button', { name: 'Начать игру' })).toBeEnabled()
  await act(async () => { fireEvent.click(screen.getByRole('button', { name: 'Аккаунт' })) })
  await act(async () => { await vi.advanceTimersByTimeAsync(1100) })
  expect(screen.getByText('Владелец')).toBeVisible()
  await act(async () => { fireEvent.click(screen.getByRole('button', { name: 'Вернуться в игру' })) })
  expect(screen.queryByText(/Время входа истекло/)).toBeNull()
  expect(screen.getByRole('button', { name: 'Начать игру' })).toBeEnabled()
  expect(requests.mock.calls.filter(([url]) => url === '/api/v1/adventure')).toHaveLength(1)
  await act(async () => { await vi.advanceTimersByTimeAsync(29900) })
  expect(screen.getByText(/Срок входа истек/)).toBeVisible()
  expect(screen.queryByText('Начать игру')).toBeNull()
})

it.each(['другая привязка', '401', 'нет сети'])('при проверке входа отзывает копию только при потере доступа - %s', async reason => {
  const clear = vi.spyOn(storage, 'clearCopy').mockResolvedValue()
  let initial = true
  start('/#/profile', () => {
    if (initial) return Response.json(owner())
    if (reason === 'нет сети') throw new TypeError()
    if (reason === '401') return denied()
    return Response.json({ ...owner(), offlineBinding: 'other', displayName: 'Другой' })
  })
  expect(await screen.findByText('Владелец')).toBeVisible()
  initial = false
  await act(async () => { document.dispatchEvent(new Event('visibilitychange')) })
  expect(screen.queryByText('Владелец')).toBeNull()
  expect(clear).toHaveBeenCalledTimes(reason === 'нет сети' ? 0 : 1)
})

it.each(['вход', 'регистрация'])('сохраняет профиль при запоздалом 401 гостевого оформления, %s', async mode => {
  const user = userEvent.setup()
  const guest = Promise.withResolvers<Response>()
  const reload = Promise.withResolvers<Response>()
  const adventure = journey('revealed')
  const session = { ...owner(), tripId: trip.tripId }
  let signedIn = false
  let reads = 0
  let guestCheck: AbortSignal | null | undefined
  start('/?search#/profile', (path, req) => {
    if (path === '/adventure') return ++reads === 1 ? readResponse(adventure) : reload.promise
    if (path.startsWith('/adventure/itinerary')) return Response.json(itinerary)
    if (path === '/trips/' + trip.tripId) return Response.json({ ...trip, adventure, orderId: undefined })
    if (req.method === 'POST' && path === (mode === 'вход' ? '/session' : '/accounts')) signedIn = true
    if (signedIn) return Response.json(session)
    if (path === '/session' && req.method === 'GET') {
      guestCheck = req.signal
      return guest.promise
    }
    return denied()
  })
  await waitFor(() => expect(guestCheck).toBeDefined())
  if (mode === 'регистрация') await user.click(await button('Зарегистрироваться'))
  await user.type(await screen.findByLabelText('Логин'), 'demo')
  await user.type(screen.getByLabelText('Пароль'), 'test-only')
  await user.click(await button(mode === 'вход' ? 'Войти' : 'Зарегистрироваться'))
  expect(await screen.findByText('Владелец')).toBeVisible()
  expect(reads).toBe(2)
  await act(async () => { guest.resolve(Response.json({ code: 'login_required' }, { status: 401 })) })
  await act(async () => { reload.resolve(readResponse(adventure)) })
  expect(screen.queryByText(/Срок входа истек/)).toBeNull()
  expect(guestCheck?.aborted).toBe(true)
  expect(screen.getByText('Владелец')).toBeVisible()
  await user.click(await button('Вернуться в игру'))
  expect(screen.getByRole('heading', { name: adventure.route.destination })).toBeVisible()
  expect(reads).toBe(2)
})

it('закрывает профиль при 401 проверки оформления для действующего входа', async () => {
  const check = Promise.withResolvers<Response>()
  let expired = false
  const calls = start('/?search#/profile', (path, req) => {
    if (path === '/adventure') return readResponse(expired ? form : journey('revealed'))
    if (path.startsWith('/adventure/itinerary')) return Response.json(itinerary)
    return req.method === 'GET' ? check.promise : Response.json(owner())
  })
  expect(await screen.findByText('Владелец')).toBeVisible()
  await waitFor(() => expect(calls).toHaveBeenCalledWith('/api/v1/session', expect.objectContaining({ method: 'GET' })))
  expired = true
  await act(async () => { check.resolve(denied()) })
  expect(await screen.findByText(/Срок входа истек/)).toBeVisible()
  expect(screen.queryByText('Владелец')).toBeNull()
})

it.each(['до', 'после'])('блокирует офлайн-раздел при закрытии аккаунта %s ответа 503 на выход', async when => {
  const user = userEvent.setup()
  const failure = Promise.withResolvers<Response>()
  const clear = vi.spyOn(storage, 'clearCopy').mockResolvedValue()
  let attempts = 0
  const calls = start('/?offline#/profile', (path, req) => {
    if (req.method === 'DELETE') return ++attempts === 1 ? failure.promise : new Response(null, { status: 204 })
    if (path === '/session') return attempts < 2 ? Response.json(owner()) : denied()
    return Response.json({ items: [] })
  })
  await user.click(await button('Выйти'))
  if (when === 'до') await user.keyboard('{Escape}')
  expect(screen.getByText(/Завершаем сеанс/)).toBeVisible()
  await act(async () => { failure.resolve(new Response(null, { status: 503 })) })
  if (when === 'после') await user.keyboard('{Escape}')
  expect(screen.queryByRole('dialog')).toBeNull()
  expect(clear).toHaveBeenCalled()
  const count = calls.mock.calls.length
  await act(async () => { window.dispatchEvent(new Event('online')) })
  expect(calls.mock.calls).toHaveLength(count)
  expect(screen.queryByText('Проверить связь')).toBeNull()
  expect(screen.queryByText('Выбрать поездку')).toBeNull()
  expect(screen.getByRole('alert')).toHaveTextContent('Не удалось подтвердить выход')
  await user.click(await button('Повторить выход'))
  expect(await screen.findByRole('heading', { name: 'Поездка без интернета' })).toBeVisible()
  expect(attempts).toBe(2)
  expect(calls.mock.calls.some(([url]) => url.includes('/trips'))).toBe(false)
})

it('блокирует офлайн-раздел после возврата из кеша страницы с незавершенным выходом', async () => {
  const user = userEvent.setup()
  vi.spyOn(storage, 'clearCopy').mockResolvedValue()
  const pending = Promise.withResolvers<Response>()
  const calls = start('/?offline#/profile', (_, req) =>
    req.method === 'DELETE' ? pending.promise : Response.json(owner()))
  await user.click(await button('Выйти'))
  await user.keyboard('{Escape}')
  const count = calls.mock.calls.length
  await act(async () => {
    window.dispatchEvent(new PageTransitionEvent('pagehide', { persisted: true }))
    window.dispatchEvent(new PageTransitionEvent('pageshow', { persisted: true }))
    pending.resolve(new Response(null, { status: 503 }))
  })
  expect(calls.mock.calls).toHaveLength(count)
  expect(screen.getByRole('button', { name: 'Повторить выход' })).toBeVisible()
})

it.each([false, true])('продолжает поездку после запуска без сети, первый GET игры вернул 503 - %s', async fail => {
  const user = userEvent.setup()
  const network = vi.spyOn(navigator, 'onLine', 'get').mockReturnValue(false)
  let reads = 0
  const commands: RequestInit[] = []
  start('/?search#/trips/current/trip-01', (path, req) => {
    if (!navigator.onLine) throw new TypeError('offline')
    if (path === '/session') return Response.json(owner())
    if (path === '/adventure') {
      reads++
      if (fail && reads === 1) return new Response(null, { status: 503 })
      return commands.length ? activeTrip() : readResponse(form)
    }
    if (path.endsWith('/resume')) commands.push(req)
    return Response.json({ ...trip, orderId: undefined })
  })
  const verify = await button('Проверить вход')
  network.mockReturnValue(true)
  await act(async () => { window.dispatchEvent(new Event('online')) })
  await user.click(verify)
  const submit = await button('Продолжить поездку')
  expect(commands).toHaveLength(0)
  expect(reads).toBe(0)
  await user.click(submit)
  if (fail) {
    await user.click(await button('Обновить данные игры'))
    expect(location.hash).toBe('#/trips/current/trip-01')
    expect(commands).toHaveLength(0)
    await user.click(await button('Продолжить поездку'))
  }
  expect(await screen.findByRole('heading', { name: 'Поездка идет' })).toBeVisible()
  expect(screen.queryByRole('dialog')).toBeNull()
  expect(screen.queryByText('Поездка без интернета', { selector: 'h1' })).toBeNull()
  expect(reads).toBe(fail ? 3 : 2)
  expect(commands).toHaveLength(1)
  expect(JSON.parse(String(commands[0]!.body))).toEqual({ expectedAccountId: 'owner', revision: 0 })
  expect(new Headers(commands[0]!.headers).get('X-Adventure-Generation')).toBe(generation)
})

it('запоздалый отказ при первом чтении профиля не удаляет копию нового входа', async () => {
  const pending = Promise.withResolvers<Response>()
  const clear = vi.spyOn(storage, 'clearCopy').mockResolvedValue()
  const requests = start('/#/profile', () => pending.promise)
  await waitFor(() => expect(requests.mock.calls.some(([url]) => url === '/api/v1/session')).toBe(true))
  const next = storage.ownerKey({ ...owner(), offlineBinding: 'next' }) + '2:revision'
  localStorage.setItem(storage.marker, next)
  await act(async () => { pending.resolve(denied()) })
  expect(storage.copyRevision()).toBe(next)
  expect(clear).not.toHaveBeenCalled()
})

it.each(['401', 'другая привязка', 'прежняя привязка'])('проверяет копию после сбоя первого чтения входа - %s', async scenario => {
  const session = owner()
  const saved = storage.ownerKey(session) + '1:version'
  localStorage.setItem(storage.marker, saved)
  vi.spyOn(storage, 'readCopy').mockResolvedValue(undefined)
  vi.spyOn(storage, 'clearCopy').mockImplementation(async () => localStorage.removeItem(storage.marker))
  let online = false
  start('/?offline#/profile', () => {
    if (!online) throw new TypeError('offline')
    if (scenario === '401') return denied()
    return Response.json(scenario === 'другая привязка' ? { ...session, offlineBinding: 'next' } : session)
  })
  const verify = await button('Проверить вход')
  await screen.findByText('Проверить связь')
  expect(storage.copyRevision()).toBe(saved)
  online = true
  await act(async () => { fireEvent.click(verify) })
  expect(storage.copyRevision()).toBe(scenario === 'прежняя привязка' ? saved : null)
  if (scenario !== '401') expect(screen.getByText('Владелец')).toBeVisible()
})

it.each(['401', 'другая привязка'])('закрывает открытый профиль при потере доступа во время синхронизации копии - %s', async reason => {
  vi.spyOn(storage, 'clearCopy').mockResolvedValue()
  let expired = false
  start('/?offline#/profile', () => {
    if (!expired) return Response.json(owner())
    return reason === '401' ? denied() : Response.json({ ...owner(), offlineBinding: 'other', accountId: 'new' })
  })
  await screen.findByText('Владелец')
  await screen.findByText('Выбрать поездку')
  expired = true
  await act(async () => { window.dispatchEvent(new Event('online')) })
  await waitFor(() => expect(screen.queryByText('Владелец')).toBeNull())
  expect(screen.getByLabelText('Логин')).toBeVisible()
})

it.each(['повтор', 'смена входа', 'отозван'])('сохраняет запрет на восстановление после сбоя выхода и перезагрузки - %s', async scenario => {
  let attempts = 0
  let reloaded = false
  const user = userEvent.setup()
  const requests = start('/#/profile', (_, req) => {
    if (req.method === 'DELETE') return new Response(null, { status: ++attempts === 1 ? 503 : 204 })
    if (reloaded && scenario === 'смена входа') return Response.json({ ...owner(), offlineBinding: 'new', displayName: 'Новый' })
    if (reloaded && scenario === 'отозван') return denied()
    return Response.json(owner())
  })
  await user.click(await button('Выйти'))
  await button('Повторить выход')
  cleanup()
  reloaded = true
  requests.mockClear()
  await act(async () => { render(<App />) })
  expect(screen.queryByText('Владелец')).toBeNull()
  if (scenario === 'повтор') {
    expect(requests.mock.calls.some(([url]) => url === '/health')).toBe(false)
    await user.click(await button('Повторить выход'))
    await waitFor(() => expect(screen.queryByRole('dialog')).toBeNull())
    expect(attempts).toBe(2)
  } else {
    if (scenario === 'смена входа') expect(await screen.findByText('Новый')).toBeVisible()
    else expect(await screen.findByLabelText('Логин')).toBeVisible()
    expect(attempts).toBe(1)
  }
})

it.each([true, false])('после истечения входа предлагает прежнюю поездку только тому же владельцу - %s', async same => {
  const user = userEvent.setup()
  let expired = false
  const requests = start('/?search', (path, req) => {
    if (path === '/session' && req.method === 'POST') return Response.json({
      ...owner(), offlineBinding: 'next', accountId: same ? 'owner' : 'other',
    })
    if (path === '/session') return expired ? denied() : Response.json({ ...owner(), tripId: trip.tripId })
    if (path === '/adventure') return expired ? newSessionResponse() : activeTrip()
    return Response.json({ ...trip, orderId: undefined })
  })
  await screen.findByText('Поездка идет')
  expect(requests.mock.calls.filter(([url]) => url.startsWith('/api/v1/trips/')).map(([url]) => url))
    .toEqual(['/api/v1/trips/trip-01', '/api/v1/trips/trip-01/position'])
  requests.mockClear()
  expired = true
  await act(async () => { document.dispatchEvent(new Event('visibilitychange')) })
  await signIn(user)
  if (same) expect(await button('Продолжить поездку')).toBeVisible()
  else expect(await screen.findByText('Владелец')).toBeVisible()
  expect(requests.mock.calls.filter(([url]) => url.startsWith('/api/v1/trips/')).map(([url]) => url))
    .toEqual(same ? ['/api/v1/trips/trip-01'] : [])
  expect(requests.mock.calls.some(([url]) => url.endsWith('/resume'))).toBe(false)
})

it('повтор неподтвержденного выхода не отзывает новый вход из другой вкладки', async () => {
  const user = userEvent.setup()
  let deletes = 0
  let replacement = false
  start('/#/profile', (_, request) => {
    if (request.method === 'DELETE') {
      deletes++
      return new Response(null, { status: 503 })
    }
    return Response.json(replacement ? { ...owner(), displayName: 'Другой', offlineBinding: 'other' } : owner())
  })
  await user.click(await button('Выйти'))
  const retry = await button('Повторить выход')
  replacement = true
  await user.click(retry)
  expect(deletes).toBe(1)
  expect(await screen.findByText('Другой')).toBeVisible()
})

it('отзывает прежнюю копию при входе без канала вкладок после сбоя сети', async () => {
  vi.stubGlobal('BroadcastChannel', undefined)
  localStorage.setItem(storage.marker, storage.ownerKey(owner()) + '1:version')
  vi.spyOn(storage, 'readCopy').mockResolvedValue(undefined)
  vi.spyOn(storage, 'clearCopy').mockImplementation(async () => localStorage.removeItem(storage.marker))
  start('/?offline#/profile', (_, request) => {
    if (request.method === 'POST') return Response.json({ ...owner(), offlineBinding: 'next' })
    throw new TypeError('offline')
  })
  await button('Проверить вход')
  await signIn(userEvent.setup())
  expect(await screen.findByText('Владелец')).toBeVisible()
  expect(storage.copyRevision()).toBeNull()
})

it('не открывает профиль по ответу входа с недопустимым идентификатором поездки', async () => {
  start('/#/profile', () => Response.json({ ...owner(), tripId: '..' }))
  await waitFor(() => expect(screen.queryByText('Проверяем данные…')).toBeNull())
  expect(screen.queryByText('Владелец')).toBeNull()
  expect(screen.getByLabelText('Логин')).toBeVisible()
})
