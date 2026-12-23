import { expect, it } from 'vitest'
import { demoSearch, hasDemo, readSearch, type Dictionaries } from './search'

const dictionaries: Dictionaries = {
  catalogVersion: 'demo-v1',
  cities: [
    { id: 'moscow', label: 'Москва' },
    { id: 'kaluga', label: 'Калуга' },
  ],
  originCityIds: ['moscow'],
  transports: [{ id: 'train', label: 'Поезд' }],
  moods: [{ id: 'discovery', label: 'Открытия' }],
}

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
})

it('принимает один день, граничные значения и пустые списки', () => {
  const result = read({
    dateTo: demoSearch.dateFrom, durationDays: '1', budgetRub: '1', maxTravelMinutes: '1',
    adults: '1', children: '0', excludedCityIds: [],
  })
  expect(result.errors).toEqual({})
  expect(result.search).toMatchObject({ excludedCityIds: [], visitedCityIds: [], children: 0 })
})

it.each([
  ['dateFrom', '2026-02-29'], ['dateTo', '2026-12-23'], ['dateFrom', ''], ['dateFrom', '0000-12-24'],
  ['durationDays', '4'], ['durationDays', '0'], ['budgetRub', '0'], ['budgetRub', '1.5'],
  ['maxTravelMinutes', '-1'], ['adults', '0'], ['children', '-1'], ['children', ''],
  ['adults', '1e2'], ['budgetRub', '9007199254740992'],
  ['originCityId', 'kaluga'], ['transport', 'plane'], ['mood', 'unknown'],
  ['excludedCityIds', 'unknown'], ['visitedCityIds', 'unknown'],
])('отклоняет %s со значением «%s»', (field, value) => {
  expect(read({ [field]: value }).errors[field]).toBeTruthy()
})

it('считает день 29 февраля и не требует разных кодов в двух списках', () => {
  const result = read({
    dateFrom: '2028-02-28', dateTo: '2028-03-01', visitedCityIds: ['kaluga', 'moscow'],
  })
  expect(result.errors).toEqual({})
  expect(result.search.visitedCityIds).toEqual(['kaluga', 'moscow'])
})
