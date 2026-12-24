import { act, render, screen } from '@testing-library/react'
import { afterEach, expect, it, vi } from 'vitest'
import { parseAdventure, type Journey } from '@/api/adventure'
import trip from '../../../../docs/api/fixtures/mvp/trip.json'
import ready from '../../../../docs/api/fixtures/mvp/ready.json'
import { OfflineBoundary } from './OfflineBoundary'
import { project, type Order } from './snapshot'
import * as storage from './storage'
import * as sync from './sync'

afterEach(() => {
  vi.restoreAllMocks()
  localStorage.removeItem(storage.marker)
  window.history.replaceState(null, '', '/')
})

it.each([false, true])('проверяет срок длинной сессии и сохраняет замененную копию (%s)', async changed => {
  vi.useFakeTimers()
  const delay = 2_147_483_647 + 10_000
  const owner = { accountId: 'user', offlineBinding: 'first', until: Date.now() + delay }
  const snapshot = project({ ...trip, adventure: parseAdventure(trip.adventure) as Journey }, ready as Order)
  const copy = { owner, savedAt: Date.now(), files: [], trip: snapshot }
  localStorage.setItem(storage.marker, storage.binding(owner) + ':1')
  const clear = vi.spyOn(storage, 'clearCopy').mockResolvedValue()
  vi.spyOn(sync, 'synchronize').mockResolvedValue({ copy })
  window.history.replaceState(null, '', '/?offline')
  await act(async () => { render(<OfflineBoundary mapOpen={false}>Игра</OfflineBoundary>) })
  await act(async () => { await vi.advanceTimersByTimeAsync(delay - 1) })
  expect(screen.getByText('Удалить копию')).toBeVisible()
  expect(clear).not.toHaveBeenCalled()
  if (changed) {
    const other = { ...owner, offlineBinding: 'second', until: owner.until + 1000 }
    localStorage.setItem(storage.marker, storage.binding(other) + ':2')
  }
  await act(async () => { await vi.advanceTimersByTimeAsync(1) })
  expect(screen.getByText(/Доступ закрыт/)).toBeVisible()
  expect(clear).toHaveBeenCalledTimes(changed ? 0 : 1)
})
