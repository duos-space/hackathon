import { searchErrors, tripDays, type Dictionaries, type Search } from '@/api/search'
export { origins, tripDays, type Choice, type Dictionaries, type Errors, type Search } from '@/api/search'

export type Field = Exclude<keyof Search, 'maxTravelMinutes'>

declare const __DEMO_FORM__: { catalogVersion: string; search: Search }
// API требует целое число минут. В веб-анкете нет ограничения времени в пути.
const unlimitedTravelMinutes = Number.MAX_SAFE_INTEGER
export const demoSearch = { ...__DEMO_FORM__.search, maxTravelMinutes: unlimitedTravelMinutes }

export function hasDemo(data: Dictionaries) {
  return data.catalogVersion === __DEMO_FORM__.catalogVersion &&
    Object.keys(searchErrors(demoSearch, data)).length === 0
}

export function readSearch(form: FormData, data: Dictionaries) {
  const text = (name: Field) => String(form.get(name) ?? '')
  function integer(name: Field) {
    const raw = text(name).trim()
    return /^\d+$/.test(raw) ? Number(raw) : NaN
  }

  const dateFrom = text('dateFrom')
  const dateTo = text('dateTo')
  const search: Search = {
    originCityId: text('originCityId'),
    dateFrom, dateTo,
    durationDays: tripDays(dateFrom, dateTo) ?? NaN,
    budgetRub: integer('budgetRub'),
    maxTravelMinutes: unlimitedTravelMinutes,
    adults: integer('adults'),
    children: integer('children'),
    transport: text('transport'),
    mood: text('mood'),
    excludedCityIds: form.getAll('excludedCityIds').map(String),
    visitedCityIds: form.getAll('visitedCityIds').map(String),
  }

  const errors = searchErrors(search, data)
  if (errors.dateFrom || errors.dateTo) delete errors.durationDays
  return { search, errors }
}
