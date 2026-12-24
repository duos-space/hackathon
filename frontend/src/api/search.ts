export type Choice = { id: string; label: string }

export type Dictionaries = {
  catalogVersion: string
  cities: Choice[]
  originCityIds: string[]
  transports: Choice[]
  moods: Choice[]
}

export type Search = {
  originCityId: string
  dateFrom: string
  dateTo: string
  durationDays: number
  budgetRub: number
  maxTravelMinutes: number
  adults: number
  children: number
  transport: string
  mood: string
  excludedCityIds: string[]
  visitedCityIds: string[]
}

export type Errors = Record<string, string>

export function origins({ cities, originCityIds }: Dictionaries) {
  return cities.filter(city => originCityIds.includes(city.id))
}

function day(value: string) {
  if (typeof value !== 'string' || !/^\d{4}-\d{2}-\d{2}$/.test(value) || value.startsWith('0000')) return NaN
  const date = new Date(value)
  if (!Number.isFinite(date.getTime()) || date.toISOString().slice(0, 10) !== value) return NaN
  return date.getTime() / 86_400_000
}

export function tripDays(dateFrom: string, dateTo: string) {
  const days = day(dateTo) - day(dateFrom) + 1
  return days > 0 ? days : undefined
}

export function validCities(ids: string[], cities: Choice[]) {
  return Array.isArray(ids) && new Set(ids).size === ids.length &&
    ids.every(id => cities.some(city => city.id === id))
}

export function searchErrors(search: Search, data: Dictionaries) {
  const errors: Errors = {}
  for (const name of ['durationDays', 'budgetRub', 'maxTravelMinutes', 'adults', 'children'] as const) {
    const min = name === 'children' ? 0 : 1
    if (!Number.isSafeInteger(search[name]) || search[name] < min) {
      errors[name] = 'Введите целое число от ' + min + '.'
    }
  }

  const options = { originCityId: origins(data), transport: data.transports, mood: data.moods }
  for (const name of ['originCityId', 'transport', 'mood'] as const) {
    if (name === 'mood' && search.mood === '') continue
    if (!options[name].some(item => item.id === search[name])) errors[name] = 'Выберите вариант из списка.'
  }

  for (const name of ['excludedCityIds', 'visitedCityIds'] as const) {
    if (!validCities(search[name], data.cities)) errors[name] = 'Выберите города из списка.'
  }

  const from = day(search.dateFrom)
  const to = day(search.dateTo)
  if (!Number.isFinite(from)) errors.dateFrom = 'Укажите дату начала.'
  if (!Number.isFinite(to)) errors.dateTo = 'Укажите дату окончания.'
  if (to < from) errors.dateTo = 'Окончание поездки не может быть раньше начала.'
  else if (!errors.durationDays && search.durationDays > to - from + 1) {
    errors.durationDays = 'Сократите поездку или расширьте диапазон дат.'
  }
  return errors
}
