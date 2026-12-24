import { searchErrors, validCities, type Choice, type Dictionaries, type Search } from './search'

export type Offer = {
  offerId: string
  atmosphere: string
  priceRub: number | string
  travelMinutes: number
  hints: string[]
}

export type Task = {
  type: 'single' | 'multiple' | 'order'
  question: string
  options: { id: string; text: string }[]
  attempts: number
  result: 'unanswered' | 'incorrect' | 'correct'
}

type Point = { pointId: string; name: string; x: number; y: number; story?: string; task?: Task }
export type Postcard = { pointId: string; title: string; imagePath: string }
type Summary = { visitedPointIds: string[]; completedCount: number }

export type SearchPage = {
  revision: number
  position: 0
  passport: []
  dictionaries: Dictionaries
} & (
  | { stage: 'form'; offers: [] }
  | { stage: 'offers'; offers: Offer[]; search: Search }
)

export type Journey = {
  revision: number
  route: { destination: string; points: Point[] }
  offers: []
  passport: Postcard[]
} & (
  | { stage: 'revealed'; position: 0 }
  | { stage: 'travelling'; position: number }
  | { stage: 'finished'; position: 5; summary: Summary }
)

export type Adventure = SearchPage | Journey

export type OwnerBinding = { accountId: string; offlineBinding: string }
export type CheckoutTrip = OwnerBinding & { tripId: string }

export type Command =
  | { action: 'search'; data: Search }
  | { action: 'reveal'; data: { offerId: string } }
  | { action: 'answer'; data: { pointId: string; answerIds: string[] } }
  | { action: 'start'; checkout: CheckoutTrip }
  | { action: 'start'; demo: true; owner?: OwnerBinding }
  | { action: 'advance' | 'finish' | 'restart' | 'back' }

export const resultStage = {
  search: 'offers', back: 'offers', reveal: 'revealed', start: 'travelling', advance: 'travelling',
  answer: 'travelling', finish: 'finished', restart: 'form',
} as const satisfies Record<Command['action'], Adventure['stage']>

export function canSend(page: Adventure, command: Command) {
  switch (command.action) {
    case 'restart': return true
    case 'back': return page.stage === 'revealed'
    case 'search': return page.stage === 'form' || page.stage === 'offers'
    case 'reveal': return page.stage === 'offers' &&
      page.offers.some(offer => offer.offerId === command.data.offerId)
    case 'start': return page.stage === 'revealed' && (!('demo' in command) || import.meta.env.MODE === 'game-demo')
    case 'advance': return page.stage === 'travelling' && page.position < page.route.points.length
    case 'finish': return page.stage === 'travelling' && page.position === page.route.points.length
    case 'answer': return page.stage === 'travelling' && page.route.points.some(point =>
      point.pointId === command.data.pointId && point.task && point.task.result !== 'correct')
  }
}

export function isText(value: unknown): value is string {
  return typeof value === 'string' && value.trim().length > 0
}

function validCatalog(data: Dictionaries) {
  const choices = (list: Choice[]) => Array.isArray(list) && list.length > 0 &&
    list.every(item => isText(item?.id) && isText(item?.label)) &&
    new Set(list.map(item => item.id)).size === list.length
  return isText(data?.catalogVersion) && [data.cities, data.moods, data.transports].every(choices) &&
    validCities(data.originCityIds, data.cities) && data.originCityIds.length > 0
}

function positive(value: number) {
  return Number.isSafeInteger(value) && value > 0
}

// С 2^46 рублей расстояние между соседними числами превышает копейку.
function validPrice(price: unknown) {
  if (typeof price === 'number') {
    return price >= 0.01 && price < 2 ** 46 && Number(price.toFixed(2)) === price
  }
  return typeof price === 'string' && /^[1-9]\d{13}\.\d{2}$/.test(price) &&
    price >= '70368744177664.00' && price <= '90071992547409.91'
}

const offerFields = new Set(['offerId', 'atmosphere', 'priceRub', 'travelMinutes', 'hints'])
// Десятичные координаты на карте или широта и долгота, в том числе с десятичной запятой.
const coordinatePair = /(?:^|[^\d.])(\d{1,3}[.,]\d+(?:\s*°)?(?:\s*[NS])?(?:\s*[,;]\s*|\s+)(?:y\s*=\s*)?[+−-]?\d{1,3}[.,]\d+)/i
const labeledCoordinate = /(?:широта|долгота|координаты)\s*[:=]?\s*[+−-]?\d{1,3}[.,]\d+|\d{1,3}[.,]\d+\s*°?\s*(?:[сю]\.?\s*ш|[вз]\.?\s*д)(?:[^\p{L}]|$)/iu
const dateLabel = /(?:^|[^\p{L}])(?:(?:даты|дни)(?:\s+\p{L}+)?|ярмарка)\s*:?\s*$/iu
const dateList = /^\d{1,2}\.\d{2}\b(?:,\s*\d{1,2}\.\d{2}\b)+(?:\s+и\s+\d{1,2}\.\d{2}\b)?/i

