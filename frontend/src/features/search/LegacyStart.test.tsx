import { fireEvent, render, screen, waitFor } from '@testing-library/react'
import { afterEach, expect, it, vi } from 'vitest'
import { App } from '@/App'
import { createAdventureClient } from '@/api/client'
import { SearchScreen } from './SearchScreen'
import revealed from '../../../../docs/api/fixtures/revealed.json'

afterEach(() => {
  vi.unstubAllEnvs()
  localStorage.clear()
  window.history.replaceState(null, '', '/')
})

it('владелец может продолжить игру без расчета в игровом режиме', async () => {
  vi.stubEnv('MODE', 'game-demo')
  const session = {
    accountId: 'owner', offlineBinding: 'binding', role: 'user' as const, displayName: 'Владелец',
    tripId: 'trip-01', permissions: [], expiresAt: new Date(Date.now() + 60_000).toISOString(),
    idleExpiresAt: new Date(Date.now() + 30_000).toISOString(),
  }
  const requests: string[] = []
  vi.stubGlobal('fetch', vi.fn(async (url: string, options?: RequestInit) => {
    requests.push((options?.method ?? 'GET') + ' ' + url)
    if (url === '/api/v1/adventure') {
      return Response.json(revealed, { headers: { 'X-Adventure-Generation': 'a'.repeat(43) } })
    }
    if (url.startsWith('/api/v1/adventure/itinerary?')) {
      return Response.json({ code: 'action_unavailable' }, { status: 409 })
    }
    if (url === '/api/v1/trips') {
      return Response.json({ tripId: session.tripId, routeVersion: 'demo-v1', gameOnly: true, adventure: revealed })
    }
    return Response.json({}, { status: 503 })
  }))
  render(<SearchScreen client={createAdventureClient()} session={session} aboutOpen={false} />)
  fireEvent.click(await screen.findByRole('button', { name: 'Начать путешествие' }))
  expect(screen.queryByRole('button', { name: 'Назад к конвертам' })).toBeNull()
  await waitFor(() => expect(requests).toContain('POST /api/v1/trips'))
  await waitFor(() => expect(requests).toContain('POST /api/v1/adventure/start'))
})

it('при медленной проверке входа ждет владельца до старта игры', async () => {
  vi.stubEnv('MODE', 'game-demo')
  window.history.replaceState(null, '', '/?search')
  const session = Promise.withResolvers<Response>()
  const writes: string[] = []
  vi.stubGlobal('fetch', vi.fn(async (url: string, options?: RequestInit) => {
    if (options?.method === 'POST') writes.push(url)
    if (url === '/api/v1/session') return session.promise
    if (url === '/api/v1/adventure') {
      return Response.json(revealed, { headers: { 'X-Adventure-Generation': 'a'.repeat(43) } })
    }
    if (url.startsWith('/api/v1/adventure/itinerary?')) {
      return Response.json({ code: 'action_unavailable' }, { status: 409 })
    }
    return Response.json({}, { status: 503 })
  }))
  render(<App />)
  const start = () => screen.getByRole('button', { name: 'Начать путешествие' })
  await screen.findByRole('button', { name: 'Начать путешествие' })
  expect(start()).toBeDisabled()
  fireEvent.click(start())
  expect(writes).toEqual([])
  session.resolve(Response.json({
    accountId: 'owner', offlineBinding: 'binding', role: 'user', displayName: 'Владелец',
    expiresAt: new Date(Date.now() + 60_000).toISOString(), idleExpiresAt: new Date(Date.now() + 30_000).toISOString(),
  }))
  await waitFor(() => expect(start()).toBeEnabled())
  fireEvent.click(start())
  await waitFor(() => expect(writes).toContain('/api/v1/trips'))
  expect(writes).not.toContain('/api/v1/adventure/start')
})
