import { act, fireEvent, render, screen } from '@testing-library/react'
import { afterEach, expect, it, vi } from 'vitest'
import { App } from '@/App'
import { journey, readResponse } from '@/test/adventure'
import ready from '../../../../docs/api/fixtures/mvp/ready.json'
import trip from '../../../../docs/api/fixtures/mvp/trip.json'
import { Trips } from './Trips'

function owner() {
  return {
    accountId: 'owner', offlineBinding: 'binding', role: 'user' as const, displayName: 'Владелец',
    tripId: trip.tripId, permissions: [], expiresAt: new Date(Date.now() + 60_000).toISOString(),
    idleExpiresAt: new Date(Date.now() + 30_000).toISOString(),
  }
}

const advanceClock = (ms: number) => act(() => vi.advanceTimersByTimeAsync(ms))

async function openMap() {
  vi.useFakeTimers({ toFake: ['Date', 'setTimeout', 'clearTimeout'] })
  const network = vi.spyOn(navigator, 'onLine', 'get').mockReturnValue(true)
  const subscribe = vi.fn()
  const server = { game: journey('travelling', 0), session: owner() }
  vi.stubGlobal('WebSocket', class {
    onopen?: () => void
    constructor() { queueMicrotask(() => this.onopen?.()) }
    send = subscribe
    close = vi.fn()
  })
  vi.stubGlobal('fetch', vi.fn(async (url: string) => {
    if (!navigator.onLine) throw new TypeError('offline')
    const { game, session } = server
    switch (url) {
      case '/api/v1/session': return Response.json(session)
      case '/api/v1/session/activity':
        session.idleExpiresAt = new Date(Date.now() + 30_000).toISOString()
        return Response.json(session)
      case '/api/v1/adventure': {
        const response = readResponse(game)
        response.headers.set('X-Adventure-Trip', trip.tripId)
        return response
      }
      case '/api/v1/trips/trip-01':
        return Response.json({ ...trip, adventure: game, sequence: game.position })
      case '/api/v1/trips/trip-01/position':
        return Response.json({ ...trip, revision: game.revision, sequence: game.position })
      default: throw new Error(url)
    }
  }))
  window.history.replaceState(null, '', '/?search')
  render(<App />)
  await advanceClock(500)
  expect(screen.getByRole('button', { name: 'Дальше' })).toBeEnabled()
  return { network, server, subscribe }
}

afterEach(() => {
  vi.restoreAllMocks()
  localStorage.clear()
  sessionStorage.clear()
  window.history.replaceState(null, '', '/')
})

it('сохраняет последнюю карту для чтения при возврате во вкладку без сети', async () => {
  const { network } = await openMap()
  const visibility = vi.spyOn(document, 'hidden', 'get')
  network.mockReturnValue(false)
  await act(async () => {
    window.dispatchEvent(new Event('offline'))
    visibility.mockReturnValue(true)
    document.dispatchEvent(new Event('visibilitychange'))
  })
  expect(screen.getByRole('heading', { name: 'Поездка идет' })).toBeVisible()
  await act(async () => {
    visibility.mockReturnValue(false)
    document.dispatchEvent(new Event('visibilitychange'))
    await vi.advanceTimersByTimeAsync(100)
  })
  expect(location.hash).toBe('')
  expect(screen.getByRole('heading', { name: 'Поездка идет' })).toBeVisible()
  expect(screen.getByRole('button', { name: 'Дальше' })).toBeDisabled()
})

it('показывает карту после подтвержденного продления того же входа до абсолютного срока', async () => {
  const { server } = await openMap()
  const oldDeadline = Date.parse(server.session.idleExpiresAt)
  await advanceClock(19_500)
  await act(async () => { fireEvent.click(screen.getByRole('button', { name: 'Ускоренная скорость' })) })
  expect(Date.parse(server.session.idleExpiresAt)).toBeGreaterThan(oldDeadline)
  await advanceClock(14_000)
  expect(Date.now()).toBeGreaterThan(oldDeadline)
  expect(Date.now()).toBeLessThan(Date.parse(server.session.idleExpiresAt))
  expect(screen.queryByText(/Доступ к поездке завершен/)).toBeNull()
  expect(screen.getByRole('heading', { name: 'Поездка идет' })).toBeVisible()
})

it('снимает блокировку после смены ревизии при открытом подтверждении перезапуска', async () => {
  const { server, subscribe, network } = await openMap()
  fireEvent.click(screen.getByRole('button', { name: 'Начать заново' }))
  expect(screen.getByRole('alertdialog')).toBeVisible()
  network.mockReturnValue(false)
  fireEvent(window, new Event('offline'))
  server.game = journey('travelling', 1)
  network.mockReturnValue(true)
  fireEvent(window, new Event('online'))
  await advanceClock(500)
  expect(screen.queryByRole('alertdialog')).toBeNull()
  expect(screen.getByText('1 из 5')).toBeVisible()
  expect(subscribe).toHaveBeenCalledTimes(2)
  expect(screen.getByRole('button', { name: 'Дальше' })).toBeEnabled()
})

it('в личном кабинете скрывает обещание бесплатной отмены при canCancel=false', async () => {
  vi.stubGlobal('fetch', vi.fn()
    .mockResolvedValueOnce(Response.json(trip))
    .mockResolvedValueOnce(Response.json({ ...ready, canCancel: false })))
  render(<Trips owner={owner()} period="current" tripId={trip.tripId} navigate={vi.fn()} onResume={vi.fn()} />)
  await screen.findByText(/Стоимость .*Оплачено/)
  expect(screen.queryByText(/Без штрафа/)).toBeNull()
})
