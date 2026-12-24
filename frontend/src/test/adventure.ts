import { demoSearch } from '@/features/search/search'
import type { Adventure, Offer } from '@/api/adventure'
import { dictionaries } from '../../../docs/api/fixtures/form.json'

export const form = {
  revision: 0, stage: 'form', position: 0, offers: [], passport: [],
  dictionaries,
} satisfies Adventure
export const empty = { ...form, stage: 'offers', revision: 1, search: { ...demoSearch, budgetRub: 5999 } } satisfies Adventure

export const generation = 'a'.repeat(43)
export function guestApi(request: typeof fetch): typeof fetch {
  return (url, options) => url === '/api/v1/session'
    ? Promise.resolve(new Response(null, { status: 404 }))
    : request(url, options)
}

export function readResponse(body: unknown, id = generation) {
  return Response.json(body, { headers: { 'X-Adventure-Generation': id } })
}

export function newSessionResponse(body: unknown = form) {
  return Response.json(body, { headers: { 'X-Adventure-Session-Created': 'true', 'X-Adventure-Generation': 'b'.repeat(43) } })
}

export function offer(id: number): Offer {
  return { offerId: String(id), atmosphere: 'Праздник', priceRub: 6000, travelMinutes: 120, hints: ['Снег'] }
}

export function journey(stage: 'revealed' | 'travelling' | 'finished', position = 0) {
  const points = Array.from({ length: 5 }, (_, i) => {
    const point = { pointId: 'p' + (i + 1), name: 'Остановка ' + (i + 1), x: 0.2, y: 0.5 }
    return i < position ? { ...point, story: 'История', task: {
      type: 'single', question: 'Что за окном?', attempts: 0, result: 'unanswered',
      options: [{ id: 'a', text: 'Лес' }, { id: 'b', text: 'Поле' }],
    } } : point
  })
  return {
    stage, revision: 2 + position + Number(stage !== 'revealed'), position, offers: [], passport: [],
    route: { destination: 'Ярославль', points },
    ...(stage === 'finished' && { summary: { visitedPointIds: points.map(p => p.pointId), completedCount: 0 } }),
  }
}
