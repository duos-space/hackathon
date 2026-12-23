import { act, render, screen } from '@testing-library/react'
import userEvent from '@testing-library/user-event'
import { beforeEach, expect, it, vi } from 'vitest'
import { App } from './App'

beforeEach(() => {
  window.history.replaceState(null, '', '/?health')
  return () => window.history.replaceState(null, '', '/')
})

const ready = () => Response.json({ status: 'ok' })

it('проверяет готовность без создания игровой сессии', async () => {
  const request = vi.fn().mockResolvedValue(ready())
  vi.stubGlobal('fetch', request)
  render(<App />)

  expect(screen.getByRole('status')).toHaveTextContent('Проверяем связь')
  expect(request).toHaveBeenCalledExactlyOnceWith(
    '/health',
    expect.objectContaining({ cache: 'no-store', signal: expect.any(AbortSignal) }),
  )
  expect(await screen.findByText('Все готово к поездке')).toBeVisible()
  expect(screen.getByRole('link', { name: 'Открыть поездку' })).toHaveAttribute('href', '/')
  expect(screen.queryByRole('alert')).not.toBeInTheDocument()
})

it.each([
  ['недоступность прокси', () => new Response(null, { status: 502 })],
  ['недоступность сервера', () => Response.json({ status: 'ok' }, { status: 503 })],
  ['подмену ответа страницей', () => new Response('<html>Ошибка</html>')],
  ['неизвестный статус', () => Response.json({ status: 'unavailable' })],
  ['пустое значение', () => Response.json(null)],
])('предлагает повторить проверку при ошибке сервиса (%s)', async (_, response) => {
  vi.stubGlobal('fetch', vi.fn().mockImplementation(response))
  render(<App />)

  expect(await screen.findByRole('alert')).toHaveTextContent('Сервис временно недоступен')
  expect(screen.queryByRole('link', { name: 'Открыть поездку' })).toBeNull()
  expect(screen.getByRole('button', { name: 'Попробовать снова' })).toBeEnabled()
})

it('обновляет результат при потере и восстановлении готовности сервиса', async () => {
  const user = userEvent.setup()
  const request = vi.fn()
    .mockResolvedValueOnce(ready())
    .mockResolvedValueOnce(Response.json({ code: 'unavailable', message: 'Ошибка' }, { status: 503 }))
    .mockResolvedValueOnce(ready())
  vi.stubGlobal('fetch', request)
  render(<App />)

  await user.click(await screen.findByRole('button', { name: 'Проверить еще раз' }))
  expect(await screen.findByRole('alert')).toHaveTextContent('Сервис временно недоступен')
  expect(screen.queryByText('Все готово к поездке')).not.toBeInTheDocument()
  await user.click(screen.getByRole('button', { name: 'Попробовать снова' }))
  expect(await screen.findByText('Все готово к поездке')).toBeVisible()
  expect(screen.queryByRole('alert')).not.toBeInTheDocument()
  expect(request).toHaveBeenCalledTimes(3)
})

it('повторяет запрос с клавиатуры один раз и сохраняет фокус', async () => {
  const user = userEvent.setup()
  const pending = Promise.withResolvers<Response>()
  const request = vi.fn().mockRejectedValueOnce(new TypeError()).mockReturnValueOnce(pending.promise)
  vi.stubGlobal('fetch', request)
  render(<App />)
  const retry = await screen.findByRole('button', { name: 'Попробовать снова' })
  expect(screen.getByRole('alert')).toHaveTextContent('Не удалось подключиться')
  expect(retry).toBeEnabled()

  await user.tab()
  await user.tab()
  expect(retry).toHaveFocus()
  await user.keyboard('{Enter}{Enter}')
  expect(request).toHaveBeenCalledTimes(2)
  expect(retry).toHaveAttribute('aria-disabled', 'true')
  expect(screen.getByRole('status')).toHaveTextContent('Проверяем связь')

  pending.resolve(ready())
  expect(await screen.findByText('Все готово к поездке')).toBeVisible()
  expect(retry).toHaveFocus()
  expect(screen.queryByRole('alert')).not.toBeInTheDocument()
})

it('прерывает зависший запрос и предлагает повтор', async () => {
  vi.useFakeTimers()
  vi.stubGlobal('fetch', vi.fn((_, { signal }: RequestInit) =>
    new Promise((_, reject) => signal?.addEventListener('abort', () => reject(signal.reason))),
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
  vi.stubGlobal('fetch', request)
  const { unmount } = render(<App />)
  unmount()
  expect(request.mock.calls[0]?.[1].signal.aborted).toBe(true)
})

it('открывает правила с клавиатуры и возвращает фокус после Escape', async () => {
  const user = userEvent.setup()
  vi.stubGlobal('fetch', vi.fn().mockResolvedValue(ready()))
  render(<App />)
  await user.tab()
  const help = screen.getByRole('button', { name: 'Об игре' })
  expect(help).toHaveFocus()
  await user.keyboard('{Enter}')
  expect(screen.getByRole('dialog', { name: 'Как играть' })).toBeVisible()
  await user.keyboard('{Escape}')
  expect(screen.queryByRole('dialog')).not.toBeInTheDocument()
  expect(help).toHaveFocus()
})
