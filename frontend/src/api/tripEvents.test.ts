import { afterEach, expect, it, vi } from 'vitest'
import * as storage from '@/features/offline/storage'
import { parseAdventure, type Journey } from './adventure'
import { generationKey } from './session'
import { createAdventureClient } from './client'
import { form, journey, newSessionResponse, readResponse } from '@/test/adventure'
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
  vi.setSystemTime(Date.parse(session.idleExpiresAt) - 3_600_000)
  vi.stubGlobal('WebSocket', Socket)
  vi.stubGlobal('location', new URL('https://nomads.devs.li/?search'))
  const server = {
    session: { ...session } as Partial<typeof session>,
    game: journey('travelling', position),
    sequence: position,
    map: structuredClone(trip.map),
    tripMap: structuredClone(trip.map),
    position: { tripId: trip.tripId, routeVersion: trip.routeVersion, revision: 3 + position },
    positionStatus: 200,
    status: 200,
  }
  const fetcher = vi.fn(async (url: string) => {
    switch (url) {
      case '/api/v1/adventure': return readResponse(server.game)
      case '/api/v1/adventure/advance': return Response.json(server.game)
      case '/api/v1/adventure/finish':
        server.game = { ...journey('finished', 5), revision: server.game.revision + 1 }
        return Response.json(server.game)
      case '/api/v1/session': return Response.json(server.session, { status: server.status })
      case '/api/v1/trips?period=current':
        return Response.json({ items: [{ ...server.game, destination: 'Ярославль', tripId: trip.tripId }] })
      case '/api/v1/trips/' + trip.tripId:
        return Response.json({ ...trip, adventure: server.game, map: server.tripMap, sequence: server.game.position })
      case '/api/v1/trips/' + trip.tripId + '/position':
        return Response.json({ ...server.position, updatedAt: trip.updatedAt, map: server.map,
          sequence: server.sequence }, { status: server.positionStatus })
      default: throw new Error(url)
    }
  })
  vi.stubGlobal('fetch', fetcher)
  const client = createAdventureClient()
  return { server, client, state: client.getSnapshot, calls: () => fetcher.mock.calls.map(([url]) => url) }
}

const reads = ['/api/v1/adventure', '/api/v1/session', '/api/v1/trips/trip-01', '/api/v1/trips/trip-01/position']

it('после POST сверяет кадр с координатами /position без новой подписки и игнорирует старые и чужие кадры', async () => {
  const { client, server, state, calls } = setup()
  const coordinates = { lat: 56.30197, lon: 38.13663 }
  Object.assign(server.tripMap.points[0]!, { lat: 56.31, lon: 38.13 })
  server.tripMap.line[1] = { lat: 56.31, lon: 38.13 }
  Object.assign(server.map.points[0]!, coordinates)
  server.map.line[1] = coordinates
  await client.load()
  expect(state().tracking?.map.points[0]).toMatchObject(coordinates)
  const ws = Socket.all[0]!
  expect(ws.url).toBe('wss://nomads.devs.li/api/v1/trip-events')
  expect(ws.send).toHaveBeenCalledWith(JSON.stringify({ type: 'subscribe', tripId: trip.tripId, after: 0 }))
  server.game = journey('travelling', 1)
  await client.send(state().adventure!, { action: 'advance' })
  ws.emit({ ...event, coordinates })
  expect(state()).toMatchObject({ positionTime: event.occurredAt, tracking: { sequence: 1 }, adventure: { position: 1 } })
  const snapshot = state()
  ws.emit(event)
  ws.emit({ ...event, sequence: 0 })
  ws.emit({ ...event, tripId: 'other', sequence: 2 })
  expect(state()).toBe(snapshot)
  expect(calls()).toEqual([...reads, '/api/v1/adventure/advance'])
  expect(ws.close).not.toHaveBeenCalled()
  expect(Socket.all).toHaveLength(1)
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
    server.position.revision = server.game.revision
    server.sequence = 1
    await vi.advanceTimersByTimeAsync(0)
    expect(state()).toMatchObject({ paused: false, adventure: { position: 1 } })
    expect(Socket.all[1]!.send).toHaveBeenCalledWith(JSON.stringify({ type: 'subscribe', tripId: trip.tripId, after: 1 }))
    expect(calls()).toEqual([...reads, ...reads])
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
  expect(calls().slice(5)).toEqual(reads)
  expect(state().paused).toBe(false)
  Socket.all[1]!.onclose!({ code: 1008 })
  await vi.advanceTimersByTimeAsync(60000)
  expect(state().adventure).toBeUndefined()
  expect(Socket.all).toHaveLength(2)
})

