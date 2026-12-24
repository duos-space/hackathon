import { expect, it } from 'vitest'
import { searchErrors } from '@/api/search'
import { dictionaries } from '../../../../docs/api/fixtures/form.json'
import { demoSearch, hasDemo, readSearch } from './search'

function read(changes: Record<string, string | string[]>) {
  const form = new FormData()
  for (const [key, value] of Object.entries({ ...demoSearch, ...changes })) {
    for (const entry of Array.isArray(value) ? value : [value]) form.append(key, String(entry))
  }
  return readSearch(form, dictionaries)
}

it('принимает демоанкету и не предлагает ее для другого каталога', () => {
  expect(read({})).toEqual({ search: demoSearch, errors: {} })
  expect(hasDemo(dictionaries)).toBe(true)
  expect(hasDemo({ ...dictionaries, catalogVersion: 'other' })).toBe(false)
  expect(hasDemo({ ...dictionaries, cities: dictionaries.cities.filter(city => city.id !== 'kaluga') })).toBe(false)
  expect(hasDemo({ ...dictionaries, originCityIds: ['tula'] })).toBe(false)
})

it('принимает один день, граничные значения и пустые списки', () => {
  const result = read({
    dateTo: demoSearch.dateFrom, durationDays: '1', budgetRub: '1',
    adults: '1', children: '0', excludedCityIds: [],
  })
  expect(result.errors).toEqual({})
  expect(result.search).toMatchObject({ excludedCityIds: [], visitedCityIds: [], children: 0 })
})

it.each([
  ['dateFrom', '2026-02-29'], ['dateTo', '2026-12-23'], ['dateFrom', ''], ['dateFrom', '0000-12-24'],
  ['budgetRub', '0'], ['budgetRub', '1.5'],
  ['adults', '0'], ['children', '-1'], ['children', ''],
  ['adults', '1e2'], ['budgetRub', '9007199254740992'],
  ['originCityId', 'kaluga'], ['transport', 'plane'], ['mood', 'unknown'],
  ['excludedCityIds', 'unknown'], ['visitedCityIds', 'unknown'],
])('отклоняет %s со значением «%s»', (field, value) => {
  expect(read({ [field]: value }).errors[field]).toBeTruthy()
})

it('сохраняет проверку времени в ответах API и не ограничивает время при новом поиске', () => {
  expect(searchErrors({ ...demoSearch, maxTravelMinutes: -1 }, dictionaries).maxTravelMinutes).toBeTruthy()
  expect(read({ maxTravelMinutes: [] }).search.maxTravelMinutes).toBe(Number.MAX_SAFE_INTEGER)
  expect(read({ maxTravelMinutes: '120' }).search.maxTravelMinutes).toBe(Number.MAX_SAFE_INTEGER)
})

it.each([0, 4])('проверяет сохраненную длительность %i, но вычисляет ее заново из формы', durationDays => {
  expect(searchErrors({ ...demoSearch, durationDays }, dictionaries).durationDays).toBeTruthy()
  expect(read({ durationDays: String(durationDays) }).search.durationDays).toBe(3)
})

it('принимает отсутствие настроения в форме', () => {
  const result = read({ mood: [] })
  expect(result.errors).toEqual({})
  expect(result.search.mood).toBe('')
})

it('считает день 29 февраля и не требует разных кодов в двух списках', () => {
  const result = read({
    dateFrom: '2028-02-28', dateTo: '2028-03-01', visitedCityIds: ['kaluga', 'moscow'],
  })
  expect(result.errors).toEqual({})
  expect(result.search.durationDays).toBe(3)
  expect(result.search.visitedCityIds).toEqual(['kaluga', 'moscow'])
})
