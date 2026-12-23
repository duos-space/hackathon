import { demoSearch } from '@/features/search/search'
import type { Adventure, Offer } from '@/api/adventure'

export const form = {
  revision: 0, stage: 'form', position: 0, offers: [], passport: [],
  dictionaries: {
    catalogVersion: 'demo-v1',
    cities: [
      { id: 'vladimir', label: 'Владимир' }, { id: 'kaluga', label: 'Калуга' },
      { id: 'moscow', label: 'Москва' }, { id: 'tula', label: 'Тула' },
      { id: 'yaroslavl', label: 'Ярославль' },
    ],
    originCityIds: ['moscow'],
    transports: [{ id: 'train', label: 'Поезд' }],
    moods: [
      { id: 'discovery', label: 'Открытия' }, { id: 'calm', label: 'Спокойствие' },
      { id: 'festive', label: 'Праздник' },
    ],
  },
} satisfies Adventure
export const empty = { ...form, stage: 'offers', revision: 1, search: { ...demoSearch, budgetRub: 5999 } } satisfies Adventure

export function newSessionResponse(body: unknown = form) {
  return Response.json(body, { headers: { 'X-Adventure-Session-Created': 'true' } })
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
