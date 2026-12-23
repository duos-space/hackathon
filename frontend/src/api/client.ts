import { canSend, isText, parseAdventure, resultStage, type Adventure, type Command } from './adventure'
import { readAdventure, WebLocksUnavailable } from './session'
import type { Errors } from './search'

const endpoint = '/api/v1/adventure'
const generationHeader = 'X-Adventure-Generation'
type Pending = 'read' | Command['action'] | null
type Snapshot = {
  adventure?: Adventure
  pending: Pending
  warning: string
  sessionVersion: number
  tripVersion: number
  paused: boolean
}

function fieldErrors(value: unknown): Errors {
  if (value && typeof value === 'object' && !Array.isArray(value) &&
      Object.keys(value).length && Object.values(value).every(isText)) return value as Errors
  return { body: 'Проверьте параметры запроса.' }
}

function confirmsAdvance(before: Adventure, after: Adventure) {
  if (before.stage !== 'travelling' || after.stage !== 'travelling' ||
      after.position !== before.position + 1 || after.route.destination !== before.route.destination ||
      after.passport.length !== before.passport.length) return false
  // Шаг открывает только одну историю. Уже полученные результаты и маршрут неизменны.
  return before.route.points.every((point, index) => {
    const next = after.route.points[index]
    if (next?.pointId !== point.pointId || next.name !== point.name ||
        next.x !== point.x || next.y !== point.y) return false
    if (index === before.position) return next.task?.attempts === 0
    if (index > before.position) return true
    const task = point.task
    const updated = next.task
    return point.story === next.story && !!task && !!updated &&
      task.attempts === updated.attempts && task.result === updated.result &&
      task.type === updated.type && task.question === updated.question &&
      task.options.length === updated.options.length &&
      task.options.every(({ id, text }, i) =>
        id === updated.options[i]?.id && text === updated.options[i]?.text)
  })
}

function confirms(action: Command['action'], before: Adventure, after: Adventure) {
  if (after.stage !== resultStage[action] || after.revision !== before.revision + 1) return false
  if (action === 'start') return after.position === 0
  if (action === 'advance') return confirmsAdvance(before, after)
  if (action === 'answer') return after.position === before.position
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

export function createAdventureClient() {
  let state: Snapshot = { pending: null, warning: '', sessionVersion: 0, tripVersion: 0, paused: true }
  let active: AbortController | undefined
  let generation: string | undefined
  const listeners = new Set<() => void>()

  function publish(change: Partial<Snapshot>) {
    state = { ...state, ...change }
    state.paused = !!state.pending || !!state.warning || !state.adventure ||
      !canSend(state.adventure, { action: 'advance' })
    listeners.forEach(listener => listener())
  }

  async function request(command?: Command): Promise<Errors | undefined> {
    const previous = state.adventure
    const controller = new AbortController()
    active = controller
    const action = command?.action
    publish({ pending: action ?? 'read' })
    const timeout = window.setTimeout(() => {
      if (active !== controller) return
      active = undefined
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
      const response = action
        ? await fetch(endpoint + '/' + action, options)
        : await readAdventure(controller.signal)
      if (active !== controller) return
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
      if (response.status === 422 && command) {
        const error = await response.json()
        if (active === controller) return fieldErrors(error?.fields)
        return
      }
      if (response.status !== 200) throw new Error()
      const created = !command && response.headers.get('X-Adventure-Session-Created') === 'true'
      const nextGeneration = command ? generation : response.headers.get(generationHeader)
      const validGeneration = !!nextGeneration && /^[A-Za-z0-9_-]{43}$/.test(nextGeneration)
      const replaced = created || (validGeneration && nextGeneration !== generation)
      if (replaced && previous) {
        // Другая вкладка могла заменить cookie, пока текущая показывала прежнюю поездку.
        publish({ adventure: undefined, warning: '', sessionVersion: state.sessionVersion + 1 })
      }
      if (!validGeneration) throw new Error()
      const next = parseAdventure(await response.json())
      if (active !== controller) return
      if (created && (next.stage !== 'form' || next.revision !== 0)) throw new Error()
      if (action && (!previous || !confirms(action, previous, next))) {
        throw new Error()
      }
      if (!replaced && previous && next.revision < previous.revision) {
        publish({ warning: 'Получен устаревший ответ. Обновите данные. Если сессия завершилась, перезагрузите страницу.' })
        return
      }
      generation = nextGeneration
      const restarted = !command && !replaced && previous?.stage === 'travelling' &&
        next.stage === 'travelling' && !continuesTrip(previous, next)
      publish({
        adventure: next, warning: '',
        tripVersion: restarted ? state.tripVersion + 1 : state.tripVersion,
      })
    } catch (error) {
      if (active !== controller) return
      publish({ warning: error instanceof WebLocksUnavailable ? error.message : failureMessage(action) })
    } finally {
      window.clearTimeout(timeout)
      if (active === controller) {
        active = undefined
        publish({ pending: null })
      }
    }
  }

  function load() {
    if (active && state.pending !== 'read') return
    active?.abort()
    return request()
  }

  function disconnect() {
    if (state.adventure?.stage !== 'travelling') return
    active?.abort()
    active = undefined
    publish({ pending: null, warning: 'Связь прервалась. После подключения обновите данные поездки.' })
  }

  // Запись привязана к снимку, который видел пользователь при выборе действия.
  async function send(page: Adventure, command: Command) {
    if (active || state.warning || !state.adventure || page !== state.adventure) return
    if (!canSend(page, command)) return
    return request(command)
  }

  return {
    load, send, disconnect,
    getSnapshot: () => state,
    subscribe(listener: () => void) {
      listeners.add(listener)
      return () => { listeners.delete(listener) }
    },
    dispose() {
      active?.abort()
      active = undefined
    },
  }
}
