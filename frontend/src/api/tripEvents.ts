import { isText, parseAdventure, type Journey, type OwnerBinding } from './adventure'
import { stopSegments } from './routeGeometry'

export type Coordinate = { lat: number; lon: number }
export type Geometry = { points: (Coordinate & { pointId: string })[]; line: Coordinate[]; originName?: string }
export type Travelling = Extract<Journey, { stage: 'travelling' }>
export type OwnerAccess = OwnerBinding & { tripId?: string; expires: number; absoluteExpires: number }
export type Tracking = {
  tripId: string
  sequence: number
  updatedAt: string
  map: Geometry
}

export class AccessLost extends Error {
  readonly tripId?: string

  constructor(tripId?: string) {
    super()
    this.tripId = tripId
  }
}
export class AccountLost extends AccessLost {}

function time(value: string) {
  return isText(value) && /^\d{4}-\d\d-\d\dT.*(Z|[+-]\d\d:\d\d)$/.test(value) ? Date.parse(value) : NaN
}

function coordinate(point: Coordinate) {
  return Number.isFinite(point?.lat) && Math.abs(point.lat) <= 90 &&
    Number.isFinite(point.lon) && Math.abs(point.lon) <= 180
}

function validMap(map: Geometry, game: Travelling) {
  return Array.isArray(map?.line) && map.line.length >= 2 && map.line.every(coordinate) &&
    Array.isArray(map.points) && map.points.length === game.route.points.length &&
    map.points.every((p, i) => coordinate(p) && p.pointId === game.route.points[i]?.pointId) &&
    stopSegments(map) !== undefined
}

type AccessCheck = { confirmGuest?: () => Promise<void>; tripId?: string }

async function get(path: string, signal: AbortSignal, { confirmGuest, tripId }: AccessCheck = {}) {
  const response = await fetch('/api/v1/' + path, { signal, cache: 'no-store', credentials: 'same-origin' })
  // Игровой сервер без API аккаунтов возвращает 404 на /session.
  if (confirmGuest && response.status === 404) return
  if (confirmGuest && response.status === 401 && (await response.json().catch(() => null))?.code === 'login_required') {
    await confirmGuest()
    return
  }
  if (response.status === 401) throw new AccountLost()
  if ([403, 404, 410].includes(response.status)) {
    if (path === 'session') throw new AccountLost()
    throw new AccessLost(tripId)
  }
  if (response.status !== 200) throw new Error()
  return response.json()
}

// Для серверов без X-Adventure-Trip проверяем ревизии всех одноименных поездок.
// При неоднозначности не подписываемся на случайную поездку.
async function currentTrip(game: Travelling, signal: AbortSignal, renew: () => void) {
  const candidates = new Set<string>()
  let path = 'trips?period=current'
  const cursors = new Set<string>()
  for (;;) {
    renew()
    const { items, nextCursor } = await get(path, signal)
    if (!Array.isArray(items)) throw new Error()
    for (const item of items) {
      if (item.stage !== 'travelling' || item.destination !== game.route.destination) continue
      if (!validId(item.tripId)) throw new AccessLost()
      candidates.add(item.tripId)
    }
    if (nextCursor === undefined) break
    if (!isText(nextCursor) || cursors.has(nextCursor)) throw new Error()
    cursors.add(nextCursor)
    path = 'trips?period=current&cursor=' + encodeURIComponent(nextCursor)
  }
  let match: Awaited<ReturnType<typeof readTrip>> | undefined
  for (const tripId of candidates) {
    const candidate = await readTrip(tripId, signal, renew)
    if (candidates.size === 1) return candidate
    const { trip } = candidate
    if (trip.adventure?.stage !== 'travelling' || trip.adventure.revision !== game.revision ||
        trip.sequence !== game.position) continue
    if (match) throw new AccessLost()
    match = candidate
  }
  return match
}

async function readTrip(tripId: string, signal: AbortSignal, renew: () => void) {
  if (!validId(tripId)) throw new AccessLost()
  renew()
  const path = 'trips/' + encodeURIComponent(tripId)
  const trip = await get(path, signal, { tripId })
  if (trip.tripId !== tripId) throw new AccessLost()
  return { tripId, path, trip }
}

function validId(id: unknown): id is string {
  return isText(id) && id !== '.' && id !== '..'
}

