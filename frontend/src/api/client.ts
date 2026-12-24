import { createCheckoutDraft } from '@/features/checkout/checkoutDraft'
import { canSend, isText, parseAdventure, resultStage, type Adventure, type Command } from './adventure'
import { readAdventure, sessionMarker, WebLocksUnavailable, withSessionLock } from './session'
import type { Errors } from './search'

const endpoint = '/api/v1/adventure'
const generationHeader = 'X-Adventure-Generation'
type Pending = 'read' | Command['action'] | null
type Snapshot = {
  adventure?: Adventure
  generation?: string
  pending: Pending
  envelopeNumber?: number
  warning: string
  sessionVersion: number
  tripVersion: number
  readVersion: number
  paused: boolean
}

export type { Pending }

function fieldErrors(value: unknown): Errors {
  if (value && typeof value === 'object' && !Array.isArray(value) &&
      Object.keys(value).length && Object.values(value).every(isText)) return value as Errors
  return { body: 'Проверьте параметры запроса.' }
}

function confirmsTripChange(before: Adventure, after: Adventure, change: 'advance' | 'finish' | 'unchanged' | { pointId: string }) {
  if (before.stage !== 'travelling' || after.stage !== (change === 'finish' ? 'finished' : 'travelling') ||
      after.position !== before.position + (change === 'advance' ? 1 : 0) ||
      after.route.destination !== before.route.destination) return false
  // Награда за прошлую точку может сдвинуть другие открытки в паспорте.
  if (!before.passport.every(card => after.passport.some(next =>
    next.pointId === card.pointId && next.title === card.title && next.imagePath === card.imagePath))) return false
  return before.route.points.every((point, index) => {
    const next = after.route.points[index]
    if (next?.pointId !== point.pointId || next.name !== point.name ||
        next.x !== point.x || next.y !== point.y) return false
    if (change === 'advance' && index === before.position) return next.task?.attempts === 0
    const task = point.task
    const updated = next.task
    if (point.story !== next.story) return false
    if (!task || !updated) return !task && !updated
    if (task.type !== updated.type || task.question !== updated.question ||
        task.options.length !== updated.options.length || task.options.some(({ id, text }, i) =>
          updated.options[i]?.id !== id || updated.options[i]?.text !== text)) return false
    if (typeof change === 'object' && point.pointId === change.pointId) return updated.attempts === task.attempts + 1
    return task.attempts === updated.attempts && task.result === updated.result
  })
}

function confirms(command: Command, before: Adventure, after: Adventure) {
  const { action } = command
  if (after.stage !== resultStage[action] || after.revision !== before.revision + 1) return false
  if (action === 'start') {
    return before.stage === 'revealed' && after.stage === 'travelling' && after.position === 0 &&
      before.route.destination === after.route.destination &&
      before.route.points.every((point, i) => {
        const stop = after.route.points[i]
        return stop?.pointId === point.pointId && stop.name === point.name && stop.x === point.x && stop.y === point.y
      })
  }
  if (action === 'advance' || action === 'finish') return confirmsTripChange(before, after, action)
  if (action === 'answer') return confirmsTripChange(before, after, command.data)
  return true
}

type Trip = Extract<Adventure, { stage: 'travelling' }>

function continuesTrip(before: Trip, after: Trip) {
  // В одной поездке каждую новую ревизию дает один шаг или одна попытка ответа.
  if (after.position < before.position) return false
  let changes = after.position - before.position
  for (const [index, point] of before.route.points.entries()) {
    const task = point.task
    const updated = after.route.points[index]?.task
    const attempts = (updated?.attempts ?? 0) - (task?.attempts ?? 0)
    if (attempts < 0 || (attempts === 0 && task && task.result !== updated?.result) ||
        (attempts > 0 && task?.result === 'correct')) return false
    changes += attempts
  }
  return after.revision - before.revision === changes
}

function failureMessage(action?: Command['action']) {
  if (!action) return 'Не удалось загрузить поездку. Проверьте соединение.'
  const message = action === 'search' ? 'Не удалось подтвердить поиск.' : 'Не удалось подтвердить действие.'
  return message + ' Обновите данные, чтобы проверить результат.'
}

