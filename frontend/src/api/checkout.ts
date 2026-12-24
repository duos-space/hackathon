import { accountBinding, rememberBinding } from '@/api/accountBinding'
import type { z } from 'zod'
import { revokeUnavailableFiles } from '@/features/offline/sync'
import { copyRevision, ownerKey } from '@/features/offline/storage'
import { readOriginal } from './original'
import {
  checkout, editableOrder, gameOnlySelection, itinerary, order, payment, session, travellers, trip,
  type DocumentInfo, type Itinerary, type Order, type PassengerOptions,
} from './order'

export type Selection = { revision: number; generation: string; destination: string }
export type CheckoutState = {
  route: Itinerary
  owner?: z.infer<typeof session>
  bound?: z.infer<typeof trip>
  order?: Order
  options?: PassengerOptions
}
export type CheckoutView = CheckoutState | { gameOnly: true; owner: z.infer<typeof session> }

export class CheckoutError extends Error {
  status: number
  readonly code?: string
  constructor(status: number, message: string, code?: string) {
    super(message)
    this.status = status
    this.code = code
  }
}

const path = encodeURIComponent
const orderPath = (value: Order) => '/orders/' + path(value.orderId)

async function request(url: string, signal: AbortSignal, body?: object, generation?: string) {
  const before = accountBinding()
  const headers = new Headers()
  if (generation) headers.set('X-Adventure-Generation', generation)
  if (body) {
    headers.set('Content-Type', 'application/json')
    headers.set('Idempotency-Key', crypto.randomUUID())
  }
  const response = await fetch('/api/v1' + url, {
    method: body ? 'POST' : 'GET', headers, body: JSON.stringify(body),
    signal: AbortSignal.any([signal, AbortSignal.timeout(10000)]),
    credentials: 'same-origin', cache: 'no-store', redirect: 'error',
  })
  if (!response.ok) {
    // У маршрута и привязки поездки есть отдельная гостевая сессия игры.
    if (response.status === 401) {
      const expired = !generation || (await response.json().catch(() => null))?.code === 'login_required'
      signal.throwIfAborted()
      if (expired && rememberBinding(before, '')) window.dispatchEvent(new Event('account-expired'))
      throw new CheckoutError(401, 'Обновите данные поездки.')
    }
    const problem = response.status === 409 || response.status === 422
      ? await response.json().catch(() => null) : null
    if (response.status === 409 && problem?.code === 'demo_order_missing') {
      throw new CheckoutError(409, 'Для этого маршрута и состава нет оплаченного демозаказа.')
    }
    if (response.status === 422) {
      const fields = Object.values(problem?.fields ?? {}).filter(value => typeof value === 'string')
      const message = typeof problem?.message === 'string' ? problem.message : ''
      throw new CheckoutError(422, fields.join(' ') || message || 'Проверьте состав группы и согласия.')
    }
    throw new CheckoutError(response.status, 'Обновите данные поездки.', problem?.code)
  }
  return response
}

async function choices(signal: AbortSignal): Promise<PassengerOptions> {
  const conditions = checkout.parse(await (await request('/checkout', signal)).json())
  const people: PassengerOptions['people'] = []
  const cursors = new Set<string>()
  let cursor: string | undefined
  do {
    const url = '/travellers' + (cursor ? '?cursor=' + path(cursor) : '')
    const page = travellers.parse(await (await request(url, signal)).json())
    people.push(...page.items)
    cursor = page.nextCursor
    if (cursor && cursors.has(cursor)) throw new Error()
    if (cursor) cursors.add(cursor)
  } while (cursor)
  return { ...conditions, people }
}

function checkTrip(bound: Pick<z.infer<typeof trip>, 'adventure'>, selection: Selection) {
  if (bound.adventure.revision !== selection.revision ||
      bound.adventure.route.destination !== selection.destination) {
    throw new CheckoutError(409, 'Изменилась активная поездка.')
  }
}

async function requestOrder(url: string, signal: AbortSignal, body?: object) {
  const revision = copyRevision()
  const response = await request(url, signal, body)
  return { value: order.parse(await response.json()), revision }
}

async function withOrder(
  state: CheckoutState, signal: AbortSignal, result: { value: Order; revision: string | null }, rechecking = false,
): Promise<CheckoutState> {
  const { value, revision } = result
  if (value.tripId !== state.bound?.tripId ||
      (state.bound.orderId && state.bound.orderId !== value.orderId) ||
      (state.order && value.quote.version < state.order.quote.version)) throw new Error()
  if (state.owner && await revokeUnavailableFiles(state.owner, value, { revision }) === 'recheck') {
    // Не повторяем команду. При еще одной гонке оставляем файлы до новой сверки.
    if (rechecking) throw new CheckoutError(409, 'Копия поездки снова изменилась.')
    return withOrder({ ...state, order: value, bound: { ...state.bound, orderId: value.orderId } },
      signal, await requestOrder(orderPath(value), signal), true)
  }
  return {
    ...state, bound: { ...state.bound, orderId: value.orderId }, order: value,
    options: editableOrder(value) ? state.options ?? await choices(signal) : undefined,
  }
}

async function restore(state: CheckoutState, signal: AbortSignal) {
  const id = state.bound?.orderId
  if (!id) return state
  return withOrder(state, signal, await requestOrder('/orders/' + path(id), signal))
}

async function readOwner(signal: AbortSignal) {
  const before = accountBinding()
  const owner = session.parse(await (await request('/session', signal)).json())
  signal.throwIfAborted()
  if (!rememberBinding(before, owner.offlineBinding)) throw new CheckoutError(409, 'Изменилась сессия.')
  const saved = copyRevision()
  if (saved && !saved.startsWith(ownerKey(owner))) window.dispatchEvent(new Event('account-expired'))
  return owner
}