it('не раскрывает личную карту как гостевую при истечении сессии между двумя чтениями', async () => {
  const { client, state } = setup(2)
  vi.mocked(fetch).mockResolvedValueOnce(readResponse(journey('travelling', 2)))
    .mockResolvedValueOnce(Response.json({ code: 'login_required' }, { status: 401 }))
    .mockResolvedValueOnce(newSessionResponse())
  await client.load()
  expect(fetch).toHaveBeenCalledTimes(3)
  expect(state().adventure).toBeUndefined()
  expect(state().generation).toBeUndefined()
  expect(Socket.all).toHaveLength(0)
})

it.each(['storage', 'command'])('после смены сессии закрывает карту и не отправляет шаг из старой поездки (%s)', async trigger => {
  const { client, state, calls } = setup()
  await client.load()
  const previous = state().adventure!
  const other = createAdventureClient()
  vi.mocked(fetch).mockResolvedValueOnce(newSessionResponse())
  await other.load()
  if (trigger === 'storage') {
    window.dispatchEvent(new StorageEvent('storage'))
    expect(state().adventure).toBeUndefined()
  }
  await client.send(previous, { action: 'advance' })
  expect(calls()).toEqual([...reads, '/api/v1/adventure'])
  expect(Socket.all[0]!.close).toHaveBeenCalledOnce()
  expect(state().adventure).toBeUndefined()
  expect(state().tracking).toBeUndefined()
  expect(state().generation).toBeUndefined()
  other.dispose()
  client.dispose()
})

it('после завершения поездки реагирует на смену сессии, но не на постороннюю запись', async () => {
  const { client, state } = setup(5)
  await client.load()
  await client.send(state().adventure!, { action: 'finish' })
  window.dispatchEvent(new StorageEvent('storage', { key: 'other' }))
  expect(state().adventure?.stage).toBe('finished')
  const other = createAdventureClient()
  vi.mocked(fetch).mockResolvedValueOnce(newSessionResponse())
  await other.load()
  window.dispatchEvent(new StorageEvent('storage'))
  expect(state().adventure).toBeUndefined()
  expect(Socket.all).toHaveLength(1)
  other.dispose()
  client.dispose()
})

