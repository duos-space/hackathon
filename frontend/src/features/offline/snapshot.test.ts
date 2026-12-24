import { parseAdventure, type Journey } from '@/api/adventure'
import { expect, it, vi } from 'vitest'
import trip from '../../../../docs/api/fixtures/mvp/trip.json'
import ready from '../../../../docs/api/fixtures/mvp/ready.json'
import session from '../../../../docs/api/fixtures/mvp/session.json'
import finished from '../../../../docs/api/fixtures/finished.json'
import { permitted, project, type Order } from './snapshot'
import { ownerOf } from './sync'
import { binding, marker, valid } from './storage'

it('сохраняет только разрешенные поля заказа, игры и открытых заданий', () => {
  const raw = structuredClone({ ...trip, adventure: parseAdventure(finished) as Journey })
  Object.assign(raw.adventure.route.points[0]!.task!, { correctAnswers: ['secret'] })
  Object.assign(raw.itinerary.legs[0]!, { passport: 'secret' })
  const snapshot = project(raw, ready as Order)
  expect(snapshot.adventure.passport).toHaveLength(2)
  expect(snapshot.order?.services).toHaveLength(4)
  expect(JSON.stringify(snapshot)).not.toMatch(/secret|ticketNumber|bookingNumber|paymentId|passengers|consents|documentId/)
  expect(snapshot.order?.totalKopecks).toBe(900000)
})

it('сохраняет в копии ограничение отмены вместо общих условий тарифа', () => {
  const raw = { ...trip, adventure: parseAdventure(trip.adventure) as Journey }
  expect(project(raw, { ...ready, canCancel: false } as Order).itinerary.cancellationTerms)
    .toBe('Отмена для этого заказа недоступна.')
  expect(project(raw, ready as Order).itinerary.cancellationTerms).toBe(trip.itinerary.cancellationTerms)
})

it('не принимает чужой заказ, будущую историю, лишнюю награду или неполную карту', () => {
  const raw = structuredClone({ ...trip, adventure: parseAdventure(trip.adventure) as Journey })
  expect(() => project(raw, { ...ready, tripId: 'other' } as Order)).toThrow()
  expect(() => project({ ...raw, map: { ...raw.map, points: [] } }, ready as Order)).toThrow()
  raw.adventure.passport.push(finished.passport[0]!)
  expect(() => project(raw, ready as Order)).toThrow()
  raw.adventure.passport.pop()
  raw.adventure.route.points[0]!.story = 'Закрыто'
  expect(() => project(raw, ready as Order)).toThrow()
})

it('оставляет только проверенные оригиналы по активной услуге своего пассажира', () => {
  const order = structuredClone(ready) as Order
  expect(permitted(order)).toHaveLength(4)
  order.services[0]!.verification = 'unknown'
  order.services[1]!.status = 'cancelling'
  order.documents[2]!.passengerId = 'other'
  expect(permitted(order).map(d => d.documentId)).toEqual(['d4'])
  order.status = 'cancelled'
  expect(permitted(order)).toEqual([])
})

it.each(['idleExpiresAt', 'expiresAt'])('закрывает доступ на границе %s, при потере привязки и смене роли', field => {
  vi.useFakeTimers()
  const now = Date.parse('2026-12-23T10:00:00Z')
  vi.setSystemTime(now)
  const raw = { ...session, [field]: new Date(now + 1).toISOString() }
  const owner = ownerOf(raw)
  const copy = { owner, trip: project({ ...trip, adventure: parseAdventure(trip.adventure) as Journey }, ready as Order), savedAt: now, files: [] }
  expect(valid(copy)).toBe(false)
  expect(() => ownerOf({ ...raw, role: 'manager' })).toThrow()
  expect(() => ownerOf({ ...raw, offlineBinding: '' })).toThrow()
  localStorage.setItem(marker, binding(owner) + ':1')
  expect(valid(copy)).toBe(true)
  expect(valid({ ...copy, owner: { ...owner, offlineBinding: 'next' } })).toBe(false)
  vi.setSystemTime(now + 1)
  expect(valid(copy)).toBe(false)
  expect(() => ownerOf(raw)).toThrow()
  localStorage.removeItem(marker)
})