function hasCoordinates(text: string) {
  if (labeledCoordinate.test(text)) return true
  // Проверяем список с первого числа пары, чтобы дата рядом не скрыла долготу.
  for (;;) {
    const pair = coordinatePair.exec(text)
    if (!pair) return false
    const start = pair.index + pair[0].length - pair[1]!.length
    const list = dateList.exec(text.slice(start))?.[0]
    if (!list || (!/и/i.test(list) && !dateLabel.test(text.slice(0, start)))) return true
    for (const item of list.matchAll(/(\d{1,2})\.(\d{2})/g)) {
      const day = Number(item[1])
      const month = Number(item[2])
      // У короткой даты нет года, поэтому допускаем 29 февраля.
      if (month < 1 || month > 12 || day < 1 || day > new Date(Date.UTC(2000, month, 0)).getUTCDate()) return true
    }
    text = text.slice(start + list.length)
  }
}

function validOffers(offers: Offer[], cities: Choice[]) {
  const forbidden = cities.flatMap(city => [city.id.toLowerCase(), city.label.toLowerCase()])
  function safeText(value: string) {
    if (!isText(value) || hasCoordinates(value)) return false
    const text = value.toLowerCase()
    return !forbidden.some(token => text.includes(token))
  }
  return offers.length <= 3 && offers.every(offer =>
    safeText(offer?.offerId) && Object.keys(offer).every(key => offerFields.has(key)) &&
    safeText(offer.atmosphere) &&
    validPrice(offer.priceRub) && positive(offer.travelMinutes) &&
    Array.isArray(offer.hints) && offer.hints.length > 0 && offer.hints.every(safeText)) &&
    new Set(offers.map(offer => offer.offerId)).size === offers.length
}

function validPoint(point: Point, open: boolean) {
  if (!isText(point?.pointId) || !isText(point.name) ||
      ![point.x, point.y].every(value => Number.isFinite(value) && value >= 0 && value <= 1)) return false
  const { story, task } = point
  if (!open) return story === undefined && task === undefined
  return isText(story) && !!task && ['single', 'multiple', 'order'].includes(task.type) &&
    typeof task.question === 'string' && Array.isArray(task.options) && task.options.length >= 2 &&
    task.options.every(option => isText(option?.id) && typeof option.text === 'string') &&
    new Set(task.options.map(option => option.id)).size === task.options.length &&
    Number.isSafeInteger(task.attempts) && task.attempts >= 0 &&
    (task.attempts === 0) === (task.result === 'unanswered') &&
    ['unanswered', 'incorrect', 'correct'].includes(task.result)
}

function validJourney(page: Journey) {
  const { route, position, passport } = page
  if (!isText(route?.destination) || !Array.isArray(route.points) || route.points.length !== 5 ||
      !route.points.every((point, i) => validPoint(point, i < position))) return false
  const ids = route.points.map(point => point.pointId)
  const earned = route.points.filter(point => point.task?.result === 'correct')
  if (new Set(ids).size !== ids.length || passport.length !== earned.length ||
      !passport.every((card, i) => card?.pointId === earned[i]?.pointId &&
        typeof card.title === 'string' && typeof card.imagePath === 'string')) return false
  if (page.stage === 'revealed') return position === 0
  if (page.stage === 'travelling') return true
  const summary = page.summary
  return page.stage === 'finished' && position === 5 &&
    summary?.completedCount === passport.length && Array.isArray(summary.visitedPointIds) &&
    summary.visitedPointIds.length === 5 && ids.every((id, i) => summary.visitedPointIds[i] === id)
}

export function parseAdventure(value: unknown): Adventure {
  const page = value as Adventure
  if (Number.isSafeInteger(page?.revision) && page.revision >= 0 &&
      Number.isSafeInteger(page.position) && page.position >= 0 && page.position <= 5 &&
      Array.isArray(page.offers) && Array.isArray(page.passport) &&
      (page.stage === 'finished' || !('summary' in page))) {
    if (page.stage === 'form' || page.stage === 'offers') {
      if (page.position === 0 && !page.passport.length && !('route' in page) && validCatalog(page.dictionaries)) {
        if (page.stage === 'form' && !page.offers.length && !('search' in page)) return page
        if (page.stage === 'offers' && validOffers(page.offers, page.dictionaries.cities) &&
            page.search && typeof page.search === 'object' && !('revision' in page.search) &&
            !Object.keys(searchErrors(page.search, page.dictionaries)).length) return page
      }
    } else if (!page.offers.length && !('search' in page) && !('dictionaries' in page) && validJourney(page)) {
      return page
    }
  }
  throw new Error('Не удалось прочитать состояние поездки.')
}