export async function readItinerary(selection: Selection, signal: AbortSignal) {
  const url = '/adventure/itinerary?revision=' + selection.revision
  return itinerary.parse(await (await request(url, signal, undefined, selection.generation)).json())
}

export async function readCheckout(selection: Selection, signal: AbortSignal, previous?: CheckoutState): Promise<CheckoutView> {
  let route
  try {
    route = await readItinerary(selection, signal)
  } catch (error) {
    // Одного 409 недостаточно, чтобы отличить игру без расчета от устаревшего выбора.
    if (!(error instanceof CheckoutError) || error.status !== 409 || error.code !== 'action_unavailable') throw error
    const owner = await readOwner(signal)
    if (!owner.tripId || (previous?.owner && previous.owner.accountId !== owner.accountId)) throw error
    const snapshot = await (await request('/trips/' + path(owner.tripId), signal)).json()
    const game = gameOnlySelection.safeParse(snapshot)
    if (!game.success || game.data.tripId !== owner.tripId) throw error
    checkTrip(game.data, selection)
    return { gameOnly: true, owner }
  }
  let owner
  try {
    owner = await readOwner(signal)
  } catch (error) {
    if (error instanceof CheckoutError && error.status === 401) return { route }
    throw error
  }
  if (previous?.owner && previous.owner.accountId !== owner.accountId &&
      owner.tripId && owner.tripId === previous.bound?.tripId) {
    throw new CheckoutError(409, 'Изменился владелец поездки.')
  }
  const sameSession = previous?.owner && ownerKey(previous.owner) === ownerKey(owner)
  const { tripId } = owner
  if (!tripId) {
    // Другая вкладка могла перезапустить игру после чтения маршрута.
    if (sameSession && previous.bound) throw new CheckoutError(409, 'Изменилась активная поездка.')
    return { route, owner }
  }
  const bound = trip.parse(await (await request('/trips/' + path(tripId), signal)).json())
  checkTrip(bound, selection)
  if (bound.tripId !== tripId) throw new Error()
  return restore({ route: bound.itinerary, owner, bound }, signal)
}

export async function bindTrip(selection: Selection, expectedAccountId: string, signal: AbortSignal) {
  const response = await request('/trips', signal, {
    revision: selection.revision, expectedAccountId,
  }, selection.generation)
  const bound = trip.or(gameOnlySelection).parse(await response.json())
  checkTrip(bound, selection)
  return bound
}

export async function agree(state: CheckoutState, selection: Selection, mode: 'checkout' | 'prepaid', signal: AbortSignal) {
  if (!state.owner || state.order) throw new Error()
  const { revision, generation } = selection
  const bound = state.bound ?? await bindTrip(selection, state.owner.accountId, signal)
  if (bound.gameOnly) throw new CheckoutError(409, 'Для оформления нужен новый подбор.')
  checkTrip(bound, selection)
  const current = { ...state, bound, route: bound.itinerary }
  if (bound.orderId) return restore(current, signal)
  if (JSON.stringify(bound.itinerary) !== JSON.stringify(state.route)) return current
  const result = await requestOrder('/trips/' + path(bound.tripId) + '/orders', signal, {
    revision, routeVersion: bound.routeVersion, mode,
  })
  const { value } = result
  if (mode === 'prepaid' && value.tripId !== bound.tripId) {
    if (value.payment?.status !== 'confirmed' || value.acceptedVersion !== value.quote.version ||
        value.payment.quoteVersion !== value.quote.version || value.payment.amountKopecks !== value.quote.totalKopecks ||
        value.paidKopecks !== value.quote.totalKopecks || value.status !== 'complete') {
      throw new CheckoutError(409, 'Демозаказ еще не готов.')
    }
    const resumed = trip.parse(await (await request('/trips/' + path(value.tripId) + '/resume', signal, {
      revision, expectedAccountId: state.owner.accountId,
    }, generation)).json())
    if (resumed.tripId !== value.tripId || resumed.orderId !== value.orderId ||
        resumed.routeVersion !== bound.routeVersion || resumed.adventure.revision <= revision ||
        resumed.adventure.route.destination !== selection.destination) {
      throw new CheckoutError(409, 'Изменилась активная поездка.')
    }
    return withOrder({ ...state, bound: resumed, route: resumed.itinerary }, signal, result)
  }
  return withOrder(current, signal, result)
}

export async function changeOrder(state: CheckoutState, action: 'refresh' | 'cancellations', data: object, signal: AbortSignal) {
  if (!state.order) throw new Error()
  const result = await requestOrder(orderPath(state.order) + '/' + action, signal, {
    quoteVersion: state.order.quote.version, ...data,
  })
  return withOrder(state, signal, result)
}

export async function pay(value: Order, signal: AbortSignal) {
  const { version, totalKopecks, currency } = value.quote
  const response = await request(orderPath(value) + '/payments', signal, { quoteVersion: version, totalKopecks, currency })
  return payment.parse(await response.json())
}

export async function download(state: CheckoutState, doc: DocumentInfo, signal: AbortSignal) {
  const { order, owner } = state
  if (!order || !owner) throw new Error()
  const url = orderPath(order) + '/documents/' + path(doc.documentId) + '/versions/' + doc.version
  const response = await request(url, signal).catch(async error => {
    if (error instanceof CheckoutError && error.status === 403) {
      await revokeUnavailableFiles(owner, order, { denied: doc })
    }
    throw error
  })
  const { file, filename } = await readOriginal(response)
  signal.throwIfAborted()
  const link = document.createElement('a')
  link.href = URL.createObjectURL(file)
  link.download = filename
  link.click()
  window.setTimeout(() => URL.revokeObjectURL(link.href), 1000)
}
