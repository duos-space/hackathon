import { searchErrors, type Dictionaries, type Search } from '@/api/search'
import { dictionaries, search } from '../../../../docs/api/fixtures/offers-3.json'
export { origins, type Choice, type Dictionaries, type Errors, type Search } from '@/api/search'

export type Field = keyof Search

export const demoSearch: Search = search

export function hasDemo(data: Dictionaries) {
  return data.catalogVersion === dictionaries.catalogVersion &&
    Object.keys(searchErrors(demoSearch, data)).length === 0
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
