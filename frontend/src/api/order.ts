import { z } from 'zod'

const text = z.string().min(1)
const id = text.refine(value => value !== '.' && value !== '..')
const money = z.int().nonnegative()
const version = z.int().positive()
const time = z.iso.datetime({ offset: true })
const category = z.enum(['adult', 'child'])
const leg = z.object({ from: text, to: text, number: text, departure: time, arrival: time })

export const itinerary = z.object({
  adults: version, children: z.int().nonnegative(), legs: z.array(leg).min(1),
  hotel: text, checkIn: z.iso.date(), checkOut: z.iso.date(), totalKopecks: money.positive(),
  cancellationTerms: text, earlyDisclosure: z.boolean(),
})
export const session = z.object({
  accountId: id, offlineBinding: id, displayName: text, role: z.literal('user'), tripId: id.optional(),
  expiresAt: time, idleExpiresAt: time,
})
const selected = z.object({
  stage: z.literal('revealed'), revision: z.int(), route: z.object({ destination: text }),
})
export const pricedTrip = z.object({
  tripId: id, routeVersion: id, orderId: id.optional(), itinerary, gameOnly: z.never().optional(),
})
export const gameOnlyTrip = z.object({
  tripId: id, routeVersion: id, gameOnly: z.literal(true), itinerary: z.never().optional(), orderId: z.never().optional(),
})
export const trip = pricedTrip.extend({ adventure: selected })
export const gameOnlySelection = gameOnlyTrip.extend({ adventure: selected })
export const travellers = z.object({
  items: z.array(z.object({ travellerId: id, demoProfileId: id, displayName: text, category })),
  nextCursor: text.optional(),
})
export const checkout = z.object({
  profiles: z.array(z.object({
    demoProfileId: id, category, document: z.enum(['ru_internal_passport', 'unsupported']),
    phone: z.enum(['ru', 'unsupported']),
  })),
  policy: z.object({
    version, purpose: text, data: z.array(text).min(1), recipients: z.array(text).min(1),
    retention: text, withdrawal: text,
  }),
})

const ticket = z.object({
  passengerId: id, carrier: text, segments: z.array(leg.extend({
    segmentId: id, seat: text, transport: z.enum(['train', 'flight']),
    status: z.enum(['draft', 'reserved', 'issued', 'used', 'cancelled']),
  })).min(1),
})
const hotel = z.object({
  property: text, guestIds: z.array(id),
  nights: z.array(z.object({ room: text, date: z.iso.date(), rateKopecks: money })).min(1),
})
const service = z.object({
  serviceId: id, details: z.union([ticket, hotel]), tariff: text, cancellationTerms: text,
  status: z.enum(['draft', 'reserved', 'issuing', 'waiting', 'issued', 'booked', 'cancelling', 'cancelled', 'used']),
  reservation: z.object({
    status: z.enum(['pending', 'held', 'expired', 'releasing', 'released', 'consumed']), expiresAt: time.optional(),
  }),
  verification: z.enum(['pending', 'valid', 'invalid', 'unknown']), checkedAt: time.optional(),
  caseId: id.optional(), nextRetryAt: time.optional(),
  access: z.enum(['boarding', 'early', 'immediate', 'voucher']), requiredAt: time.optional(),
})
const quote = z.object({
  version, currency: z.literal('RUB'), totalKopecks: money.positive(), validUntil: time.optional(),
  changes: z.array(text),
  lines: z.array(z.object({ serviceId: id, baseKopecks: money, totalKopecks: money })).min(1),
  adjustments: z.array(z.object({
    id, kind: z.enum(['tax', 'fee', 'supplier_fee', 'service_fee', 'discount']),
    amountKopecks: money, recipient: text, included: z.boolean(),
  })),
})
export const payment = z.object({
  paymentId: id, quoteVersion: version, amountKopecks: money.positive(), currency: z.literal('RUB'),
  status: z.enum(['pending', 'checking', 'failed', 'confirmed', 'refund_pending', 'partially_refunded', 'refunded']),
  checkoutUrl: text.optional(),
})
export const order = z.object({
  orderId: id, tripId: id, quote, acceptedVersion: version.optional(), canCancel: z.boolean().optional(),
  status: z.enum(['draft', 'reserved', 'paying', 'issuing', 'partial', 'complete', 'cancelling', 'cancelled']),
  passengers: z.array(z.object({ passengerId: id, displayName: text, category })),
  consents: z.array(z.object({ passengerId: id, travellerId: id, demoProfileId: id, policyVersion: version })),
  services: z.array(service).min(1), gameServiceId: id, gameSegmentId: id,
  documents: z.array(z.object({
    documentId: id, serviceId: id, passengerId: id, version, checkedAt: time,
    kind: z.enum(['receipt', 'coupon', 'voucher', 'admission']),
  })),
  payment: payment.optional(), paidKopecks: money, refundedKopecks: money, balanceKopecks: money,
  refunds: z.array(z.object({
    refundId: id, amountKopecks: money, status: z.enum(['pending', 'checking', 'failed', 'confirmed']),
  })),
  readiness: z.object({
    canStart: z.boolean(), boarding: z.enum(['event', 'schedule', 'closed']),
    reasons: z.array(z.enum(['boarding_closed', 'game_ticket_invalid', 'service_pending', 'verification_failed', 'already_started'])),
  }),
  notifications: z.array(z.object({ eventId: id, occurredAt: time, status: text, action: text })),
})

export type Order = z.infer<typeof order>
export function editableOrder(value: Order) {
  return (value.status === 'draft' || value.status === 'reserved') && value.paidKopecks === 0 &&
    (!value.payment || value.payment.status === 'failed')
}

export type Payment = z.infer<typeof payment>
export type Itinerary = z.infer<typeof itinerary>
export type DocumentInfo = Order['documents'][number]
export type PassengerOptions = z.infer<typeof checkout> & { people: z.infer<typeof travellers>['items'] }
export type Consent = {
  travellerId: string
  demoProfileId: string
  authority: 'self' | 'representative'
  policyVersion: number
  accepted: true
}
