import { act, fireEvent, render, screen, waitFor } from '@testing-library/react'
import { afterEach, expect, it, vi } from 'vitest'
import { marker } from '@/features/offline/storage'
import example from '../../../../docs/api/fixtures/mvp/session.json'
import partial from '../../../../docs/api/fixtures/mvp/partial.json'
import { SupportScreen } from './SupportScreen'

// Сверку документов с IndexedDB проверяем отдельно от отзыва сессии.
vi.mock('@/features/offline/sync', () => ({ revokeUnavailableFiles: async () => undefined }))

const session = {
  ...example, expiresAt: new Date(Date.now() + 600000).toISOString(),
  idleExpiresAt: new Date(Date.now() + 300000).toISOString(),
}
const saved = '["owner-1","copy-01"]:9999999999999:1'
const fresh = '["owner-1","copy-02"]:9999999999999:2'

afterEach(() => localStorage.removeItem(marker))

function setup() {
  localStorage.setItem(marker, saved)
  const messages: unknown[] = []
  vi.stubGlobal('BroadcastChannel', class {
    readonly name: string
    constructor(name: string) { this.name = name }
    postMessage(data: unknown) { if (this.name === 'tutu:account') messages.push(data) }
    close() {}
  })
  const fetch = vi.fn<typeof window.fetch>()
  vi.stubGlobal('fetch', fetch)
  return { fetch, messages }
}

it.each(['сессия', 'заказ', 'обновление'])('401 закрывает копию и оповещает окна без идентификаторов (%s)', async source => {
  const { fetch, messages } = setup()
  if (source !== 'сессия') fetch.mockResolvedValueOnce(Response.json(session))
  if (source === 'обновление') fetch.mockResolvedValueOnce(Response.json(partial))
  fetch.mockResolvedValue(new Response(null, { status: 401 }))
  render(<SupportScreen staff={false} orderId="order-01" />)
  if (source === 'обновление') fireEvent.click(await screen.findByText('Обновить'))
  await screen.findByText(/Не удалось подтвердить доступ/)
  expect(localStorage.getItem(marker)).toBeNull()
  expect(messages).toEqual(['invalidated'])
  expect(screen.queryByText('Оплачено')).toBeNull()
})

it.each(['accountId', 'offlineBinding'])('при смене %s на обновлении не читает заказ другой сессии', async field => {
  const { fetch, messages } = setup()
  fetch.mockResolvedValueOnce(Response.json(session)).mockResolvedValueOnce(Response.json(partial))
    .mockResolvedValueOnce(Response.json({ ...session, [field]: 'next' }))
  render(<SupportScreen staff={false} orderId="order-01" />)
  fireEvent.click(await screen.findByText('Обновить'))
  await screen.findByText(/Не удалось подтвердить доступ/)
  expect(localStorage.getItem(marker)).toBeNull()
  expect(messages).toEqual(['invalidated'])
  expect(fetch).toHaveBeenCalledTimes(3)
})

it.each(['403', 'сеть', 'новая копия'])('сохраняет доступ к локальным файлам (%s)', async reason => {
  const { fetch } = setup()
  const response = Promise.withResolvers<Response>()
  fetch.mockResolvedValueOnce(Response.json(session)).mockReturnValueOnce(response.promise)
  render(<SupportScreen staff={false} orderId="order-01" />)
  await waitFor(() => expect(fetch).toHaveBeenCalledTimes(2))
  if (reason === 'новая копия') localStorage.setItem(marker, fresh)
  await act(async () => {
    if (reason === 'сеть') response.reject(new TypeError())
    else response.resolve(new Response(null, { status: reason === '403' ? 403 : 401 }))
  })
  await screen.findByText(reason === 'сеть' ? /Не удалось прочитать историю/ : /Не удалось подтвердить доступ/)
  expect(localStorage.getItem(marker)).toBe(reason === 'новая копия' ? fresh : saved)
})

it('при входе с новой привязкой удаляет прежнюю копию до чтения заказа', async () => {
  const { fetch, messages } = setup()
  fetch.mockResolvedValueOnce(Response.json({ ...session, offlineBinding: 'copy-02' }))
    .mockResolvedValueOnce(Response.json(partial))
  render(<SupportScreen staff={false} orderId="order-01" />)
  await screen.findByText('Оплачено')
  expect(localStorage.getItem(marker)).toBeNull()
  expect(messages).toEqual(['invalidated'])
})

it('401 закрывает и обновленную во время запроса копию той же сессии', async () => {
  const { fetch } = setup()
  const response = Promise.withResolvers<Response>()
  fetch.mockResolvedValueOnce(Response.json(session)).mockReturnValueOnce(response.promise)
  render(<SupportScreen staff={false} orderId="order-01" />)
  await waitFor(() => expect(fetch).toHaveBeenCalledTimes(2))
  localStorage.setItem(marker, saved + '-updated')
  await act(async () => response.resolve(new Response(null, { status: 401 })))
  expect(localStorage.getItem(marker)).toBeNull()
})

it('без офлайн-копии закрывает прежнюю историю при смене привязки в другой вкладке', async () => {
  const request = vi.fn().mockResolvedValueOnce(Response.json(session)).mockResolvedValueOnce(Response.json(partial))
  vi.stubGlobal('fetch', request)
  render(<SupportScreen staff={false} orderId="order-01" />)
  await screen.findByText('Оплачено')
  const key = 'tutu:account:binding'
  expect(localStorage.getItem(key)).toBe(session.offlineBinding)
  const change = (newValue: string) => {
    localStorage.setItem(key, newValue)
    act(() => { window.dispatchEvent(new StorageEvent('storage', { key, newValue })) })
  }
  change(session.offlineBinding)
  expect(screen.getByText('Оплачено')).toBeVisible()
  change('other-binding')
  expect(screen.queryByText('Оплачено')).toBeNull()
  expect(request).toHaveBeenCalledTimes(2)
})

it('запоздалый 401 не сбрасывает уже подтвержденную новую сессию', async () => {
  const { fetch, messages } = setup()
  const late = Promise.withResolvers<Response>()
  fetch.mockResolvedValueOnce(Response.json(session)).mockReturnValueOnce(late.promise)
  render(<SupportScreen staff={false} orderId="order-01" />)
  await waitFor(() => expect(fetch).toHaveBeenCalledTimes(2))
  localStorage.setItem('tutu:account:binding', 'copy-02')
  localStorage.setItem(marker, fresh)
  await act(async () => late.resolve(new Response(null, { status: 401 })))
  expect(messages).toEqual([])
  expect(localStorage.getItem(marker)).toBe(fresh)
})
