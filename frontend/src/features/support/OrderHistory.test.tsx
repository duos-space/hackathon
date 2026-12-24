import { act, fireEvent, render, screen, waitFor } from '@testing-library/react'
import { afterEach, expect, it, vi } from 'vitest'
import { App } from '@/App'
import * as sync from '@/features/offline/sync'
import { marker, ownerKey } from '@/features/offline/storage'
import example from '../../../../docs/api/fixtures/mvp/session.json'
import partial from '../../../../docs/api/fixtures/mvp/partial.json'
import cancelled from '../../../../docs/api/fixtures/mvp/cancelled.json'
import { OrderHistory } from './OrderHistory'

const until = new Date(Date.now() + 300000).toISOString()
const session = { ...example, role: 'user' as const, expiresAt: until, idleExpiresAt: until }
afterEach(() => {
  history.replaceState({}, '', '/')
  localStorage.removeItem(marker)
  vi.restoreAllMocks()
})

it('при обновлении истории сверяет файлы с заказом и повторяет только чтение при смене копии', async () => {
  const revision = ownerKey(session) + '1'
  localStorage.setItem(marker, revision)
  const revoke = vi.spyOn(sync, 'revokeUnavailableFiles').mockResolvedValueOnce(undefined)
    .mockResolvedValueOnce('recheck').mockResolvedValueOnce(undefined)
  const request = vi.fn().mockResolvedValueOnce(partial).mockResolvedValue(cancelled)
  const activity = vi.fn()
  render(<OrderHistory orderId={partial.orderId} access={{ session, request, activity, signal: new AbortController().signal }} />)
  expect(await screen.findByText('Услуга s4')).toBeVisible()
  expect(revoke).toHaveBeenCalledWith(session, expect.objectContaining({ tripId: partial.tripId }), { revision })
  fireEvent.click(screen.getByText('Обновить'))
  await waitFor(() => expect(revoke).toHaveBeenCalledTimes(3))
  expect(revoke).toHaveBeenLastCalledWith(session, expect.objectContaining({ status: cancelled.status }), { revision })
  expect(request).toHaveBeenCalledTimes(3)
  expect(activity).toHaveBeenCalledTimes(1)
})

it.each(['notifications=order-01', 'support', 'offline'])('при возврате сети восстанавливает прямую ссылку ?%s', async query => {
  history.replaceState({}, '', '/?' + query)
  vi.spyOn(navigator, 'onLine', 'get').mockReturnValue(false)
  vi.stubGlobal('WebSocket', class { close() {} })
  vi.stubGlobal('fetch', vi.fn(async (path: string) => Response.json(path.endsWith('/session') ? session : partial)))
  render(<App />)
  expect(screen.queryByText('Оплачено')).toBeNull()
  vi.spyOn(navigator, 'onLine', 'get').mockReturnValue(true)
  await act(async () => window.dispatchEvent(new Event('online')))
  if (query === 'support') expect(await screen.findByText('Обращения')).toBeVisible()
  else if (query === 'offline') expect(screen.getByText('Поездка без интернета')).toBeVisible()
  else expect(await screen.findByText('Оплачено')).toBeVisible()
})

it('сверяет документы отмененного заказа даже при неполной истории уведомлений', async () => {
  localStorage.setItem(marker, ownerKey(session) + '1')
  const revoke = vi.spyOn(sync, 'revokeUnavailableFiles').mockResolvedValue(undefined)
  const request = vi.fn().mockResolvedValue({ ...cancelled, notifications: null })
  render(<OrderHistory orderId={cancelled.orderId}
    access={{ session, request, activity: vi.fn(), signal: new AbortController().signal }} />)
  await screen.findByRole('alert')
  expect(revoke).toHaveBeenCalledTimes(1)
})
