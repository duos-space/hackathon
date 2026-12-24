import { editableOrder, type Itinerary, type Order, type Payment } from '@/api/order'

export const cancellationUnavailable = 'Отмена для этого заказа недоступна.'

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

function legKey({ from, to, number, departure, arrival }: Itinerary['legs'][number]) {
  return JSON.stringify([from, to, number, Date.parse(departure), Date.parse(arrival)])
}

function coversGroup({ services, passengers }: Order, route: Itinerary) {
  // Даты отеля календарные. Считаем ночи без переходов часового пояса браузера.
  const nights = (Date.parse(route.checkOut) - Date.parse(route.checkIn)) / 86_400_000
  const legs = route.legs.map(legKey)
  const coverage = new Map(passengers.map(p => [
    p.passengerId, { missing: new Set(legs), nights: new Set<string>() },
  ]))
  if (coverage.size !== passengers.length || nights <= 0) return false
  for (const { details } of services) {
    if ('segments' in details) {
      const person = coverage.get(details.passengerId)
      if (!person) return false
      for (const segment of details.segments) {
        if (segment.status !== 'reserved' || !person.missing.delete(legKey(segment))) return false
      }
    } else {
      if (details.property !== route.hotel || !details.guestIds.length) return false
      for (const id of details.guestIds) {
        const person = coverage.get(id)
        if (!person) return false
        for (const night of details.nights) {
          if (night.date < route.checkIn || night.date >= route.checkOut) return false
          person.nights.add(night.date)
        }
      }
    }
  }
  return [...coverage.values()].every(person => !person.missing.size && person.nights.size === nights)
}

function validReservation(order: Order, route: Itinerary, now: number) {
  const { passengers, consents, services, quote } = order
  const ids = new Set(services.map(s => s.serviceId))
  return deadline(order) > now &&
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

export function canPay(order: Order, route: Itinerary, now: number) {
  return order.status === 'reserved' && editableOrder(order) &&
    (!order.payment || order.payment.quoteVersion < order.quote.version) && validReservation(order, route, now)
}

export function resumePaymentUrl(order: Order, route: Itinerary, now: number) {
  if (order.status !== 'paying' || order.payment?.status !== 'pending' ||
      (order.acceptedVersion !== undefined && order.acceptedVersion !== order.quote.version) ||
      !validReservation(order, route, now)) return
  return paymentUrl(order, order.payment)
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
  const freeAfterRefund = payment?.status === 'refunded' && order.balanceKopecks === 0 &&
    order.refundedKopecks === order.paidKopecks &&
    services.every(s => s.status === 'cancelled' || s.status === 'used' ||
      order.quote.lines.find(line => line.serviceId === s.serviceId)?.totalKopecks === 0)
  return readiness.canStart && readiness.boarding !== 'closed' && !readiness.reasons.length &&
    !!payment && (['confirmed', 'partially_refunded', 'refund_pending'].includes(payment.status) || freeAfterRefund) &&
    payment.quoteVersion === order.acceptedVersion && payment.quoteVersion === order.quote.version &&
    payment.amountKopecks === order.quote.totalKopecks && order.paidKopecks === payment.amountKopecks &&
    services.every(s => s.status === 'cancelled' || s.status === 'used' ||
      (['issued', 'booked'].includes(s.status) && s.verification === 'valid')) &&
    ticket?.status === 'issued' && 'segments' in ticket.details &&
    ticket.details.segments.some(s => s.segmentId === gameSegmentId && s.transport === 'train' && s.status === 'issued')
}
