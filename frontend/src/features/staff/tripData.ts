import { z } from 'zod'
import { isText, parseAdventure, type Journey } from '@/api/adventure'
import type { StaffContext } from './StaffAccess'
import { findInPages, page, pathId, request } from './staffApi'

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
    passengerId: string; carrier: string; ticketNumber?: string; segments: { from: string; to: string }[]
  }
}
const id = z.string().refine(isText)
const caseFields = {
  caseId: id, orderId: id, status: z.enum(['open', 'in_progress', 'closed']),
  attempts: z.array(z.strictObject({
    number: z.int().min(0).max(5), occurredAt: z.iso.datetime({ offset: true }),
    result: z.enum(['failed', 'unknown', 'confirmed']), providerReply: id,
  })),
  replacements: z.array(z.strictObject({
    replacementId: id, description: id, validUntil: z.iso.datetime({ offset: true }),
  })),
}
const serviceCase = z.strictObject({
  ...caseFields, serviceId: id, deadline: z.iso.datetime({ offset: true }),
  callStatus: z.enum(['created', 'accepted', 'delivered', 'failed', 'unknown']).optional(),
}).refine(item => !item.callStatus || item.attempts.length > 0)
const paymentCase = z.strictObject({
  ...caseFields,
  payment: z.strictObject({
    paymentId: id, reason: z.enum(['release_unknown', 'unknown_operation', 'payment_unconfirmed']),
  }),
})
export const supportCase = z.union([serviceCase, paymentCase, z.strictObject({
  ...caseFields,
  refund: z.strictObject({
    refundId: id, paymentId: id, amountKopecks: z.int().nonnegative(),
    serviceIds: z.array(id).min(1).refine(ids => new Set(ids).size === ids.length),
    status: z.enum(['pending', 'checking', 'failed', 'confirmed']),
  }),
})])
export type SupportCase = z.infer<typeof serviceCase>
export type QueueItem = z.infer<typeof supportCase>
export type Original = { documentId: string; serviceId: string; version: number }
type Order = {
  orderId: string; tripId: string; status: keyof typeof orders
  quote: { version: number; totalKopecks: number }
  canCancel?: boolean; paidKopecks: number; payment?: unknown; gameServiceId: string; services: Service[]
  passengers: { passengerId: string; displayName: string }[]; documents: Original[]
}
type Trip = { tripId: string; orderId?: string; adventure: Journey }
type CardOrder = Omit<Order, 'payment' | 'passengers'> & { paymentStarted: boolean; labels: Map<string, string> }
export type Card = { trip: Trip; order?: CardOrder }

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
      isText(details.passengerId) && isText(details.carrier) && Array.isArray(details.segments) && details.segments.length > 0 &&
      details.segments.every(segment => isText(segment?.from) && isText(segment.to)) &&
      (details.ticketNumber === undefined || isText(details.ticketNumber)))
}

function passengerLabels(order: Order, privateAccess: boolean) {
  const labels = new Map<string, string>()
  order.passengers.forEach(({ passengerId, displayName }, index) => {
    if (!isText(passengerId) || !isText(displayName) || labels.has(passengerId)) throw new Error()
    const number = `Пассажир №${index + 1}`
    labels.set(passengerId, privateAccess ? `${displayName} · ${number}` : number)
  })
  // В черновике до выбора пассажиров ID обозначает место группы, общее для всех его билетов.
  for (const { details } of order.services) {
    if ('property' in details || labels.has(details.passengerId)) continue
    if (order.status !== 'draft' || order.passengers.length) throw new Error()
    labels.set(details.passengerId, `Место в группе №${labels.size + 1}`)
  }
  return labels
}

export async function readCard(access: StaffContext, tripId: string, response?: Response): Promise<Card> {
  const snapshot = response ?? await request(access, '/trips/' + pathId(tripId))
  const trip: Trip = await snapshot.json()
  if (trip?.tripId !== tripId || !('route' in parseAdventure(trip.adventure))) throw new Error()
  if (trip.orderId === undefined) return { trip }
  const order: Order = await (await request(access, '/orders/' + pathId(trip.orderId))).json()
  if (order?.orderId !== trip.orderId || order.tripId !== tripId || !Object.hasOwn(orders, order.status) ||
      (order.canCancel !== undefined && typeof order.canCancel !== 'boolean') ||
      !positive(order.quote?.version) || !positive(order.quote.totalKopecks) ||
      !Array.isArray(order.services) || !order.services.every(validService) ||
      !order.services.some(service => service.serviceId === order.gameServiceId) ||
      new Set(order.services.map(service => service.serviceId)).size !== order.services.length ||
      !Array.isArray(order.passengers) ||
      !Array.isArray(order.documents) || !order.documents.every(doc => isText(doc?.documentId) &&
        isText(doc.serviceId) && positive(doc.version))) throw new Error()
  // Храним в карточке только используемые поля. Обезличивание ответа выполняет сервер.
  const privateAccess = access.session.role === 'supervisor' || access.session.permissions.includes('protected')
  const services = order.services.map(({ serviceId, status, caseId, tariff, cancellationTerms, details }) => ({
    serviceId, status, caseId, tariff, cancellationTerms,
    details: 'property' in details
      ? { property: details.property, bookingNumber: privateAccess ? details.bookingNumber : undefined }
      : { passengerId: details.passengerId, carrier: details.carrier, ticketNumber: privateAccess ? details.ticketNumber : undefined,
          segments: details.segments.map(({ from, to }) => ({ from, to })) },
  }))
  return { trip, order: {
    tripId, orderId: order.orderId, status: order.status, gameServiceId: order.gameServiceId, services,
    quote: { version: order.quote.version, totalKopecks: order.quote.totalKopecks },
    canCancel: order.canCancel, paidKopecks: order.paidKopecks, paymentStarted: order.payment !== undefined,
    labels: passengerLabels(order, privateAccess), documents: privateAccess ? order.documents : [],
  } }
}

const validCase = (item: QueueItem) => supportCase.safeParse(item).success

export function readCases(access: StaffContext, cursor?: string) {
  return page(access, '/staff/cases' + (cursor ? '?' + new URLSearchParams({ cursor }) : ''), validCase)
}

export async function findCase(access: StaffContext, orderId: string, service: Service) {
  const match = await findInPages(access, '/staff/cases', validCase,
    item => 'serviceId' in item && item.caseId === service.caseId &&
      item.orderId === orderId && item.serviceId === service.serviceId)
  if (match && 'serviceId' in match) return match
}