export async function readOwner(signal: AbortSignal, previous?: OwnerBinding, confirmGuest?: () => Promise<void>): Promise<OwnerAccess | undefined> {
  const session = await get('session', signal, previous ? undefined : { confirmGuest })
  if (session === undefined) return
  const { accountId, offlineBinding, expiresAt, idleExpiresAt } = session
  const absoluteExpires = time(expiresAt)
  const expires = Math.min(absoluteExpires, time(idleExpiresAt))
  if (!isText(accountId) || !isText(offlineBinding) || !isText(session.role) || !Number.isFinite(expires)) throw new AccessLost()
  if (expires <= Date.now() || session.role !== 'user' ||
      (previous && (accountId !== previous.accountId || offlineBinding !== previous.offlineBinding))) {
    throw new AccountLost()
  }
  return { accountId, offlineBinding, expires, absoluteExpires, tripId: session.tripId }
}

export async function readTracking(
  game: Travelling, signal: AbortSignal, owner: Pick<OwnerAccess, 'tripId' | 'expires'>, previous?: Tracking,
  renew: () => void = () => signal.throwIfAborted(),
) {
  const id = owner.tripId ?? previous?.tripId
  if (previous && previous.tripId !== id) throw new AccessLost()
  const current = id === undefined ? await currentTrip(game, signal, renew) : await readTrip(id, signal, renew)
  if (!current || owner.expires <= Date.now()) throw new AccessLost()
  const { tripId, path, trip } = current
  const snapshot = parseAdventure(trip.adventure)
  if (snapshot.stage !== 'travelling' || snapshot.revision !== game.revision ||
      !isText(trip.routeVersion) || trip.sequence !== game.position) throw new Error()

  // Полный снимок может округлять координаты. Карта и кадры используют одну геометрию движения.
  renew()
  const position = await get(path + '/position', signal, { tripId })
  if (position.tripId !== tripId || owner.expires <= Date.now()) throw new AccessLost()
  const { map, updatedAt, sequence } = position
  if (position.routeVersion !== trip.routeVersion || position.revision !== game.revision ||
      sequence !== game.position || sequence < (previous?.sequence ?? 0) ||
      !validMap(map, game) || !Number.isFinite(time(updatedAt))) throw new Error()
  const from = trip.itinerary?.legs?.[0]?.from
  const tracking: Tracking = { tripId, sequence, updatedAt,
    map: { ...map, originName: isText(from) ? from : undefined } }
  return { tracking, snapshot }
}

export function positionEvent(data: string, trip: Tracking, game: Travelling) {
  const event = JSON.parse(data)
  if (event?.tripId !== trip.tripId || event.type !== 'position') return
  if (!Number.isSafeInteger(event.sequence)) throw new Error()
  // HTTP мог уже подтвердить несколько шагов до первого кадра.
  if (event.sequence <= trip.sequence || event.sequence < game.position) return
  const point = trip.map.points[game.position - 1]
  // Событие может опередить ответ POST или прийти из другой вкладки.
  // Принимаем только метаданные уже подтвержденного шага, иначе перечитываем игру.
  if (event.sequence !== game.position || event.revision !== game.revision ||
      event.position !== game.position || !point || event.pointId !== point.pointId ||
      event.coordinates?.lat !== point.lat || event.coordinates?.lon !== point.lon ||
      !Number.isFinite(time(event.occurredAt))) throw new Error()
  return { ...trip, sequence: event.sequence, updatedAt: event.occurredAt as string }
}

export function openEvents(trip: Tracking, onPosition: (data: string) => void, onBreak: (denied: boolean) => void) {
  const url = new URL('/api/v1/trip-events', window.location.href)
  url.protocol = url.protocol === 'https:' ? 'wss:' : 'ws:'
  const socket = new WebSocket(url.href)
  let cancel: () => void
  const ready = new Promise<void>((resolve, reject) => {
    cancel = () => reject(new Error())
    socket.onopen = () => {
      socket.send(JSON.stringify({ type: 'subscribe', tripId: trip.tripId, after: trip.sequence }))
      resolve()
    }
    socket.onmessage = event => onPosition(event.data)
    socket.onclose = event => {
      reject(new Error())
      onBreak(event.code === 1008)
    }
  })
  return {
    ready,
    close() {
      cancel()
      socket.onopen = socket.onclose = socket.onmessage = null
      socket.close()
    },
  }
}
