import { isText, parseAdventure, type Journey } from '@/api/adventure'
import type { StaffContext } from './StaffAccess'
import { page, pathId, request } from './staffApi'

export const stages = { revealed: 'Предстоит', travelling: 'В пути', finished: 'Завершена' }
export const orders = {
  draft: 'Черновик', reserved: 'Забронирован', paying: 'Оплата', issuing: 'Выписка',
  partial: 'Частично оформлен', complete: 'Оформлен', cancelling: 'Отменяется', cancelled: 'Отменен',
}
export const statuses = {
  draft: 'Черновик', reserved: 'Бронь', issuing: 'Выписка', waiting: 'В ожидании', issued: 'Выписано',
  booked: 'Забронировано', cancelling: 'Отмена', cancelled: 'Отменено', used: 'Использовано',
}
export const cases = { open: 'Открыто', in_progress: 'В работе', closed: 'Закрыто' }
export type Summary = { tripId: string; destination: string; stage: keyof typeof stages; orderId?: string }
export type Service = {
  serviceId: string; status: keyof typeof statuses; caseId?: string; tariff: string; cancellationTerms: string
  details: { property: string; bookingNumber?: string } | {
    carrier: string; ticketNumber?: string; segments: { from: string; to: string }[]
  }
}
export type SupportCase = {
  caseId: string; orderId: string; serviceId: string; deadline: string
  status: keyof typeof cases; attempts: unknown[]
}
export type Original = { documentId: string; serviceId: string; version: number }
type Order = {
  orderId: string; tripId: string; status: keyof typeof orders
  quote: { version: number; totalKopecks: number }
  paidKopecks: number; payment?: unknown; gameServiceId: string; services: Service[]
  passengers: { displayName: string }[]; documents: Original[]
}
type Trip = { tripId: string; orderId?: string; adventure: Journey }
export type Card = { trip: Trip; order?: Omit<Order, 'payment'> & { paymentStarted: boolean } }

function positive(value: number) {
  return Number.isSafeInteger(value) && value > 0
}

export function search(access: StaffContext, filters: URLSearchParams) {
  return page<Summary>(access, '/staff/trips?' + filters, item =>
    isText(item?.tripId) && isText(item.destination) && Object.hasOwn(stages, item.stage) &&
    (item.orderId === undefined || isText(item.orderId)))
}

function validService(service: Service) {
  const details = service?.details
  return isText(service?.serviceId) && isText(service.tariff) && isText(service.cancellationTerms) &&
    Object.hasOwn(statuses, service.status) && (service.caseId === undefined || isText(service.caseId)) &&
    ('property' in details ? isText(details.property) &&
      (details.bookingNumber === undefined || isText(details.bookingNumber)) :
      isText(details.carrier) && Array.isArray(details.segments) && details.segments.length > 0 &&
      details.segments.every(segment => isText(segment?.from) && isText(segment.to)) &&
      (details.ticketNumber === undefined || isText(details.ticketNumber)))
}

export async function readCard(access: StaffContext, tripId: string, response?: Response): Promise<Card> {
  const snapshot = response ?? await request(access, '/trips/' + pathId(tripId))
  const trip: Trip = await snapshot.json()
  if (trip?.tripId !== tripId || !('route' in parseAdventure(trip.adventure))) throw new Error()
  if (trip.orderId === undefined) return { trip }
  const order: Order = await (await request(access, '/orders/' + pathId(trip.orderId))).json()
  if (order?.orderId !== trip.orderId || order.tripId !== tripId || !Object.hasOwn(orders, order.status) ||
      !positive(order.quote?.version) || !positive(order.quote.totalKopecks) ||
      !Array.isArray(order.services) || !order.services.every(validService) ||
      !order.services.some(service => service.serviceId === order.gameServiceId) ||
      new Set(order.services.map(service => service.serviceId)).size !== order.services.length ||
      !Array.isArray(order.passengers) || !order.passengers.every(person => isText(person?.displayName)) ||
      !Array.isArray(order.documents) || !order.documents.every(doc => isText(doc?.documentId) &&
        isText(doc.serviceId) && positive(doc.version))) throw new Error()
  // Храним в карточке только используемые поля. Обезличивание ответа выполняет сервер.
  const privateAccess = access.session.role === 'supervisor' || access.session.permissions.includes('protected')
  const services = order.services.map(({ serviceId, status, caseId, tariff, cancellationTerms, details }) => ({
    serviceId, status, caseId, tariff, cancellationTerms,
    details: 'property' in details
      ? { property: details.property, bookingNumber: privateAccess ? details.bookingNumber : undefined }
      : { carrier: details.carrier, ticketNumber: privateAccess ? details.ticketNumber : undefined,
          segments: details.segments.map(({ from, to }) => ({ from, to })) },
  }))
  return { trip, order: {
    tripId, orderId: order.orderId, status: order.status, gameServiceId: order.gameServiceId, services,
    quote: { version: order.quote.version, totalKopecks: order.quote.totalKopecks },
    paidKopecks: order.paidKopecks, paymentStarted: order.payment !== undefined,
    passengers: privateAccess ? order.passengers : [], documents: privateAccess ? order.documents : [],
  } }
}

export async function findCase(access: StaffContext, orderId: string, service: Service) {
  const seen = new Set<string>()
  let query = ''
  do {
    const { items, nextCursor } = await page<SupportCase>(access, '/staff/cases' + query, item =>
      isText(item?.caseId) && isText(item.serviceId) && isText(item.orderId) && Array.isArray(item.attempts) &&
      Object.hasOwn(cases, item.status) && isText(item.deadline) && Number.isFinite(Date.parse(item.deadline)))
    const match = items.find(item => item.caseId === service.caseId && item.orderId === orderId &&
      item.serviceId === service.serviceId)
    if (match || !nextCursor) return match
    if (seen.has(nextCursor)) throw new Error()
    seen.add(nextCursor)
    query = '?' + new URLSearchParams({ cursor: nextCursor })
  } while (!access.signal.aborted)
}
