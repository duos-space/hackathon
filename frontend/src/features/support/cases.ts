import { isText } from '@/api/adventure'
import { pathId, type Access } from './access'
import { validTime } from './time'

export const caseStatus = { open: 'Открыто', in_progress: 'В работе', closed: 'Закрыто' }
export const attempts = { failed: 'Ошибка', unknown: 'Нет подтверждения', confirmed: 'Подтверждено' }
const services = {
  draft: 'Черновик', reserved: 'В резерве', issuing: 'Оформляется', waiting: 'В ожидании',
  issued: 'Билет выписан', booked: 'Забронировано', cancelling: 'Отменяется', cancelled: 'Отменено', used: 'Использовано',
}

export type Ticket = {
  caseId: string
  orderId: string
  serviceId: string
  status: keyof typeof caseStatus
  deadline: string
  attempts: { number: number; occurredAt: string; result: keyof typeof attempts; providerReply: string }[]
  replacements: { replacementId: string; description: string; validUntil: string }[]
}

type Service = {
  serviceId: string
  caseId?: string
  details: { property?: string; carrier?: string; segments?: { status: string }[] }
  status: keyof typeof services
  verification: 'pending' | 'valid' | 'invalid' | 'unknown'
}
type Order = {
  orderId: string
  paidKopecks: number
  quote: { lines: { serviceId: string; totalKopecks: number }[] }
  services: Service[]
  refunds: { serviceIds: string[]; status: string }[]
}
export type Card = { ticket: Ticket; service: Awaited<ReturnType<typeof readService>> }
export type Page = { items: Ticket[]; nextCursor?: string }

function validTicket(ticket: Ticket) {
  return isText(ticket?.caseId) && isText(ticket.orderId) && isText(ticket.serviceId) &&
    validTime(ticket.deadline) && Object.hasOwn(caseStatus, ticket.status) &&
    Array.isArray(ticket.attempts) && ticket.attempts.every(a => Number.isInteger(a?.number) &&
      a.number >= 0 && a.number <= 5 && validTime(a.occurredAt) &&
      Object.hasOwn(attempts, a.result) && isText(a.providerReply)) &&
    Array.isArray(ticket.replacements) && ticket.replacements.every(r =>
      isText(r?.replacementId) && isText(r.description) && validTime(r.validUntil))
}

export async function readPage(access: Access, cursor?: string) {
  const path = '/staff/cases' + (cursor ? '?' + new URLSearchParams({ cursor }) : '')
  const page = await access.request(path) as Page
  if (!Array.isArray(page?.items) || !page.items.every(validTicket) ||
      (page.nextCursor !== undefined && !isText(page.nextCursor))) throw new Error()
  return page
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
  return a.caseId === b.caseId && a.orderId === b.orderId && a.serviceId === b.serviceId
}

export async function readService(access: Access, ticket: Ticket) {
  const order = await access.request('/orders/' + pathId(ticket.orderId)) as Order
  if (order?.orderId !== ticket.orderId || !Array.isArray(order.services) || !Array.isArray(order.refunds)) throw new Error()
  const matches = order.services.filter(item => item.serviceId === ticket.serviceId)
  const service = matches[0]
  if (matches.length !== 1 || !service || (service.caseId !== undefined && service.caseId !== ticket.caseId) ||
      !Object.hasOwn(services, service.status)) throw new Error()
  const name = service.details.property ?? service.details.carrier
  if (!isText(name)) throw new Error()
  const lines = order.quote.lines.filter(line => line.serviceId === ticket.serviceId)
  const total = lines[0]?.totalKopecks
  if (lines.length !== 1 || total === undefined || !Number.isSafeInteger(total) || total < 0 ||
      !Number.isSafeInteger(order.paidKopecks) || order.paidKopecks < 0) throw new Error()
  const refunds = order.refunds.filter(refund => Array.isArray(refund.serviceIds) && refund.serviceIds.includes(ticket.serviceId))
  const refunded = refunds.some(refund => refund.status === 'confirmed')
  const pending = refunds.some(refund => refund.status === 'pending' || refund.status === 'checking')
  const verified = !pending && ['issued', 'booked', 'used'].includes(service.status) && service.verification === 'valid'
  const used = service.status === 'used' || service.details.segments?.some(segment => segment.status === 'used')
  const available = order.paidKopecks > 0 && !used && !pending && !refunded
  const cancellable = available && ['reserved', 'issuing', 'waiting', 'issued', 'booked'].includes(service.status)
  const refundable = available && total > 0 && (service.status === 'waiting' || service.status === 'cancelled')
  const cancelledFree = service.status === 'cancelled' && total === 0 && !pending
  return {
    name, status: services[service.status], waiting: !used && service.status === 'waiting',
    cancellable, refundable, cancelledFree, refunded, verified, pending,
    canReissue: !used && !['cancelled', 'cancelling'].includes(service.status),
  }
}

export type Command = { action: 'clarify' | 'call' | 'issue' | 'reissue' | 'cancel' | 'refund' | 'close' } |
  { action: 'replace'; replacementId: string }

export async function execute(access: Access, ticket: Ticket, command: Command) {
  const data = await access.request('/staff/cases/' + pathId(ticket.caseId) + '/actions', command) as Ticket
  if (!validTicket(data) || !sameTicket(ticket, data)) throw new Error()
  return data
}
