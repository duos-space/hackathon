import { act, render, screen, waitFor } from '@testing-library/react'
import userEvent from '@testing-library/user-event'
import { afterEach, expect, it, vi } from 'vitest'
import { App } from '@/App'
import { form, readResponse } from '@/test/adventure'

const guest = () => new Response(null, { status: 401 })
const unavailable = () => new Response(null, { status: 503 })
const person = { travellerId: 'a', demoProfileId: 'a1', displayName: 'Демо А', category: 'adult' }
const other = { ...person, travellerId: 'b', demoProfileId: 'b1', displayName: 'Демо Б' }

function session(role = 'user') {
  const until = new Date(Date.now() + 60_000).toISOString()
  return Response.json({
    accountId: 'demo', offlineBinding: 'current', displayName: 'Демо', role,
    permissions: role === 'manager' ? ['view', 'protected'] : [],
    expiresAt: until, idleExpiresAt: until,
  })
}

function open(path: string, handle: (url: string, request: RequestInit) => Response | Promise<Response>) {
  history.replaceState(null, '', path)
  const fetcher = vi.fn(async (url: string, request: RequestInit) =>
    url === '/health' ? Response.json({ status: 'ok' }) : handle(url.slice('/api/v1'.length), request))
  vi.stubGlobal('fetch', fetcher)
  render(<App />)
  return fetcher
}

afterEach(() => history.replaceState(null, '', '/'))

it.each([
  ['manager', '/trips/current/trip-01'],
  ['supervisor', '/trips/past/trip-01'],
  ['manager', '/travellers'],
  ['manager', '/postcards'],
  ['supervisor', '/trips'],
])('направляет сотрудника %s с прямой ссылки %s в служебный раздел без чтения личных данных', async (role, path) => {
  const calls = open('/#' + path, url => url === '/session' ? session(role) : unavailable())
  expect(await screen.findByRole('link', { name: 'Рабочее место' })).toHaveAttribute('href', '/?staff')
  expect(screen.getByText('Демо')).toBeVisible()
  expect(screen.getByRole('button', { name: 'Выйти' })).toBeEnabled()
  expect(screen.queryByRole('button', { name: 'Мои поездки' })).toBeNull()
  expect(screen.queryByRole('button', { name: 'Путешественники' })).toBeNull()
  expect(screen.queryByRole('button', { name: 'Открытки' })).toBeNull()
  expect(calls.mock.calls.map(([url]) => url).filter(url => url !== '/health')).toEqual(['/api/v1/session'])
})

async function credentials(user: ReturnType<typeof userEvent.setup>, register = false) {
  if (register) await user.click(await screen.findByText('Зарегистрироваться'))
  await user.type(await screen.findByLabelText('Логин'), 'demo')
  await user.type(screen.getByLabelText('Пароль'), 'test-only')
}

it('при занятом логине предлагает другой логин или вход без нового чтения сессии и игры', async () => {
  const user = userEvent.setup()
  const calls = open('/?search#/profile', url => {
    if (url === '/adventure') return readResponse(form)
    if (url === '/accounts') return Response.json({ code: 'key_conflict' }, { status: 409 })
    return guest()
  })
  await credentials(user, true)
  await user.click(screen.getByText('Зарегистрироваться'))
  expect(await screen.findByText(/Логин занят/)).toHaveTextContent(/другой логин или войдите/)
  expect(screen.getByLabelText('Логин')).toHaveValue('demo')
  expect(calls.mock.calls.map(([url]) => url).sort()).toEqual(['/api/v1/accounts', '/api/v1/adventure', '/api/v1/session'])
})

it('при конфликте ревизии регистрации перечитывает игру и вход без повтора команды', async () => {
  const user = userEvent.setup()
  const calls = open('/?search#/profile', url => {
    if (url === '/adventure') return readResponse(form)
    if (url === '/accounts') return Response.json({ code: 'revision_conflict' }, { status: 409 })
    return guest()
  })
  await credentials(user, true)
  await user.click(screen.getByText('Зарегистрироваться'))
  expect(await screen.findByText(/Данные изменились/)).toBeVisible()
  const paths = calls.mock.calls.map(([url]) => url)
  expect(paths.filter(path => path.endsWith('/accounts'))).toHaveLength(1)
  expect(paths.filter(path => path.endsWith('/adventure'))).toHaveLength(2)
  expect(paths.filter(path => path.endsWith('/session'))).toHaveLength(2)
})

