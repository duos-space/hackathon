import { isText, parseAdventure, type Journey } from '@/api/adventure'
import { cancellationUnavailable } from '@/features/checkout/rules'

type Coordinate = { lat: number; lon: number }
type Leg = { from: string; to: string; departure: string; arrival: string; number: string }
type Itinerary = {
  legs: Leg[]; hotel: string; checkIn: string; checkOut: string; totalKopecks: number; cancellationTerms: string
}
export type Trip = {
  tripId: string; updatedAt: string; orderId?: string; adventure: Journey; itinerary: Itinerary
  map: { points: (Coordinate & { pointId: string })[]; line: Coordinate[] }
}
type Service = {
  serviceId: string; tariff: string; status: string; verification: string
  details: { passengerId?: string; carrier?: string; property?: string; guestIds?: string[] }
}
export type Order = {
  tripId: string; orderId: string; status: string; canCancel?: boolean; services: Service[]; documents: Original[]
  quote: { totalKopecks: number; lines: { serviceId: string; totalKopecks: number }[] }
  paidKopecks: number; refundedKopecks: number; balanceKopecks: number
}
export const kinds = { receipt: 'Квитанция', coupon: 'Купон', voucher: 'Ваучер', admission: 'Допуск' }
export type Original = {
  documentId: string; serviceId: string; passengerId: string; version: number; kind: keyof typeof kinds; checkedAt: string
}
export function check(ok: unknown): asserts ok {
  if (!ok) throw new Error('Неполные данные поездки')
}

export type DocumentOrder = Pick<Order, 'orderId' | 'tripId' | 'services' | 'documents' | 'status'>

export function permitted(order: DocumentOrder) {
  if (order.status === 'cancelled') return []
  return order.documents.filter(doc => {
    const s = order.services.find(item => item.serviceId === doc.serviceId)
    if (!s || s.verification !== 'valid' || ![doc.passengerId, doc.documentId, doc.serviceId].every(isText)
        || !Object.hasOwn(kinds, doc.kind) || !Number.isSafeInteger(doc.version) || doc.version < 1
        || !isText(doc.checkedAt) || !Number.isFinite(Date.parse(doc.checkedAt))) return false
    return doc.kind === 'voucher'
      ? s.status === 'booked' && Array.isArray(s.details.guestIds) && s.details.guestIds.includes(doc.passengerId)
      : s.status === 'issued' && s.details.passengerId === doc.passengerId
  }).map(({ documentId, serviceId, passengerId, version, kind, checkedAt }) =>
    ({ documentId, serviceId, passengerId, version, kind, checkedAt }))
}

function money(value: number) {
  check(Number.isSafeInteger(value) && value >= 0)
  return value
}

function orderView(order: Order) {
  const { orderId, status, quote, paidKopecks, refundedKopecks, balanceKopecks } = order
  check(isText(status) && order.services.length && quote.lines.length === order.services.length)
  const services = order.services.map(({ serviceId, status, tariff, details }) => {
    const line = quote.lines.find(row => row.serviceId === serviceId)
    const label = details.carrier ?? details.property
    check(line && isText(label) && [serviceId, status, tariff].every(isText))
    return { serviceId, status, tariff, label, totalKopecks: money(line.totalKopecks) }
  })
  check(new Set(services.map(s => s.serviceId)).size === services.length &&
    services.reduce((sum, s) => sum + s.totalKopecks, 0) === quote.totalKopecks)
  return {
    orderId, status, services, totalKopecks: money(quote.totalKopecks),
    paidKopecks: money(paidKopecks), refundedKopecks: money(refundedKopecks), balanceKopecks: money(balanceKopecks),
  }
}

function coordinates({ lat, lon }: Coordinate) {
  check(Number.isFinite(lat) && Math.abs(lat) <= 90 && Number.isFinite(lon) && Math.abs(lon) <= 180)
  return { lat, lon }
}

// Валидатор игры проверяет стадии и награды, но оставляет дополнительные поля ответа.
function gameView(value: unknown): Journey {
  const game = parseAdventure(value)
  check(game.stage !== 'form' && game.stage !== 'offers')
  const { revision, stage, position, route, passport } = game
  const points = route.points.map(({ pointId, name, x, y, story, task }) => {
    const point = { pointId, name, x, y }
    if (!task) return point
    const { type, question, attempts, result, options } = task
    return { ...point, story, task: { type, question, attempts, result, options: options.map(({ id, text }) => ({ id, text })) } }
  })
  const common = {
    revision, offers: [] as [], route: { destination: route.destination, points },
    passport: passport.map(({ pointId, title, imagePath }) => ({ pointId, title, imagePath })),
  }
  if (stage === 'revealed') return { ...common, stage, position: 0 }
  if (stage === 'travelling') return { ...common, stage, position }
  const { visitedPointIds, completedCount } = game.summary
  return { ...common, stage, position, summary: { visitedPointIds, completedCount } }
}

export function project(trip: Trip, order?: Order) {
  const { tripId, updatedAt, map, itinerary } = trip
  check(isText(tripId) && isText(updatedAt) && Number.isFinite(Date.parse(updatedAt)) && order?.orderId === trip.orderId &&
    (!order || order.tripId === tripId))
  check(order?.canCancel === undefined || typeof order.canCancel === 'boolean')
  const adventure = gameView(trip.adventure)
  const { hotel, checkIn, checkOut, cancellationTerms, totalKopecks } = itinerary
  check([hotel, cancellationTerms, checkIn, checkOut].every(isText) && Date.parse(checkOut) > Date.parse(checkIn)
    && itinerary.legs.length && map.points.length === adventure.route.points.length && map.line.length >= 2)
  const legs = itinerary.legs.map(({ from, to, departure, arrival, number }) => {
    check([from, to, number, departure, arrival].every(isText) && Date.parse(arrival) > Date.parse(departure))
    return { from, to, departure, arrival, number }
  })
  const points = map.points.map(({ pointId, lat, lon }, i) => {
    check(pointId === adventure.route.points[i]?.pointId)
    return { pointId, ...coordinates({ lat, lon }) }
  })
  return {
    tripId, updatedAt, adventure, map: { points, line: map.line.map(coordinates) },
    itinerary: {
      legs, hotel, checkIn, checkOut, totalKopecks: money(totalKopecks),
      cancellationTerms: order?.canCancel === false ? cancellationUnavailable : cancellationTerms,
    },
    order: order && orderView(order),
  }
}
export type Snapshot = Omit<Trip, 'orderId'> & { order?: ReturnType<typeof orderView> }
