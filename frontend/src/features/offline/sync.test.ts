import { afterEach, expect, it, vi } from 'vitest'
import { parseAdventure, type Journey } from '@/api/adventure'
import session from '../../../../docs/api/fixtures/mvp/session.json'
import trip from '../../../../docs/api/fixtures/mvp/trip.json'
import ready from '../../../../docs/api/fixtures/mvp/ready.json'
import { permitted, project, type Order } from './snapshot'
import * as storage from './storage'
import { ownerOf, synchronize, type Action } from './sync'

afterEach(() => vi.restoreAllMocks())

function setup() {
  vi.setSystemTime(Date.parse(session.idleExpiresAt) - 3_600_000)
  const owner = ownerOf(session)
  const snapshot = project({ ...trip, adventure: parseAdventure(trip.adventure) as Journey }, ready as Order)
  vi.spyOn(storage, 'readCopy').mockResolvedValue({ owner, trip: snapshot, savedAt: Date.now(), files: [] })
  const clear = vi.spyOn(storage, 'clearCopy').mockResolvedValue()
  const lost = vi.fn()
  const request = vi.fn<typeof fetch>()
  vi.stubGlobal('fetch', request)
  const run = (action?: Action) => synchronize(new AbortController().signal, action, lost)
  return { request, clear, lost, run, owner }
}

it.each(['401', 'accountId', 'offlineBinding', 'trip'])('передает только прежнюю привязку при потере доступа (%s)', async reason => {
  const { request, clear, lost, run } = setup()
  const { accountId, offlineBinding, tripId } = session
  if (reason === '401') request.mockResolvedValueOnce(new Response(null, { status: 401 }))
  else if (reason === 'trip') {
    request.mockResolvedValueOnce(Response.json(session)).mockResolvedValueOnce(new Response(null, { status: 403 }))
  } else request.mockResolvedValueOnce(Response.json({ ...session, [reason]: 'another' }))
  await run()
  expect(clear).toHaveBeenCalledOnce()
  expect(lost.mock.calls).toEqual([[reason === 'trip' ? { accountId, offlineBinding, tripId } : { accountId, offlineBinding }]])
})

it.each(['503', 'network', 'body', 'other', 'document', 'stale'])('сохраняет доступ к игре и копии (%s)', async reason => {
  const { request, clear, lost, run, owner } = setup()
  let action: Action | undefined
  if (reason === '503') request.mockResolvedValueOnce(new Response(null, { status: 503 }))
  else if (reason === 'network') request.mockRejectedValueOnce(new TypeError())
  else if (reason === 'body') request.mockResolvedValueOnce(new Response('{'))
  else {
    request.mockResolvedValueOnce(Response.json(session))
    if (reason === 'other') action = { session: owner, selected: 'other' }
    if (reason === 'stale') action = { session: { ...owner, offlineBinding: 'old' } }
    if (reason === 'document') {
      request.mockResolvedValueOnce(Response.json(trip)).mockResolvedValueOnce(Response.json(ready))
      action = { session: owner, add: { doc: permitted(ready as Order)[0]!, password: 'demo-local-only' } }
    }
    request.mockResolvedValueOnce(new Response(null, { status: 403 }))
  }
  await run(action)
  if (reason === 'document') expect(request.mock.calls.at(-1)?.[0]).toContain('/documents/')
  if (reason === 'other') expect(request.mock.calls.at(-1)?.[0]).toBe('/api/v1/trips/other')
  if (reason === 'stale') expect(request).toHaveBeenCalledOnce()
  expect(clear).not.toHaveBeenCalled()
  expect(lost).not.toHaveBeenCalled()
})
