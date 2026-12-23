import { origins, searchErrors, type Dictionaries, type Search } from '@/api/search'
export { origins, type Choice, type Dictionaries, type Errors, type Search } from '@/api/search'

export type Field = keyof Search

export const demoSearch: Search = {
  originCityId: 'moscow',
  dateFrom: '2026-12-24',
  dateTo: '2026-12-26',
  durationDays: 3,
  budgetRub: 12000,
  adults: 2,
  children: 1,
  maxTravelMinutes: 240,
  transport: 'train',
  excludedCityIds: ['kaluga'],
  visitedCityIds: [],
  mood: 'discovery',
}

export function hasDemo(data: Dictionaries) {
  return data.catalogVersion === 'demo-v1' &&
    origins(data).some(city => city.id === demoSearch.originCityId) &&
    data.transports.some(item => item.id === demoSearch.transport) &&
    data.moods.some(item => item.id === demoSearch.mood) &&
    demoSearch.excludedCityIds.every(id => data.cities.some(city => city.id === id))
}

export function readSearch(form: FormData, data: Dictionaries) {
  const text = (name: Field) => String(form.get(name) ?? '')
  function integer(name: Field) {
    const raw = text(name).trim()
    return /^\d+$/.test(raw) ? Number(raw) : NaN
  }

  const search: Search = {
    originCityId: text('originCityId'),
    dateFrom: text('dateFrom'),
    dateTo: text('dateTo'),
    durationDays: integer('durationDays'),
    budgetRub: integer('budgetRub'),
    maxTravelMinutes: integer('maxTravelMinutes'),
    adults: integer('adults'),
    children: integer('children'),
    transport: text('transport'),
    mood: text('mood'),
    excludedCityIds: form.getAll('excludedCityIds').map(String),
    visitedCityIds: form.getAll('visitedCityIds').map(String),
  }

  return { search, errors: searchErrors(search, data) }
}
