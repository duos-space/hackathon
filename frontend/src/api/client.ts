import { canSend, isText, parseAdventure, resultStage, type Adventure, type Command } from './adventure'
import { readAdventure, sessionMarker, WebLocksUnavailable, withSessionLock } from './session'
import type { Errors } from './search'

const endpoint = '/api/v1/adventure'
const generationHeader = 'X-Adventure-Generation'
type Pending = 'read' | Command['action'] | null
type Snapshot = {
  adventure?: Adventure
  pending: Pending
  warning: string
  sessionVersion: number
  paused: boolean
}

function fieldErrors(value: unknown): Errors {
  if (value && typeof value === 'object' && !Array.isArray(value) &&
      Object.keys(value).length && Object.values(value).every(isText)) return value as Errors
  return { body: 'Проверьте параметры запроса.' }
}

function confirms(action: Command['action'], before: Adventure, after: Adventure) {
  if (after.stage !== resultStage[action] || after.revision !== before.revision + 1) return false
  if (action === 'start') return after.position === 0
  if (action === 'advance') return after.position === before.position + 1
  if (action === 'answer') return after.position === before.position
  return true
}

function failureMessage(action?: Command['action']) {
  if (!action) return 'Не удалось загрузить поездку. Проверьте соединение.'
  const message = action === 'search' ? 'Не удалось подтвердить поиск.' : 'Не удалось подтвердить действие.'
  return message + ' Обновите данные, чтобы проверить результат.'
}

export function createAdventureClient() {
  let state: Snapshot = { pending: null, warning: '', sessionVersion: 0, paused: true }
  let active: AbortController | undefined
  let generation: string | undefined
  const listeners = new Set<() => void>()
  let localMarker: string | null = null

  function replacedByAnotherTab(current: string | null) {
    return current !== null && current !== localMarker
  }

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
      const result = action
        ? await withSessionLock(controller.signal, async () => {
            if (active !== controller || state.adventure !== previous || state.warning) return
            if (replacedByAnotherTab(sessionMarker())) {
              publish({ warning: 'В другой вкладке началась новая сессия. Обновите данные.' })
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
      if (response.status === 409 || response.status === 503) {
        publish({ warning: response.status === 409
          ? 'Условия поездки изменились. Загрузите актуальные данные.'
          : 'Сервис временно недоступен. Повторите загрузку позже.' })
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
      localMarker = marker
      generation = nextGeneration
      publish({ adventure: next, warning: '' })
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

  // Запись привязана к снимку, который видел пользователь при выборе действия.
  async function send(page: Adventure, command: Command) {
    if (active || state.warning || !state.adventure || page !== state.adventure) return
    if (!canSend(page, command)) return
    return request(command)
  }

  return {
    load, send,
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