it('если другая вкладка сменила сессию во время чтения позиции, не открывает старую подписку', async () => {
  const { client, state } = setup()
  const fetcher = vi.mocked(fetch)
  const original = fetcher.getMockImplementation()!
  fetcher.mockImplementation(async (url, options) => {
    const reply = await original(url, options)
    if (String(url).endsWith('/position')) {
      fetcher.mockResolvedValueOnce(newSessionResponse())
      const other = createAdventureClient()
      await other.load()
      other.dispose()
    }
    return reply
  })
  await client.load()
  expect(state().adventure).toBeUndefined()
  expect(state().tracking).toBeUndefined()
  expect(Socket.all).toHaveLength(0)
  client.dispose()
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

it.each(['order', 'coordinate', 'sequence', 'revision', 'routeVersion', 'tripId', '403'])('не возобновляет движение с поврежденным снимком (%s)', async problem => {
  const { client, server, state } = setup(1)
  await client.load()
  if (problem === 'order') server.map.points.reverse()
  if (problem === 'coordinate') server.map.line[0]!.lat = 100
  if (problem === 'sequence') server.sequence = 0
  if (problem === 'revision') server.position.revision++
  if (problem === 'routeVersion') server.position.routeVersion = 'other'
  if (problem === 'tripId') server.position.tripId = 'other'
  if (problem === '403') server.positionStatus = 403
  await client.load()
  expect(state().paused).toBe(true)
  if (problem === '403' || problem === 'tripId') expect(state().adventure).toBeUndefined()
  else expect(state().adventure?.position).toBe(1)
  expect(state().warning).toBeTruthy()
  expect(Socket.all).toHaveLength(1)
  client.dispose()
})

it.each(['idleExpiresAt', 'expiresAt'] as const)('закрывает финал точно в %s после пятой точки без новых действий', async limit => {
  const { server, client, state, calls } = setup(5)
  server.session[limit] = new Date(Date.now() + 5000).toISOString()
  await client.load()
  await client.send(state().adventure!, { action: 'finish' })
  expect(Socket.all[0]!.close).toHaveBeenCalledOnce()
  expect(state().tracking).toBeUndefined()
  await vi.advanceTimersByTimeAsync(4999)
  expect(state().adventure?.stage).toBe('finished')
  await vi.advanceTimersByTimeAsync(1)
  expect(state().adventure).toBeUndefined()
  expect(calls()).toEqual([...reads, '/api/v1/adventure/finish'])
})

it.each(['account', 'generation', 'stage', 'revision'])('не показывает финал до сверки игры после GET /session (%s)', async change => {
  const { client, state, calls } = setup()
  const final = journey('finished', 5)
  const confirmation = Promise.withResolvers<Response>()
  vi.mocked(fetch)
    .mockResolvedValueOnce(readResponse(final))
    .mockResolvedValueOnce(Response.json({ ...session, accountId: 'owner-2', tripId: undefined }))
    .mockReturnValueOnce(confirmation.promise)
  const loading = client.load()
  await vi.waitFor(() => expect(calls()).toHaveLength(3))
  expect(state().adventure).toBeUndefined()
  confirmation.resolve(change === 'account' ? newSessionResponse() :
    change === 'generation' ? readResponse(final, 'b'.repeat(43)) :
    change === 'stage' ? readResponse({ ...journey('travelling', 5), revision: final.revision }) :
    readResponse({ ...final, revision: final.revision + 1 }))
  await loading
  expect(calls()).toEqual(['/api/v1/adventure', '/api/v1/session', '/api/v1/adventure'])
  expect(state().adventure).toBeUndefined()
  expect(state().generation).toBeUndefined()
  expect(state().warning).toContain('Доступ')
  expect(Socket.all).toHaveLength(0)
  client.dispose()
})

it.each(['offline', 'tab', 'cache', 'valid'])('после finish повторно проверяет доступ к итогу без команды и подписки (%s)', async reason => {
  const { server, client, state, calls } = setup(5)
  await client.load()
  await client.send(state().adventure!, { action: 'finish' })
  expect(state().adventure?.stage).toBe('finished')
  if (reason === 'offline' || reason === 'valid') {
    client.disconnect()
    if (reason === 'offline') server.status = 401
    client.reconnect()
  } else {
    if (reason === 'tab') server.session.accountId = 'owner-2'
    else server.session.offlineBinding = 'other'
    if (reason === 'tab') document.dispatchEvent(new Event('visibilitychange'))
    else window.dispatchEvent(new PageTransitionEvent('pageshow', { persisted: true }))
  }
  await vi.waitFor(() => expect(state().pending).toBeNull())
  expect(calls().slice(reads.length + 1)).toContain('/api/v1/session')
  expect(calls().filter(url => url.endsWith('/finish'))).toHaveLength(1)
  expect(Socket.all).toHaveLength(1)
  expect(Socket.all[0]!.close).toHaveBeenCalledOnce()
  if (reason === 'valid') {
    expect(state().adventure).toEqual(server.game)
    expect(state().warning).toBe('')
  } else {
    expect(state().adventure).toBeUndefined()
    expect(state().generation).toBeUndefined()
  }
  client.dispose()
})

function delayFinalConfirmation(final: ReturnType<typeof journey>) {
  const pending = Promise.withResolvers<void>()
  const body = Promise.withResolvers<typeof final>()
  const delayed = readResponse(final)
  delayed.json = () => { pending.resolve(); return body.promise }
  vi.mocked(fetch)
    .mockResolvedValueOnce(readResponse(final))
    .mockResolvedValueOnce(Response.json(session))
    .mockResolvedValueOnce(delayed)
  return { pending: pending.promise, release: () => body.resolve(final) }
}

it('при повторном возврате после выхода отменяет старую сверку финала и читает новую сессию', async () => {
  const { server, client, state, calls } = setup(5)
  await client.load()
  await client.send(state().adventure!, { action: 'finish' })
  const delayed = delayFinalConfirmation(server.game)
  document.dispatchEvent(new Event('visibilitychange'))
  await delayed.pending
  expect(state().adventure).toBeUndefined()
  const signal = vi.mocked(fetch).mock.calls.at(-1)![1]?.signal
  vi.mocked(fetch).mockResolvedValueOnce(newSessionResponse())
  document.dispatchEvent(new Event('visibilitychange'))
  delayed.release()
  await vi.waitFor(() => expect(state().pending).toBeNull())
  expect(signal?.aborted).toBe(true)
  expect(state().adventure?.stage).toBe('form')
  expect(calls().slice(reads.length)).toEqual([
    '/api/v1/adventure/finish', '/api/v1/adventure', '/api/v1/session', '/api/v1/adventure', '/api/v1/adventure',
  ])
  expect(Socket.all).toHaveLength(1)
  client.dispose()
})

it('обрыв при первом подтверждении финала отменяет запрос до показа личных данных', async () => {
  const { server, client, state, calls } = setup(5)
  server.game = journey('finished', 5)
  const delayed = delayFinalConfirmation(server.game)
  const loading = client.load()
  await delayed.pending
  const signal = vi.mocked(fetch).mock.calls.at(-1)![1]?.signal
  const online = vi.spyOn(navigator, 'onLine', 'get').mockReturnValue(false)
  client.disconnect()
  delayed.release()
  await loading
  expect(signal?.aborted).toBe(true)
  expect(state().adventure).toBeUndefined()
  expect(state().warning).toContain('Нет связи')
  online.mockReturnValue(true)
  client.reconnect()
  await vi.waitFor(() => expect(state().adventure).toEqual(server.game))
  expect(calls()).toEqual(Array(2).fill(['/api/v1/adventure', '/api/v1/session', '/api/v1/adventure']).flat())
  expect(Socket.all).toHaveLength(0)
  client.dispose()
})

it('при повторном обрыве не показывает запоздалый финал и после восстановления сверяет доступ заново', async () => {
  const { server, client, state, calls } = setup(5)
  server.game = journey('finished', 5)
  await client.load()
  expect(state().adventure?.stage).toBe('finished')
  const delayed = Promise.withResolvers<Response>()
  vi.mocked(fetch).mockReturnValueOnce(delayed.promise)
  client.disconnect()
  client.reconnect()
  await vi.waitFor(() => expect(calls()).toHaveLength(4))
  expect(state().adventure).toBeUndefined()
  client.disconnect()
  delayed.resolve(readResponse(server.game))
  await vi.advanceTimersByTimeAsync(0)
  expect(state().adventure).toBeUndefined()
  client.reconnect()
  await vi.waitFor(() => expect(state().adventure).toEqual(server.game))
  expect(Socket.all).toHaveLength(0)
  client.dispose()
})

it('при загрузке сразу на финале проверяет срок без подписки', async () => {
  const { server, client, state, calls } = setup(5)
  server.game = journey('finished', 5)
  await client.load()
  expect(state().adventure?.stage).toBe('finished')
  expect(Socket.all).toHaveLength(0)
  await vi.advanceTimersByTimeAsync(Date.parse(session.idleExpiresAt) - Date.now())
  expect(state().adventure).toBeUndefined()
  expect(calls()).toEqual(['/api/v1/adventure', '/api/v1/session', '/api/v1/adventure'])
})

it('повторяет сверку без прогресса через 1 и 2 секунды и снимает задержку после нового шага', async () => {
  const { client, server, calls } = setup()
  await client.load()
  const gap = () => Socket.all.at(-1)!.emit({ ...event, sequence: 4 })
  gap()
  await vi.advanceTimersByTimeAsync(0)
  expect(Socket.all).toHaveLength(2)
  for (const [i, delay] of [1000, 2000].entries()) {
    gap()
    await vi.advanceTimersByTimeAsync(delay - 1)
    expect(calls()).toHaveLength(reads.length * (i + 2))
    if (i === 1) {
      server.game = journey('travelling', 1)
      server.sequence = 1
      server.position.revision = server.game.revision
    }
    await vi.advanceTimersByTimeAsync(1)
    expect(Socket.all).toHaveLength(i + 3)
  }
  gap()
  await vi.advanceTimersByTimeAsync(0)
  expect(Socket.all).toHaveLength(5)
  client.dispose()
})

it.each(['travelling', 'finished'] as const)('посторонняя запись при восстановлении %s не закрывает поездку', async stage => {
  const { client, server, state } = setup(5)
  server.game = journey(stage, 5)
  const previous = localStorage.getItem(generationKey)
  localStorage.setItem(generationKey, 'existing')
  try {
    const original = vi.mocked(fetch).getMockImplementation()!
    let reads = 0
    vi.mocked(fetch).mockImplementation(async (url, options) => {
      const response = await original(url, options)
      if (String(url).endsWith('/position') || (url === '/api/v1/adventure' && ++reads === 2)) {
        window.dispatchEvent(new StorageEvent('storage', { key: storage.marker }))
      }
      return response
    })
    await client.load()
    expect(state().adventure?.stage).toBe(stage)
    expect(state().warning).toBe('')
  } finally {
    client.dispose()
    if (previous === null) localStorage.removeItem(generationKey)
    else localStorage.setItem(generationKey, previous)
  }
})

it.each([
  ['401', true], ['403', true], ['404', true], ['410', true], ['503', false],
  ['account', true], ['binding', true], ['role', true],
  ['other-copy', false], ['new-binding', false], ['1008', false], ['logout', true],
] as const)('проверяет привязку копии до отзыва доступа (%s)', async (reason, expired) => {
  const { client, server, state } = setup()
  await client.load()
  const saved = { ...session }
  if (reason === 'other-copy') saved.accountId = 'another'
  if (reason === 'new-binding') saved.offlineBinding = 'another'
  localStorage.setItem(storage.marker, storage.ownerKey(saved) + '1:revision')
  const listener = vi.fn()
  window.addEventListener('account-expired', listener)
  try {
    if (reason === 'account') server.session.accountId = 'another'
    else if (reason === 'binding') server.session.offlineBinding = 'another'
    else if (reason === 'role') server.session.role = 'manager'
    else if (reason !== '1008') server.status = Number(reason) || 401
    if (reason === 'logout' || reason === '1008') {
      Socket.all[0]!.onclose!({ code: 1008 })
      await vi.advanceTimersByTimeAsync(0)
    } else await client.load()
    expect(listener).toHaveBeenCalledTimes(expired ? 1 : 0)
    if (reason === '503') expect(state().adventure?.stage).toBe('travelling')
    else expect(state().adventure).toBeUndefined()
  } finally {
    window.removeEventListener('account-expired', listener)
    localStorage.removeItem(storage.marker)
    client.dispose()
  }
})

it.each([trip.tripId, 'trip-02'])('при отказе по поездке сверяет ID сохраненной копии %s', async tripId => {
  const { client, server } = setup()
  await client.load()
  const owner = { ...session, until: Date.parse(session.idleExpiresAt) }
  localStorage.setItem(storage.marker, storage.binding(owner) + ':revision')
  const listener = vi.fn()
  const logout = vi.fn()
  window.addEventListener('account-expired', logout)
  window.addEventListener('offline-owner-changed', listener)
  vi.spyOn(storage, 'readCopy').mockResolvedValue({
    owner, files: [], savedAt: Date.now(),
    trip: { ...trip, tripId, adventure: parseAdventure(trip.adventure) as Journey },
  })
  try {
    server.positionStatus = 403
    await client.load()
    await vi.advanceTimersByTimeAsync(0)
    expect(logout).not.toHaveBeenCalled()
    expect(listener).toHaveBeenCalledTimes(tripId === trip.tripId ? 1 : 0)
  } finally {
    window.removeEventListener('account-expired', logout)
    window.removeEventListener('offline-owner-changed', listener)
    localStorage.removeItem(storage.marker)
    client.dispose()
  }
})

it.each([200, 401])('при замене игровой сессии в соседней вкладке проверяет аккаунт (%i)', async status => {
  const { client, server, state } = setup()
  await client.load()
  const previous = localStorage.getItem(generationKey)
  localStorage.setItem(storage.marker, storage.ownerKey(session) + '1:revision')
  const listener = vi.fn()
  window.addEventListener('account-expired', listener)
  try {
    server.status = status
    localStorage.setItem(generationKey, 'next-session')
    window.dispatchEvent(new StorageEvent('storage', { key: generationKey }))
    await vi.advanceTimersByTimeAsync(0)
    expect(state().adventure).toBeUndefined()
    expect(listener).toHaveBeenCalledTimes(status === 401 ? 1 : 0)
  } finally {
    window.removeEventListener('account-expired', listener)
    localStorage.removeItem(storage.marker)
    if (previous === null) localStorage.removeItem(generationKey)
    else localStorage.setItem(generationKey, previous)
    client.dispose()
  }
})

it.each([409, 503])('при возврате к карте после %i сверяет сессию без повтора шага', async status => {
  const { client, state, calls, server } = setup(2)
  await client.load()
  vi.mocked(fetch).mockResolvedValueOnce(new Response(null, { status }))
  await client.send(state().adventure!, { action: 'advance' })
  server.status = 401
  document.dispatchEvent(new Event('visibilitychange'))
  await vi.advanceTimersByTimeAsync(0)
  expect(state().adventure).toBeUndefined()
  expect(calls().filter(path => path.endsWith('/advance'))).toHaveLength(1)
  client.dispose()
})

it.each(['finish', 'read'])('возврат во время перехода к финалу отменяет показ старой карточки (%s)', async mode => {
  const { client, state, calls, server } = setup(5)
  await client.load()
  server.game = { ...journey('finished', 5), revision: server.game.revision + 1 }
  const sent = Promise.withResolvers<void>()
  const reply = Promise.withResolvers<Response>()
  if (mode === 'read') {
    vi.mocked(fetch).mockResolvedValueOnce(readResponse(server.game)).mockResolvedValueOnce(Response.json(session))
  }
  vi.mocked(fetch).mockImplementationOnce(() => { sent.resolve(); return reply.promise })
  const visible: string[] = []
  client.subscribe(() => { if (state().adventure) visible.push(state().adventure!.stage) })
  const result = mode === 'read' ? client.load() : client.send(state().adventure!, { action: 'finish' })
  await sent.promise
  server.status = 401
  document.dispatchEvent(new Event('visibilitychange'))
  reply.resolve(readResponse(server.game))
  await result
  await vi.advanceTimersByTimeAsync(0)
  expect(visible).not.toContain('finished')
  expect(state().adventure).toBeUndefined()
  expect(calls().filter(path => path.endsWith('/finish'))).toHaveLength(mode === 'read' ? 0 : 1)
  client.dispose()
})

it('при 503 во время подтверждения финала оставляет возможность повторной проверки', async () => {
  const { client, server, state } = setup(5)
  server.game = journey('finished', 5)
  vi.mocked(fetch).mockResolvedValueOnce(readResponse(server.game)).mockResolvedValueOnce(Response.json(session))
    .mockResolvedValueOnce(new Response(null, { status: 503 }))
  await client.load()
  expect(state().adventure).toBeUndefined()
  expect(state().warning).toMatch(/соединение|временно/)
  document.dispatchEvent(new Event('visibilitychange'))
  await vi.advanceTimersByTimeAsync(0)
  expect(state().adventure?.stage).toBe('finished')
  client.dispose()
})

it('закрывает только соответствующую поездку при отзыве прав офлайн-копии', async () => {
  const { client, state } = setup()
  await client.load()
  const deny = (detail: unknown) => window.dispatchEvent(new CustomEvent('offline-access-lost', { detail }))
  deny({ ...session, tripId: 'other' })
  deny({ ...session, offlineBinding: 'new' })
  expect(state().adventure).toBeDefined()
  deny(session)
  expect(state().adventure).toBeUndefined()
  expect(Socket.all[0]!.close).toHaveBeenCalledOnce()
  client.dispose()
})

it('не прерывает шаг при запоздалом кадре и принимает время текущей позиции', async () => {
  const { client, state, server, calls } = setup()
  await client.load()
  for (const n of [1, 2]) {
    server.game = journey('travelling', n)
    await client.send(state().adventure!, { action: 'advance' })
  }
  const ws = Socket.all[0]!
  const previous = state()
  ws.emit(event)
  expect(state()).toBe(previous)
  const { lat, lon } = server.map.points[1]!
  ws.emit({ ...event, position: 2, sequence: 2, revision: 5, pointId: 'p2', coordinates: { lat, lon } })
  expect(state().tracking?.sequence).toBe(2)
  expect(state().positionTime).toBe(event.occurredAt)
  expect(ws.close).not.toHaveBeenCalled()
  expect(calls()).toHaveLength(6)
  client.dispose()
})

it('ждет фактического истечения длинной сессии', async () => {
  const { server, client, state } = setup()
  const ttl = 30 * 86400000
  server.session.expiresAt = server.session.idleExpiresAt = new Date(Date.now() + ttl).toISOString()
  await client.load()
  await vi.advanceTimersByTimeAsync(ttl - 1)
  expect(state().adventure).toBeDefined()
  await vi.advanceTimersByTimeAsync(1)
  expect(state().adventure).toBeUndefined()
  client.dispose()
})

it('дает отдельное время на чтение каждого снимка при медленной связи', async () => {
  const { server, client, state } = setup()
  delete server.session.tripId
  const original = vi.mocked(fetch).getMockImplementation()!
  vi.mocked(fetch).mockImplementation(async (url, options) => {
    await new Promise(resolve => setTimeout(resolve, 1700))
    return original(url, options)
  })
  const loaded = client.load()
  await vi.advanceTimersByTimeAsync(9000)
  await loaded
  expect(state().paused).toBe(false)
  expect(Socket.all).toHaveLength(1)
  client.dispose()
})

function withTrip(game: unknown, tripId: string) {
  const response = readResponse(game)
  response.headers.set('X-Adventure-Trip', tripId)
  return response
}

it('восстанавливает поездку по привязке игры без поиска по городу', async () => {
  const { server, client, calls, state } = setup()
  delete server.session.tripId
  vi.mocked(fetch).mockResolvedValueOnce(withTrip(server.game, trip.tripId))
  await client.load()
  expect(calls()).toEqual(reads)
  expect(state().tracking?.tripId).toBe(trip.tripId)
  client.dispose()
})

it.each([401, 404, 200])('не переводит личную игру в гостевую при несовместимом ответе сессии %s', async status => {
  const { server, client, state } = setup()
  vi.mocked(fetch).mockResolvedValueOnce(withTrip(server.game, 'trip-02'))
    .mockResolvedValueOnce(Response.json(status === 200 ? session : { code: 'login_required' }, { status }))
  await client.load()
  expect(state().adventure).toBeUndefined()
  expect(state().warning).toContain('Доступ')
  expect(Socket.all).toHaveLength(0)
  client.dispose()
})

it.each(['guest', 'trip-02'])('отклоняет чужую привязку %s при старте из заказа', async id => {
  const { server, client, state } = setup()
  vi.mocked(fetch).mockResolvedValueOnce(readResponse(journey('revealed')))
    .mockResolvedValueOnce(withTrip(server.game, id))
  await client.load()
  await client.send(state().adventure!, { action: 'start', checkout: session })
  expect(state().adventure).toBeUndefined()
  expect(state().warning).toContain('Доступ')
  expect(Socket.all).toHaveLength(0)
  client.dispose()
})

it('при активном входе запускает и восстанавливает гостевую игру без поездок аккаунта', async () => {
  vi.stubEnv('MODE', 'game-demo')
  const { server, client, state, calls } = setup()
  try {
    delete server.session.tripId
    vi.mocked(fetch).mockResolvedValueOnce(readResponse(journey('revealed')))
      .mockResolvedValueOnce(withTrip(server.game, 'guest'))
      .mockResolvedValueOnce(withTrip(server.game, 'guest'))
    await client.load()
    await client.send(state().adventure!, { action: 'start', demo: true })
    expect(state().adventure?.stage).toBe('travelling')
    await client.load()
    expect(state().adventure?.stage).toBe('travelling')
    expect(calls()).toEqual(['/api/v1/adventure', '/api/v1/adventure/start', '/api/v1/adventure'])
    expect(Socket.all).toHaveLength(0)
  } finally {
    client.dispose()
    vi.unstubAllEnvs()
  }
})

it.each([true, false])('без заголовка требует единственного совпадения снимка в одном городе (дубль %s)', async duplicate => {
  const { server, client, state, calls } = setup()
  delete server.session.tripId
  const items = ['trip-02', trip.tripId].map(tripId => ({
    tripId, destination: server.game.route.destination, stage: 'travelling',
  }))
  vi.mocked(fetch).mockResolvedValueOnce(readResponse(server.game))
    .mockResolvedValueOnce(Response.json(server.session))
    .mockResolvedValueOnce(Response.json({ items }))
    .mockResolvedValueOnce(Response.json({ ...trip, tripId: 'trip-02', sequence: 0,
      adventure: { ...server.game, revision: server.game.revision + Number(!duplicate) } }))
  await client.load()
  expect(calls().filter(path => path === reads[2])).toHaveLength(1)
  if (duplicate) {
    expect(state().adventure).toBeUndefined()
    expect(Socket.all).toHaveLength(0)
  } else {
    expect(state().tracking?.tripId).toBe(trip.tripId)
    expect(Socket.all).toHaveLength(1)
  }
  client.dispose()
})

it.each([true, false])('подписывается на новую поездку после перезапуска в другой вкладке (заголовок %s)', async header => {
  const { server, client, state, calls } = setup(1)
  await client.load()
  const next = journey('travelling')
  next.revision = 8
  next.route.destination = 'Тула'
  const tripId = 'trip-02'
  const api = vi.mocked(fetch)
  api.mockResolvedValueOnce(header ? withTrip(next, tripId) : readResponse(next))
    .mockResolvedValueOnce(Response.json({ ...session, tripId: undefined }))
  if (!header) api.mockResolvedValueOnce(Response.json({ items: [{ tripId, stage: 'travelling', destination: 'Тула' }] }))
  api.mockResolvedValueOnce(Response.json({ ...trip, tripId, adventure: next, sequence: 0 }))
    .mockResolvedValueOnce(Response.json({ ...server.position, tripId, revision: next.revision,
      updatedAt: trip.updatedAt, map: server.map, sequence: 0 }))
  await client.load()
  expect(calls().slice(-2)).toEqual(['/api/v1/trips/trip-02', '/api/v1/trips/trip-02/position'])
  expect(state().tracking).toMatchObject({ tripId, sequence: 0 })
  expect(Socket.all[0]!.close).toHaveBeenCalledOnce()
  expect(Socket.all[1]!.send).toHaveBeenCalledWith(JSON.stringify({ type: 'subscribe', tripId, after: 0 }))
  client.dispose()
})

it.each([401, 200, 503])('после 1008 без копии оповещает соседей только при подтвержденном выходе (%i)', async status => {
  const { client, server, calls } = setup()
  const posted = vi.fn()
  vi.stubGlobal('BroadcastChannel', class {
    name: string
    constructor(name: string) { this.name = name }
    postMessage(data: unknown) { posted(this.name, data) }
    close() {}
  })
  await client.load()
  server.status = status
  Socket.all[0]!.onclose!({ code: 1008 })
  await vi.advanceTimersByTimeAsync(0)
  expect(calls().slice(reads.length)).toEqual(['/api/v1/session'])
  expect(posted.mock.calls).toEqual(status === 401 ? [['tutu:offline:access-lost', {
    accountId: session.accountId, offlineBinding: session.offlineBinding,
  }]] : [])
  client.dispose()
})

it.each([401, 200, 503])('при замене игры во время проверки финала отдельно проверяет владельца копии (%i)', async status => {
  const { client, state, server, calls } = setup(5)
  server.game = journey('finished', 5)
  const expired = vi.fn()
  const previous = localStorage.getItem(generationKey)
  localStorage.setItem(storage.marker, storage.ownerKey(session) + '1:revision')
  window.addEventListener('account-expired', expired)
  try {
    vi.mocked(fetch).mockResolvedValueOnce(withTrip(server.game, trip.tripId))
      .mockResolvedValueOnce(Response.json(session))
      .mockResolvedValueOnce(newSessionResponse())
    server.status = status
    await client.load()
    await vi.advanceTimersByTimeAsync(0)
    expect(state().adventure).toBeUndefined()
    expect(calls()).toEqual(['/api/v1/adventure', '/api/v1/session', '/api/v1/adventure', '/api/v1/session'])
    expect(expired).toHaveBeenCalledTimes(status === 401 ? 1 : 0)
  } finally {
    window.removeEventListener('account-expired', expired)
    localStorage.removeItem(storage.marker)
    if (previous === null) localStorage.removeItem(generationKey)
    else localStorage.setItem(generationKey, previous)
    client.dispose()
  }
})

it.each(['logout', 'valid', 'timeout', 'restart', '422'] as const)(
  'при возврате во время сброса скрывает финал и проверяет результат без повтора POST (%s)', async mode => {
    const { client, state, server, calls } = setup(5)
    server.game = journey('finished', 5)
    await client.load()
    const reply = Promise.withResolvers<Response>()
    const sent = Promise.withResolvers<void>()
    vi.mocked(fetch).mockImplementationOnce(() => { sent.resolve(); return reply.promise })
    const pending = client.send(state().adventure!, { action: 'restart' })
    await sent.promise
    if (mode === 'logout' || mode === 'timeout') server.status = 401
    document.dispatchEvent(new Event('visibilitychange'))
    const whilePending = state().adventure
    const sentCalls = calls().slice(3)
    if (mode === 'timeout') await vi.advanceTimersByTimeAsync(8100)
    const reset = { ...form, revision: server.game.revision + 1 }
    if (mode === 'restart') vi.mocked(fetch).mockResolvedValueOnce(readResponse(reset))
    reply.resolve(mode === 'restart' || mode === 'timeout' ? Response.json(reset) :
      Response.json({ fields: { body: 'Ошибка' } }, { status: mode === '422' ? 422 : 503 }))
    await pending
    expect(whilePending).toBeUndefined()
    expect(sentCalls).toEqual(['/api/v1/adventure/restart'])
    await vi.waitFor(() => expect(state().pending).toBeNull())
    expect(calls().slice(3, 5)).toEqual(['/api/v1/adventure/restart', '/api/v1/adventure'])
    expect(calls().filter(url => url.endsWith('/restart'))).toHaveLength(1)
    if (mode === 'logout' || mode === 'timeout') expect(state().adventure).toBeUndefined()
    else expect(state().adventure?.stage).toBe(mode === 'restart' ? 'form' : 'finished')
    client.dispose()
  })

it.each(['queued', 'rejected'])('при возврате во время finish восстанавливает экран после отмены или отказа (%s)', async mode => {
  const { client, state, calls } = setup(5)
  await client.load()
  const ready = Promise.withResolvers<void>()
  const release = Promise.withResolvers<void>()
  if (mode === 'queued') {
    void navigator.locks.request('tutu:adventure:read', () => {
      ready.resolve()
      return release.promise
    })
    await ready.promise
  } else {
    vi.mocked(fetch).mockImplementationOnce(async () => {
      ready.resolve()
      await release.promise
      return Response.json({ fields: { body: 'Ошибка' } }, { status: 422 })
    })
  }
  const result = client.send(state().adventure!, { action: 'finish' })
  await ready.promise
  document.dispatchEvent(new Event('visibilitychange'))
  release.resolve()
  await result
  await vi.waitFor(() => expect(state().pending).toBeNull())
  expect(state().adventure?.stage).toBe('travelling')
  expect(calls().slice(-4)).toEqual(reads)
  expect(calls().filter(path => path.endsWith('/finish'))).toHaveLength(mode === 'queued' ? 0 : 1)
  client.dispose()
})

it('при смене профиля закрывает подписку и сбрасывает позицию прежней поездки', async () => {
  const { client, state, calls } = setup(2)
  await client.load()
  const before = calls()
  expect(state().tracking).toBeDefined()
  client.forget()
  expect(Socket.all[0]!.close).toHaveBeenCalledTimes(1)
  expect(state()).toMatchObject({ adventure: undefined, tracking: undefined, positionTime: undefined })
  document.dispatchEvent(new Event('visibilitychange'))
  client.reconnect()
  await vi.advanceTimersByTimeAsync(1000)
  expect(calls()).toEqual(before)
  client.dispose()
})
