import { afterEach, expect, it, vi } from 'vitest'
import { createAdventureClient } from './client'
import { journey, readResponse } from '@/test/adventure'
import trip from '../../../docs/api/fixtures/mvp/trip.json'
import event from '../../../docs/api/fixtures/mvp/position.json'
import session from '../../../docs/api/fixtures/mvp/session.json'

class Socket {
  static all: Socket[] = []
  url: string
  onopen?: () => void
  onmessage?: (event: { data: string }) => void
  onclose?: (event: { code: number }) => void
  close = vi.fn()
  send = vi.fn()

  constructor(url: string) {
    this.url = url
    Socket.all.push(this)
    Promise.resolve().then(() => this.onopen?.())
  }

  emit(value: unknown) {
    this.onmessage?.({ data: JSON.stringify(value) })
  }
}

afterEach(() => {
  Socket.all = []
  vi.restoreAllMocks()
})

function setup(position = 0) {
  vi.useFakeTimers()
  vi.setSystemTime(new Date(trip.updatedAt))
  vi.stubGlobal('WebSocket', Socket)
  vi.stubGlobal('location', new URL('https://nomads.devs.li/?search'))
  const server = {
    session: { ...session } as Partial<typeof session>,
    game: journey('travelling', position),
    sequence: position,
    map: structuredClone(trip.map),
    status: 200,
  }
  const fetcher = vi.fn(async (url: string) => {
    switch (url) {
      case '/api/v1/adventure': return readResponse(server.game)
      case '/api/v1/adventure/advance': return Response.json(server.game)
      case '/api/v1/session': return Response.json(server.session, { status: server.status })
      case '/api/v1/trips?period=current':
        return Response.json({ items: [{ ...server.game, destination: 'Ярославль', tripId: trip.tripId }] })
      case '/api/v1/trips/' + trip.tripId:
        return Response.json({ ...trip, adventure: server.game, map: server.map, sequence: server.sequence })
      default: throw new Error(url)
    }
  })
  vi.stubGlobal('fetch', fetcher)
  const client = createAdventureClient()
  return { server, client, state: client.getSnapshot, calls: () => fetcher.mock.calls.map(([url]) => url) }
}

it('подписывается на своем домене, после шага обновляет время один раз и игнорирует старые и чужие кадры', async () => {
  const { client, server, state, calls } = setup()
  await client.load()
  const ws = Socket.all[0]!
  expect(ws.url).toBe('wss://nomads.devs.li/api/v1/trip-events')
  expect(ws.send).toHaveBeenCalledWith(JSON.stringify({ type: 'subscribe', tripId: trip.tripId, after: 0 }))
  server.game = journey('travelling', 1)
  await client.send(state().adventure!, { action: 'advance' })
  ws.emit(event)
  expect(state()).toMatchObject({ positionTime: event.occurredAt, tracking: { sequence: 1 }, adventure: { position: 1 } })
  const snapshot = state()
  ws.emit(event)
  ws.emit({ ...event, sequence: 0 })
  ws.emit({ ...event, tripId: 'other', sequence: 2 })
  expect(state()).toBe(snapshot)
  expect(calls()).toHaveLength(4)
  client.dispose()
  expect(ws.close).toHaveBeenCalledOnce()
})

it.each([event, { ...event, sequence: 3 }, { ...event, revision: 9 }])(
  'при опережающем кадре или пропуске открывает историю только после сверки, случай %#', async frame => {
    const { client, server, state, calls } = setup()
    await client.load()
    Socket.all[0]!.emit(frame)
    expect(state()).toMatchObject({ paused: true, adventure: { position: 0 } })
    server.game = journey('travelling', 1)
    server.sequence = 1
    await vi.advanceTimersByTimeAsync(0)
    expect(state()).toMatchObject({ paused: false, adventure: { position: 1 } })
    expect(Socket.all[1]!.send).toHaveBeenCalledWith(JSON.stringify({ type: 'subscribe', tripId: trip.tripId, after: 1 }))
    expect(calls().slice(3)).toEqual(['/api/v1/adventure', '/api/v1/session', '/api/v1/trips/trip-01'])
    client.dispose()
  })

it('после обрыва сохраняет время и позицию, сверяет права до подписки и закрывает данные по коду 1008', async () => {
  const { client, state, server, calls } = setup(1)
  delete server.session.tripId
  await client.load()
  expect(calls()).toContain('/api/v1/trips?period=current')
  Socket.all[0]!.onclose!({ code: 1006 })
  await client.send(state().adventure!, { action: 'advance' })
  expect(state()).toMatchObject({ paused: true, positionTime: trip.updatedAt, adventure: { position: 1 } })
  await vi.advanceTimersByTimeAsync(1000)
  expect(calls().slice(4)).toEqual(['/api/v1/adventure', '/api/v1/session', '/api/v1/trips/trip-01'])
  expect(state().paused).toBe(false)
  Socket.all[1]!.onclose!({ code: 1008 })
  await vi.advanceTimersByTimeAsync(60000)
  expect(state().adventure).toBeUndefined()
  expect(Socket.all).toHaveLength(2)
})

it.each(['binding', 'account', '401', '403', '404', 'expiry'])('закрывает прежнюю поездку после потери доступа (%s)', async reason => {
  const { client, state, server } = setup()
  await client.load()
  client.disconnect()
  if (reason === 'binding') server.session.offlineBinding = 'different'
  else if (reason === 'account') server.session.accountId = 'different'
  else if (reason === 'expiry') await vi.advanceTimersByTimeAsync(Date.parse(session.idleExpiresAt) - Date.now())
  else server.status = Number(reason)
  client.reconnect()
  await vi.advanceTimersByTimeAsync(0)
  expect(Socket.all[0]!.close).toHaveBeenCalledOnce()
  expect(Socket.all).toHaveLength(1)
  expect(state().adventure).toBeUndefined()
  expect(state().tracking).toBeUndefined()
})

it.each(['order', 'coordinate', 'sequence'])('не возобновляет движение с поврежденным снимком (%s)', async problem => {
  const { client, server, state } = setup(1)
  await client.load()
  if (problem === 'order') server.map.points.reverse()
  if (problem === 'coordinate') server.map.line[0]!.lat = 100
  if (problem === 'sequence') server.sequence = 0
  await client.load()
  expect(state()).toMatchObject({ paused: true, adventure: { position: 1 } })
  expect(state().warning).toBeTruthy()
  expect(Socket.all).toHaveLength(1)
  client.dispose()
})
