import { isText } from '@/api/adventure'
import { supportCase, type QueueItem, type SupportCase } from '../staff/tripData'
import { validTime } from './time'
import { Conflict, pathId, type Access } from './access'

export { cases as caseStatus } from '../staff/tripData'
export type Ticket = QueueItem
export const attempts = { failed: 'Ошибка', unknown: 'Нет подтверждения', confirmed: 'Подтверждено' }
const services = {
  draft: 'Черновик', reserved: 'В резерве', issuing: 'Оформляется', waiting: 'В ожидании',
  issued: 'Билет выписан', booked: 'Забронировано', cancelling: 'Отменяется', cancelled: 'Отменено', used: 'Использовано',
}

type Service = {
  serviceId: string
  caseId?: string
  details: { property?: string; carrier?: string; segments?: { status: string }[] }
  status: keyof typeof services
  checkedAt?: string
  verification: 'pending' | 'valid' | 'invalid' | 'unknown'
}
type Order = {
  orderId: string
  paidKopecks: number
  quote: { lines: { serviceId: string; totalKopecks: number }[] }
  services: Service[]
  refunds: { serviceIds: string[]; status: string }[]
}
export type Card = { ticket: Ticket; service?: ReturnType<typeof serviceDetails> }
export type Page = { items: Ticket[]; nextCursor?: string }

export async function readPage(access: Access, cursor?: string): Promise<Page> {
  const path = '/staff/cases' + (cursor ? '?' + new URLSearchParams({ cursor }) : '')
  const page = await access.request(path) as Page
  if (!Array.isArray(page?.items) || (page.nextCursor !== undefined && !isText(page.nextCursor))) throw new Error()
  return { items: page.items.map(item => supportCase.parse(item)), nextCursor: page.nextCursor }
}

export async function findTicket(access: Access, id: string) {
  const seen = new Set<string>()
  let cursor: string | undefined
  do {
    const page = await readPage(access, cursor)
    const ticket = page.items.find(item => item.caseId === id)
    if (ticket) return ticket
    cursor = page.nextCursor
    if (cursor && seen.has(cursor)) throw new Error()
    if (cursor) seen.add(cursor)
  } while (cursor)
}

export function sameTicket(a: Ticket, b: Ticket) {
  if (a.caseId !== b.caseId || a.orderId !== b.orderId) return false
  if ('refund' in a) return 'refund' in b && a.refund.refundId === b.refund.refundId && a.refund.paymentId === b.refund.paymentId
  if ('payment' in a) return 'payment' in b && a.payment.paymentId === b.payment.paymentId
  if (!('serviceId' in b)) return false
  if (!a.attempts.length) return !b.attempts.length
  return b.attempts.length > 0 && a.serviceId === b.serviceId
}

export function subject(ticket: Ticket) {
  if ('refund' in ticket) return 'Возврат ' + ticket.refund.refundId
  if ('payment' in ticket) return 'Платеж ' + ticket.payment.paymentId
  return (ticket.attempts.length ? 'Выписка ' : 'Проверка посадки ') + ticket.serviceId
}

export async function readCard(access: Access, ticket: Ticket): Promise<Card | undefined> {
  if (!('serviceId' in ticket)) return { ticket }
  const order = await access.request('/orders/' + pathId(ticket.orderId)) as Order
  if (order?.orderId !== ticket.orderId || !Array.isArray(order.services) || !Array.isArray(order.refunds)) throw new Error()
  if (!ticket.attempts.length) {
    // Проверка при чтении заказа может закрыть обращение по посадке или изменить услугу и срок.
    const current = await findTicket(access, ticket.caseId)
    if (!current) return
    if (!('serviceId' in current) || !sameTicket(ticket, current)) throw new Error()
    const linked = order.services.filter(item => item.caseId === ticket.caseId)
    if (linked.length !== 1 || linked[0]?.serviceId !== current.serviceId) throw new Error()
    return { ticket: current, service: serviceDetails(order, current) }
  }
  return { ticket, service: serviceDetails(order, ticket) }
}

function serviceDetails(order: Order, ticket: SupportCase) {
  const matches = order.services.filter(item => item.serviceId === ticket.serviceId)
  const service = matches[0]
  if (matches.length !== 1 || !service || !Object.hasOwn(services, service.status)) throw new Error()
  // После выписки caseId в заказе может указывать на отдельную проверку посадки.
  const issued = service.status === 'issued' || service.status === 'booked'
  const boardingProblem = issued && (service.verification === 'invalid' || service.verification === 'unknown')
  if (service.caseId !== undefined && service.caseId !== ticket.caseId && !boardingProblem) throw new Error()
  const name = service.details.property ?? service.details.carrier
  if (!isText(name)) throw new Error()
  const lines = order.quote.lines.filter(line => line.serviceId === ticket.serviceId)
  const total = lines[0]?.totalKopecks
  if (lines.length !== 1 || total === undefined || !Number.isSafeInteger(total) || total < 0 ||
      !Number.isSafeInteger(order.paidKopecks) || order.paidKopecks < 0) throw new Error()
  const refunds = order.refunds.filter(refund => refund.serviceIds.includes(ticket.serviceId))
  const refunded = refunds.some(refund => refund.status === 'confirmed')
  const pending = refunds.some(refund => refund.status === 'pending' || refund.status === 'checking')
  const verified = issued && service.verification === 'valid'
  const used = service.status === 'used'
  const cancelledFree = service.status === 'cancelled' && total === 0
  const confirmed = !pending && (used || verified || cancelledFree || (service.status === 'cancelled' && refunded))
  const waiting = order.paidKopecks > 0 && service.status === 'waiting' && !pending && !refunded &&
    !service.details.segments?.some(segment => segment.status === 'used')
  const checkedAt = validTime(service.checkedAt) ? service.checkedAt : undefined
  return { name, status: services[service.status], waiting, confirmed, cancelledFree, refunded, verified, pending,
    verification: service.verification, checkedAt }
}

export type Command = { action: 'check' | 'clarify' | 'call' | 'issue' | 'refund' | 'close' }

export function allowed({ ticket, service }: Card, session: Access['session'], action: Command['action']) {
  const can = (permission: string) => session.role === 'supervisor' || session.permissions.includes(permission)
  if (ticket.status === 'closed') return false
  if ('refund' in ticket) return action === 'refund' && ticket.refund.status === 'failed' && can('refund')
  // В очереди посадки нет задания выписки. Даже при ранней передаче выписки есть попытка 0.
  if (!service || !('serviceId' in ticket) || !ticket.attempts.length) return false
  if (action === 'close') return service.confirmed && can('edit')
  if (!service.waiting || action === 'refund') return false
  if (Date.now() >= Date.parse(ticket.deadline)) return action === 'check' && (can('edit') || can('issue'))
  if (action === 'call') return !ticket.callStatus && can('edit')
  return action !== 'check' && can(action === 'issue' ? 'issue' : 'edit')
}

export async function execute(access: Access, card: Card, command: Command) {
  if (!allowed(card, access.session, command.action)) throw new Conflict()
  const path = '/staff/cases/' + pathId(card.ticket.caseId) + '/actions'
  // После срока обе команды только сверяют статус. Сохраняем разрешение, проверяемое сервером.
  const canEdit = access.session.role === 'supervisor' || access.session.permissions.includes('edit')
  const action = command.action === 'check' ? (canEdit ? 'clarify' : 'issue') : command.action
  const result = supportCase.parse(await access.request(path, command.action === 'check' ? { action, checkOnly: true } : { action }))
  if (!sameTicket(card.ticket, result)) throw new Error()
  return result
}