// Канал ускоряет блокировку старых экранов. Защита записи остается на сервере.
function sessionChannel() {
  try {
    if (typeof BroadcastChannel !== 'undefined') return new BroadcastChannel('tutu:adventure:session')
  } catch {
    // Браузер может запретить канал. Метка снимка обязательна и в этом случае.
  }
}

export function createAdventureClient() {
  const checkoutDraft = createCheckoutDraft()
  let channel: BroadcastChannel | undefined
  let readingGeneration: string | undefined
  let state: Snapshot = { pending: null, warning: '', sessionVersion: 0, tripVersion: 0, readVersion: 0, paused: true }
  let active: AbortController | undefined
  const listeners = new Set<() => void>()
  let localMarker: string | null = null

  function replacedByAnotherTab(current: string | null) {
    return current !== null && current !== localMarker
  }

  function publish(change: Partial<Snapshot>) {
    if (change.warning || (change.adventure && change.adventure.stage !== 'revealed')) checkoutDraft.clear()
    state = { ...state, ...change }
    state.paused = !!state.pending || !!state.warning || !state.adventure ||
      !canSend(state.adventure, { action: 'advance' })
    listeners.forEach(listener => listener())
  }

  function sessionChanged(event: MessageEvent<unknown>) {
    // Уведомление не дает права писать с чужой меткой. Новый снимок получаем только из GET.
    const current = readingGeneration ?? state.generation
    if (!current || event.data === current) return
    invalidateSession()
  }

  function invalidateSession() {
    // GET без заголовков ждет тот же Web Lock и прочитает новую cookie.
    // Если уже читаем тело старого ответа, принимать его нельзя.
    const refreshing = state.pending === 'read' && !readingGeneration
    if (!refreshing) {
      active?.abort()
      active = undefined
    }
    readingGeneration = undefined
    localMarker = null
    publish({
      adventure: undefined, generation: undefined, envelopeNumber: undefined,
      pending: refreshing ? 'read' : null, sessionVersion: state.sessionVersion + 1,
      warning: refreshing ? '' : 'Поездка изменилась в другой вкладке. Обновите данные.',
    })
  }

  async function request(command?: Command): Promise<Errors | undefined> {
    const previous = state.adventure
    const generation = state.generation
    const controller = new AbortController()
    active = controller
    readingGeneration = undefined
    const action = command?.action
    // Номер относится только к этому выбору. После GET маршрут показывается сразу.
    const envelopeNumber = command?.action === 'reveal' && previous
      ? previous.offers.findIndex(offer => offer.offerId === command.data.offerId) + 1
      : undefined
    publish({ pending: action ?? 'read', envelopeNumber })
    const timeout = window.setTimeout(() => {
      if (active !== controller) return
      active = undefined
      readingGeneration = undefined
      controller.abort()
      publish({ pending: null, warning: failureMessage(action) })
    }, 8000)
    controller.signal.addEventListener('abort', () => window.clearTimeout(timeout), { once: true })
    try {
      const options: RequestInit = {
        credentials: 'same-origin', cache: 'no-store', signal: controller.signal,
      }
      if (command) {
        if (!generation) throw new Error()
        options.method = action === 'search' ? 'PUT' : 'POST'
        options.headers = { 'Content-Type': 'application/json', [generationHeader]: generation }
        const data = 'data' in command ? command.data : {}
        options.body = JSON.stringify({ ...data, revision: previous?.revision })
      }
      const result = action
        ? await withSessionLock(controller.signal, async () => {
            if (active !== controller || state.adventure !== previous || state.warning) return
            if (replacedByAnotherTab(sessionMarker())) {
              invalidateSession()
              return
            }
            const response = await fetch(endpoint + '/' + action, options)
            return { response, marker: localMarker }
          })
        : await readAdventure(controller.signal)
      if (!result || active !== controller) return
      const { response, marker } = result
      if (response.status === 401) {
        publish({ adventure: undefined, warning: command
          ? 'Не удалось подтвердить сессию. Обновите данные.'
          : 'Не удалось восстановить сессию. Проверьте cookie сайта.' })
        return
      }
      if (response.status === 409) {
        // Даже при той же ревизии после GET повтор шага требует ручного запуска.
        publish({
          warning: 'Условия поездки изменились. Загрузите актуальные данные.',
          tripVersion: action === 'advance' ? state.tripVersion + 1 : state.tripVersion,
        })
        return
      }
      if (response.status === 503) {
        publish({ warning: 'Сервис временно недоступен. Повторите загрузку позже.' })
        return
      }
      if (response.status === 422 && action === 'start') {
        publish({ warning: 'Не удалось начать поездку. Обновите данные маршрута.' })
        return
      }
      if (response.status === 422 && command) {
        const error = await response.json()
        if (active === controller) return fieldErrors(error?.fields)
        return
      }
      if (response.status !== 200) throw new Error()
      const created = !command && response.headers.get('X-Adventure-Session-Created') === 'true'
      const nextGeneration = command ? generation : response.headers.get(generationHeader)
      if (created) channel?.postMessage(nextGeneration)
      const validGeneration = !!nextGeneration && /^[A-Za-z0-9_-]{43}$/.test(nextGeneration)
      const replaced = created || (validGeneration && nextGeneration !== generation)
      if (replaced && state.adventure) {
        // Другая вкладка могла заменить cookie, пока текущая показывала прежнюю поездку.
        publish({ adventure: undefined, warning: '', sessionVersion: state.sessionVersion + 1 })
      }
      if (!validGeneration) throw new Error()
      if (!command) readingGeneration = nextGeneration
      const next = parseAdventure(await response.json())
      if (active !== controller) return
      if (created && (next.stage !== 'form' || next.revision !== 0)) throw new Error()
      if (!command && previous?.stage === 'travelling' && previous === state.adventure &&
          next.revision === previous.revision && !confirmsTripChange(previous, next, 'unchanged')) {
        publish({ warning: 'Данные поездки изменились без новой версии. Обновите данные еще раз.' })
        return
      }
      if (command && (!previous || !confirms(command, previous, next))) {
        throw new Error()
      }
      if (!replaced && previous && next.revision < previous.revision) {
        publish({ warning: 'Получен устаревший ответ. Обновите данные. Если сессия завершилась, перезагрузите страницу.' })
        return
      }
      const restarted = !command && !replaced && previous?.stage === 'travelling' &&
        next.stage === 'travelling' && !continuesTrip(previous, next)
      localMarker = marker
      publish({
        adventure: next, generation: nextGeneration, warning: '',
        readVersion: state.readVersion + (command ? 0 : 1),
        tripVersion: restarted ? state.tripVersion + 1 : state.tripVersion,
      })
    } catch (error) {
      if (active !== controller) return
      publish({ warning: error instanceof WebLocksUnavailable ? error.message : failureMessage(action) })
    } finally {
      window.clearTimeout(timeout)
      if (active === controller) {
        active = undefined
        readingGeneration = undefined
        publish({ pending: null })
      }
    }
  }

  function load() {
    if (active && state.pending !== 'read') return
    if (!channel) {
      channel = sessionChannel()
      if (channel) channel.onmessage = sessionChanged
    }
    active?.abort()
    return request()
  }

  function disconnect() {
    if (state.adventure?.stage !== 'travelling') return
    active?.abort()
    active = undefined
    readingGeneration = undefined
    publish({ pending: null, warning: 'Связь прервалась. После подключения обновите данные поездки.' })
  }

  // Запись привязана к снимку, который видел пользователь при выборе действия.
  async function send(page: Adventure, command: Command) {
    if (active || state.warning || !state.adventure || page !== state.adventure) return
    if (!canSend(page, command)) return
    return request(command)
  }

  return {
    load, send, disconnect, checkoutDraft,
    version() {
      const { generation } = state
      if (active || state.warning || !state.adventure || !generation) return
      return { generation, revision: state.adventure.revision, stage: state.adventure.stage }
    },
    forget(keepDraft = false) {
      // При уходе в кеш браузер может закрыть экран раньше его обработчика pagehide.
      if (keepDraft) checkoutDraft.save()
      else checkoutDraft.clear()
      active?.abort()
      active = undefined
      publish({ adventure: undefined, generation: undefined, sessionVersion: state.sessionVersion + 1, pending: null, warning: '' })
    },
    getSnapshot: () => state,
    subscribe(listener: () => void) {
      listeners.add(listener)
      return () => { listeners.delete(listener) }
    },
    dispose() {
      channel?.close()
      channel = undefined
      readingGeneration = undefined
      active?.abort()
      active = undefined
    },
  }
}
