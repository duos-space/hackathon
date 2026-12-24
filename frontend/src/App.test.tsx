import { guestFetch } from '@/test/guest'
import { act, render, screen } from '@testing-library/react'
import userEvent from '@testing-library/user-event'
import { expect, it, vi } from 'vitest'
import { App } from './App'

const ready = () => Response.json({ status: 'ok' })

it('служебный адрес не запускает игру и личный кабинет до проверки служебного доступа', async ({ onTestFinished }) => {
  const binding = { accountId: 'staff', offlineBinding: 'staff-session' }
  const expiresAt = new Date(Date.now() + 60_000).toISOString()
  const request = vi.fn<typeof fetch>().mockResolvedValue(Response.json({
    ...binding, expiresAt, idleExpiresAt: expiresAt, displayName: 'Демо', role: 'manager', permissions: [],
  }))
  const socket = { close: vi.fn(), onmessage: undefined as undefined | ((event: MessageEvent) => void) }
  vi.stubGlobal('WebSocket', class { constructor() { return socket } })
  vi.stubGlobal('fetch', request)
  history.replaceState(null, '', '/?staff&search#/trips')
  onTestFinished(() => history.replaceState(null, '', '/'))
  await act(async () => { render(<App />) })
  expect(request).not.toHaveBeenCalled()
  await act(async () => { socket.onmessage?.(new MessageEvent('message', {
    data: JSON.stringify({ type: 'active', ...binding }),
  })) })
  expect(request).toHaveBeenCalledExactlyOnceWith('/api/v1/session', expect.objectContaining({ method: 'GET' }))
  expect(screen.getByText(/Нет права на просмотр/)).toBeVisible()
  expect(screen.queryByRole('button', { name: 'Аккаунт' })).toBeNull()
})

it('проверяет готовность без создания игровой сессии', async () => {
  const request = vi.fn().mockResolvedValue(ready())
  guestFetch(request)
  render(<App />)

  expect(screen.getByRole('status')).toHaveTextContent('Проверяем связь')
  expect(request).toHaveBeenCalledExactlyOnceWith(
    '/health',
    expect.objectContaining({ cache: 'no-store', signal: expect.any(AbortSignal) }),
  )
  expect(await screen.findByRole('heading', { name: /^Поездка с\sсюрпризом$/ })).toBeVisible()
  expect(screen.getByRole('status')).toHaveTextContent(/конверт.*открытки/)
  expect(screen.getByRole('link', { name: 'Начать приключение' })).toHaveAttribute('href', '?search')
  expect(screen.queryByRole('alert')).not.toBeInTheDocument()
})

it.each([
  ['недоступность прокси', () => new Response(null, { status: 502 })],
  ['недоступность сервера', () => Response.json({ status: 'ok' }, { status: 503 })],
  ['подмену ответа страницей', () => new Response('<html>Ошибка</html>')],
  ['неизвестный статус', () => Response.json({ status: 'unavailable' })],
  ['пустое значение', () => Response.json(null)],
])('предлагает повторить проверку при ошибке сервиса (%s)', async (_, response) => {
  guestFetch(vi.fn().mockImplementation(response))
  render(<App />)

  expect(await screen.findByRole('alert')).toHaveTextContent('Сервис временно недоступен')
  expect(screen.queryByRole('link', { name: 'Начать приключение' })).toBeNull()
  expect(screen.getByRole('button', { name: 'Попробовать снова' })).toBeEnabled()
})

it('обновляет результат при потере и восстановлении готовности сервиса', async () => {
  const user = userEvent.setup()
  const request = vi.fn()
    .mockResolvedValueOnce(ready())
    .mockResolvedValueOnce(Response.json({ code: 'unavailable', message: 'Ошибка' }, { status: 503 }))
    .mockResolvedValueOnce(ready())
  guestFetch(request)
  render(<App />)

  await user.click(await screen.findByRole('button', { name: 'Проверить связь' }))
  expect(await screen.findByRole('alert')).toHaveTextContent('Сервис временно недоступен')
  expect(screen.queryByText('Поездка с сюрпризом')).not.toBeInTheDocument()
  await user.click(screen.getByRole('button', { name: 'Попробовать снова' }))
  expect(await screen.findByText('Поездка с сюрпризом')).toBeVisible()
  expect(screen.queryByRole('alert')).not.toBeInTheDocument()
  expect(request).toHaveBeenCalledTimes(3)
})

it('повторяет запрос с клавиатуры один раз и сохраняет фокус', async () => {
  const user = userEvent.setup()
  const pending = Promise.withResolvers<Response>()
  const request = vi.fn().mockRejectedValueOnce(new TypeError()).mockReturnValueOnce(pending.promise)
  guestFetch(request)
  render(<App />)
  const retry = await screen.findByRole('button', { name: 'Попробовать снова' })
  expect(screen.getByRole('alert')).toHaveTextContent('Не удалось подключиться')
  expect(retry).toBeEnabled()

  await user.tab()
  expect(screen.getByRole('link', { name: /на главную/ })).toHaveFocus()
  await user.tab()
  await user.tab()
  expect(screen.getByRole('button', { name: 'Аккаунт' })).toHaveFocus()
  await user.tab()
  expect(retry).toHaveFocus()
  await user.keyboard('{Enter}{Enter}')
  expect(request).toHaveBeenCalledTimes(2)
  expect(retry).toHaveAttribute('aria-disabled', 'true')
  expect(screen.getByRole('status')).toHaveTextContent('Проверяем связь')

  pending.resolve(ready())
  expect(await screen.findByText('Поездка с сюрпризом')).toBeVisible()
  expect(retry).toHaveFocus()
  expect(screen.queryByRole('alert')).not.toBeInTheDocument()
})

it('прерывает зависший запрос и предлагает повтор', async () => {
  vi.useFakeTimers()
  guestFetch(vi.fn<typeof fetch>((_, { signal } = {}) =>
    new Promise<Response>((_, reject) => signal?.addEventListener('abort', () => reject(signal.reason))),
  ))
  render(<App />)
  await act(() => vi.advanceTimersByTimeAsync(7_999))
  expect(screen.getByRole('status')).toHaveTextContent('Проверяем связь')
  await act(() => vi.advanceTimersByTimeAsync(1))
  expect(screen.getByRole('alert')).toHaveTextContent('Не удалось подключиться')
  expect(screen.getByRole('button', { name: 'Попробовать снова' })).toBeEnabled()
})

it('отменяет проверку при уходе с экрана', () => {
  const request = vi.fn().mockReturnValue(new Promise(() => {}))
  guestFetch(request)
  const { unmount } = render(<App />)
  unmount()
  expect(request.mock.calls[0]?.[1].signal.aborted).toBe(true)
})

it('открывает правила с клавиатуры и возвращает фокус после Escape', async () => {
  const user = userEvent.setup()
  guestFetch(vi.fn().mockResolvedValue(ready()))
  render(<App />)
  await user.tab()
  expect(screen.getByRole('link', { name: /на главную/ })).toHaveAttribute('href', '/')
  await user.tab()
  const help = screen.getByRole('button', { name: 'Об игре' })
  expect(help).toHaveFocus()
  await user.keyboard('{Enter}')
  expect(screen.getByRole('dialog', { name: 'Как играть' })).toBeVisible()
  await user.keyboard('{Escape}')
  expect(screen.queryByRole('dialog')).not.toBeInTheDocument()
  expect(help).toHaveFocus()
})