it.each([false, true])('при недоступной игре позволяет явно войти без привязки, регистрация %s', async register => {
  const user = userEvent.setup()
  const calls = open('/?search#/travellers', (url, request) => {
    if (url === '/adventure') return unavailable()
    if (url === '/travellers') return Response.json({ items: [] })
    return request.method === 'POST' ? session() : guest()
  })
  await credentials(user, register)
  const action = register ? 'Зарегистрироваться' : 'Войти'
  await user.click(screen.getByRole('button', { name: action + ' без привязки игры' }))
  expect(await screen.findByText('В списке пока никого нет.')).toBeVisible()
  expect(location.hash).toBe('#/travellers')
  const commands = calls.mock.calls.filter(([, request]) => request.method === 'POST')
  expect(commands).toHaveLength(1)
  const [url, request] = commands[0]!
  expect(url).toBe(register ? '/api/v1/accounts' : '/api/v1/session')
  expect(new Headers(request.headers).has('X-Adventure-Generation')).toBe(false)
  expect(JSON.parse(String(request.body))).toEqual({ login: 'demo', password: 'test-only' })
})

it('из диалога входа повторяет только чтение игры и убирает вход без привязки', async () => {
  const user = userEvent.setup()
  const pending = Promise.withResolvers<Response>()
  let reads = 0
  const calls = open('/?search#/profile', url => {
    if (url === '/adventure') return ++reads === 1 ? unavailable() : pending.promise
    return guest()
  })
  const reload = await screen.findByRole('button', { name: 'Обновить данные игры' })
  await user.click(reload)
  expect(screen.queryByText('Войти без привязки игры')).toBeNull()
  await act(async () => { pending.resolve(readResponse(form)) })
  await waitFor(() => expect(screen.getByText('Войти')).toBeEnabled())
  expect(screen.queryByText('Войти без привязки игры')).toBeNull()
  expect(reads).toBe(2)
  expect(calls.mock.calls.some(([, request]) => request.method === 'POST')).toBe(false)
})

it('запоздалое удаление после смены раздела обновляет список и сохраняет новый выбор', async () => {
  const user = userEvent.setup()
  const deletion = Promise.withResolvers<Response>()
  let deleted = false
  open('/#/travellers', (url, request) => {
    if (url.startsWith('/session')) return session()
    if (request.method === 'DELETE') return deletion.promise
    return Response.json({ items: deleted ? [other] : [person, other] })
  })
  await user.click(await screen.findByLabelText(/Демо А/))
  await user.click(screen.getAllByText('Удалить')[0]!)
  await user.click(await screen.findByText('Подтвердить удаление'))
  await user.click(screen.getByText('Профиль', { selector: 'button' }))
  await user.click(screen.getByText('Путешественники', { selector: 'button' }))
  await user.click(await screen.findByLabelText(/Демо Б/))
  await act(async () => {
    deleted = true
    deletion.resolve(new Response(null, { status: 204 }))
  })
  expect(await screen.findByLabelText(/Демо Б/)).toBeChecked()
  expect(screen.queryByLabelText(/Демо А/)).toBeNull()
  expect(screen.getByText('Выбрано путешественников - 1')).toBeVisible()
})

it('открывает личную коллекцию в аккаунте и ведет в поездку выбранного периода', async () => {
  const user = userEvent.setup()
  const calls = open('/#/profile', url => {
    if (url === '/session') return session()
    if (url === '/trips?period=current') return Response.json({ items: [] })
    if (url === '/trips?period=past') return Response.json({ items: [{
      tripId: 'trip-7', stage: 'finished', destination: 'Тула',
      passport: [{ pointId: 't1', title: 'Город за стежком', imagePath: '/postcards/t1.svg' }],
    }] })
    return unavailable()
  })
  await user.click(await screen.findByRole('button', { name: 'Открытки' }))
  expect(location.hash).toBe('#/postcards')
  expect(await screen.findByText('Город за стежком')).toBeVisible()
  expect(calls.mock.calls.filter(([url]) => url.includes('/trips'))).toHaveLength(2)
  await user.click(screen.getByRole('button', { name: /Тула.*Открыть поездку/ }))
  expect(location.hash).toBe('#/trips/past/trip-7')
  expect(await screen.findByRole('button', { name: 'К списку поездок' })).toBeVisible()
})

it('показывает пустую коллекцию по прямой ссылке без поездок', async () => {
  open('/#/postcards', url => url === '/session' ? session() : Response.json({ items: [] }))
  expect(await screen.findByText(/Выполняйте задания/)).toBeVisible()
  expect(screen.getByText(/В прошедших поездках пока нет открыток/)).toBeVisible()
  expect(screen.queryByRole('alert')).toBeNull()
})
