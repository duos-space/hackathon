import type { Itinerary, Order, Payment } from '@/api/order'

const rub = new Intl.NumberFormat('ru-RU')
export function price(kopecks: number) {
  const cents = kopecks % 100
  return rub.format((kopecks - cents) / 100) + ',' + String(cents).padStart(2, '0') + ' ₽'
}

// Сохраняем местное время из ответа, включая смещение относительно UTC.
export function date(value: string) {
  return value.slice(0, 10).split('-').reverse().join('.') + (value.length > 10
    ? ' в ' + value.slice(11, 16) + ' UTC' + value.slice(-6).replace(/^.*Z$/, '+00:00')
    : '')
}

export function deadline({ quote, services }: Order) {
  return Math.min(Date.parse(quote.validUntil ?? ''), ...services.map(service =>
    service.reservation.status === 'held' ? Date.parse(service.reservation.expiresAt ?? '') : NaN))
}

function coversGroup({ services, passengers }: Order, route: Itinerary) {
  const ids = new Set(passengers.map(p => p.passengerId))
  if (ids.size !== passengers.length) return false
  const guests = new Set<string>()
  const segments = new Map<string, number>()
  for (const { details } of services) {
    if ('segments' in details) {
      if (!ids.has(details.passengerId)) return false
      segments.set(details.passengerId, (segments.get(details.passengerId) ?? 0) + details.segments.length)
    } else {
      for (const id of details.guestIds) {
        if (!ids.has(id)) return false
        guests.add(id)
      }
    }
  }
  return passengers.every(p => guests.has(p.passengerId) && segments.get(p.passengerId) === route.legs.length)
}

export function canPay(order: Order, route: Itinerary, now: number) {
  const { passengers, consents, services, quote } = order
  const ids = new Set(services.map(s => s.serviceId))
  return order.status === 'reserved' && !order.payment && deadline(order) > now &&
    passengers.filter(p => p.category === 'adult').length === route.adults &&
    passengers.filter(p => p.category === 'child').length === route.children &&
    coversGroup(order, route) &&
    consents.length === passengers.length && new Set(consents.map(c => c.travellerId)).size === passengers.length &&
    passengers.every(p => consents.some(c => c.passengerId === p.passengerId)) &&
    services.every(s => s.status === 'reserved') && ids.size === services.length &&
    quote.lines.length === ids.size && quote.lines.every(line => ids.delete(line.serviceId)) &&
    quote.totalKopecks > 0 && quote.lines.reduce((sum, line) => sum + line.totalKopecks, 0) === quote.totalKopecks &&
    quote.adjustments.reduce((sum, item) => sum + (item.included ? 0n :
      BigInt(item.kind === 'discount' ? -item.amountKopecks : item.amountKopecks)),
    quote.lines.reduce((sum, line) => sum + BigInt(line.baseKopecks), 0n)) === BigInt(quote.totalKopecks)
}

export function paymentUrl(order: Order, payment?: Payment) {
  if (payment?.status !== 'pending' || !payment.checkoutUrl || payment.quoteVersion !== order.quote.version ||
      payment.amountKopecks !== order.quote.totalKopecks || !URL.canParse(payment.checkoutUrl)) return
  const url = new URL(payment.checkoutUrl)
  if (url.protocol === 'https:' && !url.username && !url.password && url.origin !== location.origin) return url.href
}

export function canStart(order: Order) {
  const { readiness, services, payment, gameServiceId, gameSegmentId } = order
  const ticket = services.find(s => s.serviceId === gameServiceId)
  return readiness.canStart && readiness.boarding !== 'closed' && !readiness.reasons.length &&
    !!payment && ['confirmed', 'partially_refunded', 'refund_pending'].includes(payment.status) &&
    payment.quoteVersion === order.acceptedVersion && payment.quoteVersion === order.quote.version &&
    payment.amountKopecks === order.quote.totalKopecks && order.paidKopecks === payment.amountKopecks &&
    services.every(s => s.status === 'cancelled' || s.status === 'used' ||
      (['issued', 'booked'].includes(s.status) && s.verification === 'valid')) &&
    ticket?.status === 'issued' && 'segments' in ticket.details &&
    ticket.details.segments.some(s => s.segmentId === gameSegmentId && s.transport === 'train' && s.status === 'issued')
}
