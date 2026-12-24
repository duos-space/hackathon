import { act, fireEvent, render, screen, waitFor } from '@testing-library/react'
import { afterEach, expect, it, vi } from 'vitest'
import { App } from '@/App'
import { parseAdventure, type Journey } from '@/api/adventure'
import { permitted, project, type Order } from '@/features/offline/snapshot'
import * as storage from '@/features/offline/storage'
import trip from '../../../../docs/api/fixtures/mvp/trip.json'
import ready from '../../../../docs/api/fixtures/mvp/ready.json'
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

it.each(['отмена', 'новая версия', 'повторная гонка', 'отказ для версии'])('до завершения сверки скрывает спорный файл, сохраняя остальные (%s)', async reason => {
  const original = ready as Order
  const files = permitted(original).map(doc => ({
    doc, salt: new Uint8Array(), iv: new Uint8Array(), data: new ArrayBuffer(1),
  }))
  const voucher = files.at(-1)!
  if (reason === 'новая версия') voucher.doc = { ...voucher.doc, version: voucher.doc.version + 1 }
  const revision = ownerKey(session)
  let copy: storage.Copy = {
    owner: { ...session, until: Date.parse(until) }, savedAt: Date.now(), files,
    trip: project({ ...trip, adventure: parseAdventure(trip.adventure) as Journey }, original),
  }
  localStorage.setItem(marker, revision + '1')
  vi.spyOn(storage, 'readCopy').mockImplementation(async () => copy)
  vi.spyOn(storage, 'writeCopy').mockImplementation(async next => {
    copy = next
    localStorage.setItem(marker, revision + crypto.randomUUID())
  })
  const request = vi.fn().mockImplementationOnce(async () => {
    localStorage.setItem(marker, revision + '2')
    return reason === 'новая версия' ? ready : cancelled
  }).mockImplementationOnce(async () => {
    if (reason !== 'повторная гонка') throw new Error('503')
    localStorage.setItem(marker, revision + '3')
    return ready
  })
  render(<OrderHistory orderId={ready.orderId}
    access={{ session, request, activity: vi.fn(), signal: new AbortController().signal }} />)
  await screen.findByRole('alert')
  expect(request).toHaveBeenCalledTimes(2)
  expect(copy.files).toEqual(files.slice(0, 3))
  expect(copy.held).toEqual([voucher])
  if (reason === 'отказ для версии') {
    await sync.revokeUnavailableFiles(session, original, { denied: voucher.doc })
    expect(copy.held).toHaveLength(0)
  }
  const current = reason === 'новая версия' || reason === 'отказ для версии'
    ? { ...original, documents: files.map(file => file.doc) } : cancelled as Order
  await sync.revokeUnavailableFiles(session, current, { revision: storage.copyRevision() })
  expect(copy.files).toEqual(reason === 'новая версия' ? files : files.slice(0, 3))
  expect(copy.held?.length ?? 0).toBe(0)
  await sync.revokeUnavailableFiles(session, original, { revision: storage.copyRevision() })
  expect(copy.files).toEqual(files.slice(0, 3))
})
