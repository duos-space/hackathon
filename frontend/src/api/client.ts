import { bindTrip } from './checkout'
import { createCheckoutDraft } from '@/features/checkout/checkoutDraft'
import { canSend, isText, parseAdventure, resultStage, type Adventure, type CheckoutTrip, type Command, type OwnerBinding } from './adventure'
import { atDeadline, generationKey, readAdventure, sessionMarker, WebLocksUnavailable, withSessionLock } from './session'
import type { Errors } from './search'
import { AccessLost, AccountLost, openEvents, positionEvent, readOwner, readTracking, type OwnerAccess, type Tracking } from './tripEvents'
import { accessChannel, copyRevision, ownerKey, readCopy } from '@/features/offline/storage'

const endpoint = '/api/v1/adventure'
const generationHeader = 'X-Adventure-Generation'
const tripHeader = 'X-Adventure-Trip'
type Pending = 'read' | Command['action'] | null
type Snapshot = {
  adventure?: Adventure
  generation?: string
  envelopeNumber?: number
  tracking?: Tracking
  positionTime?: string
  pending: Pending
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
  if (after.position < before.position || before.route.destination !== after.route.destination ||
      before.route.points.some((p, i) => p.pointId !== after.route.points[i]?.pointId)) return false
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

async function reportDenial(access: OwnerBinding, tripId?: string) {
  // В другой вкладке может остаться открытая карта даже без сохраненной копии.
  const { accountId, offlineBinding } = access
  try {
    const channel = new BroadcastChannel(accessChannel)
    try {
      channel.postMessage(tripId ? { accountId, offlineBinding, tripId } : { accountId, offlineBinding })
    } finally {
      channel.close()
    }
  } catch {
    // Запрет межвкладочного канала не должен помешать локальному отзыву.
  }
  const revision = copyRevision()
  if (!revision?.startsWith(ownerKey(access))) return
  if (tripId) {
    // Отказ по одной поездке не отзывает другую копию той же сессии.
    const saved = await readCopy().catch(() => undefined)
    if (saved?.trip.tripId !== tripId || copyRevision() !== revision) return
  }
  // Отказ по одной поездке закрывает ее копию, сохраняя вход в профиль.
  window.dispatchEvent(new Event(tripId ? 'offline-owner-changed' : 'account-expired'))
}

// Закрытие канала с кодом 1008 или смена игровой cookie сами по себе не означают выход.
async function checkAccount(access: OwnerBinding) {
  if (!navigator.onLine) return
  try {
    await readOwner(AbortSignal.timeout(8000), access)
  } catch (error) {
    // За время запроса другая вкладка могла сохранить копию новой сессии.
    if (error instanceof AccountLost) await reportDenial(access)
  }
}

function checkSavedSession(access: OwnerBinding) {
  if (copyRevision()?.startsWith(ownerKey(access))) void checkAccount(access)
}

export function createAdventureClient() {
  const checkoutDraft = createCheckoutDraft()
  let channel: BroadcastChannel | undefined
  let readingGeneration: string | undefined
  let state: Snapshot = { pending: null, warning: '', sessionVersion: 0, tripVersion: 0, readVersion: 0, paused: true }
  let active: AbortController | undefined
  let stream: ReturnType<typeof openEvents> | undefined
  let owner: OwnerAccess | undefined
  let cancelExpiry: (() => void) | undefined
  let starting: CheckoutTrip | undefined
  let retry: number | undefined
  let retryDelay = 0
  const listeners = new Set<() => void>()
  let localMarker: string | null = null

  function replacedByAnotherTab(expected = localMarker) {
    const current = sessionMarker()
    return current !== null && current !== expected
  }

  function publish(change: Partial<Snapshot>) {
    if (change.warning || (change.adventure && change.adventure.stage !== 'revealed')) checkoutDraft.clear()
    state = { ...state, ...change }
    state.paused = !!state.pending || !!state.warning || !state.adventure ||
      !canSend(state.adventure, { action: 'advance' })
    listeners.forEach(listener => listener())
  }

  function closeStream() {
    window.clearTimeout(retry)
    stream?.close()
    stream = undefined
  }

  function checkOwnerSession(event: StorageEvent) {
    if (event.key !== null && event.key !== generationKey) return
    if (owner && replacedByAnotherTab()) invalidateSession()
  }

  function accessLost(event: Event) {
    const binding = starting ?? owner
    if (!binding) return
    const lost = (event as CustomEvent<OwnerBinding & { tripId?: string }>).detail
    if (lost && (ownerKey(lost) !== ownerKey(binding) ||
        (lost.tripId && lost.tripId !== (binding.tripId ?? state.tracking?.tripId)))) return
    revoke()
  }

  function setOwner(access?: OwnerAccess) {
    cancelExpiry?.()
    owner = access
    if (owner) {
      window.addEventListener('storage', checkOwnerSession)
      document.addEventListener('visibilitychange', returnToTrip)
      window.addEventListener('pageshow', restorePage)
      cancelExpiry = atDeadline(owner.expires, revoke)
    } else {
      window.removeEventListener('storage', checkOwnerSession)
      document.removeEventListener('visibilitychange', returnToTrip)
      window.removeEventListener('pageshow', restorePage)
    }
  }

  function revoke(): undefined {
    closeStream()
    setOwner()
    readingGeneration = undefined
    active?.abort()
    active = undefined
    publish({ adventure: undefined, generation: undefined, envelopeNumber: undefined, tracking: undefined, positionTime: undefined, pending: null,
      sessionVersion: state.sessionVersion + 1, warning: 'Доступ к поездке завершен. Проверьте сессию.' })
  }

  function personalFinal() {
    // При повторной проверке карточка скрыта, но прежний владелец нужен для сверки.
    return owner && (!state.adventure || state.adventure.stage === 'finished')
  }

  function returnToTrip() {
    if (document.hidden || !owner) return
    if (owner.expires <= Date.now()) return revoke()
    if (state.pending === 'finish' || state.pending === 'restart') {
      // Скрываем личные данные до сверки результата команды, включая отказ и тайм-аут.
      publish({ adventure: undefined, tracking: undefined, positionTime: undefined })
      return
    }
    // После ошибки команды подписка уже закрыта и больше не сообщит об отзыве.
    if (personalFinal() || (!stream && state.adventure?.stage === 'travelling')) {
      if (navigator.onLine) void load()
      else disconnect()
    }
  }

  function restorePage(event: PageTransitionEvent) {
    if (event.persisted) returnToTrip()
  }

  function reconnect() {
    if ((state.tracking || personalFinal()) && !active && navigator.onLine) void load()
  }

  function interrupted(denied: boolean, mismatch = false) {
    if (denied) {
      if (owner) void checkAccount(owner)
      return revoke()
    }
    disconnect()
    if (navigator.onLine) {
      // Только первое расхождение при данном прогрессе требует немедленной сверки.
      const delay = mismatch ? retryDelay : Math.max(1000, retryDelay)
      retryDelay = Math.min(30000, Math.max(1000, delay * 2))
      if (delay === 0) reconnect()
      else retry = window.setTimeout(reconnect, delay)
    }
  }

  function receive(data: string) {
    if (!state.tracking || state.adventure?.stage !== 'travelling') return
    if (!owner || owner.expires <= Date.now()) return revoke()
    try {
      const tracking = positionEvent(data, state.tracking, state.adventure)
      if (tracking) {
        retryDelay = 0
        publish({ tracking, positionTime: tracking.updatedAt })
      }
    } catch {
      interrupted(false, true)
    }
  }

  function sessionChanged(event: MessageEvent<unknown>) {
    // Уведомление не дает права писать с чужой меткой. Новый снимок получаем только из GET.
    const current = readingGeneration ?? state.generation
    if (!current || event.data === current) return
    invalidateSession()
  }

  function invalidateSession(): undefined {
    if (owner) void checkSavedSession(owner)
    closeStream()
    setOwner()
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
      tracking: undefined, positionTime: undefined,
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
    // До первого GET /session владельца знаем только из показанного заказа.
    let checkout = command?.action === 'start' && 'checkout' in command ? command.checkout : undefined
    starting = checkout
    // Номер относится только к этому выбору. После GET маршрут показывается сразу.
    const envelopeNumber = command?.action === 'reveal' && previous
      ? previous.offers.findIndex(offer => offer.offerId === command.data.offerId) + 1
      : undefined
    if (!command && personalFinal()) {
      publish({ pending: 'read', adventure: undefined, generation: undefined, warning: '' })
    } else {
      publish({ pending: action ?? 'read', envelopeNumber })
    }
    // Только возврат во время команды скрывает снимок без отмены запроса.
    function needsRefresh() {
      return (action === 'finish' || action === 'restart') && owner && !state.adventure
    }
    function refreshAfterCommand() {
      if (navigator.onLine) void load()
      else disconnect()
    }
    let timeout: number | undefined
    function timedOut() {
      if (active !== controller) return
      active = undefined
      readingGeneration = undefined
      starting = undefined
      controller.abort()
      closeStream()
      if (needsRefresh()) return refreshAfterCommand()
      publish({ pending: null, warning: failureMessage(action) })
    }
    // У каждого запроса и подключения свой срок, включая чтение тела.
    function renew() {
      controller.signal.throwIfAborted()
      window.clearTimeout(timeout)
      timeout = window.setTimeout(timedOut, 8000)
    }
    renew()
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
            if (replacedByAnotherTab()) {
              invalidateSession()
              return
            }
            if (command?.action === 'start' && 'demo' in command && command.owner &&
                previous?.stage === 'revealed' && generation) {
              const { accountId, offlineBinding } = command.owner
              const bound = await bindTrip({
                revision: previous.revision, generation, destination: previous.route.destination,
              }, accountId, controller.signal)
              if (active !== controller || state.adventure !== previous || replacedByAnotherTab()) throw new AccessLost()
              if (bound.orderId) throw new Error('У поездки есть заказ.')
              starting = checkout = { accountId, offlineBinding, tripId: bound.tripId }
              renew()
            }
            const response = await fetch(endpoint + '/' + action, options)
            return { response, marker: localMarker }
          })
        : await readAdventure(controller.signal)
      if (!result || active !== controller) return
      const { response, marker } = result
      if (response.status === 401 || response.status === 403) {
        const binding = checkout ?? owner
        if (binding) {
          void checkAccount(binding)
          return revoke()
        }
        publish({ adventure: undefined, generation: undefined, envelopeNumber: undefined, warning: command
          ? 'Не удалось подтвердить сессию. Обновите данные.'
          : 'Не удалось восстановить сессию. Проверьте cookie сайта.' })
        return
      }
      if (needsRefresh()) return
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
      if (replaced && owner) void checkSavedSession(owner)
      if (replaced && state.adventure) {
        // Другая вкладка могла заменить cookie, пока текущая показывала прежнюю поездку.
        setOwner()
        publish({ adventure: undefined, generation: undefined, envelopeNumber: undefined, tracking: undefined, positionTime: undefined,
          warning: '', sessionVersion: state.sessionVersion + 1 })
      }
      if (!validGeneration) throw new Error()
      if (!command) readingGeneration = nextGeneration
      let next = parseAdventure(await response.json())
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
      if (needsRefresh()) return
      const tripId = response.headers.get(tripHeader)
      const restarted = !command && !replaced && previous?.stage === 'travelling' && next.stage === 'travelling' &&
        (!continuesTrip(previous, next) || (!!tripId && !!state.tracking && tripId !== state.tracking.tripId))
      let tracking = restarted ? undefined : state.tracking
      let positionTime = state.positionTime
      if (next.stage !== 'travelling' && next.stage !== 'finished') {
        setOwner()
      } else if (!command || action === 'start') {
        if (!navigator.onLine) throw new Error()
        // Вход в другой вкладке меняет cookie аккаунта без смены локальной метки игры.
        // Для финала нет снимка движения, поэтому подтверждаем игру после чтения прав.
        const confirmGame = async () => {
          renew()
          const { response: check } = await readAdventure(controller.signal)
          if (active !== controller) return
          if (check.status !== 200 && check.status !== 401 && check.status !== 403) throw new Error()
          if (check.status !== 200 || check.headers.get(generationHeader) !== nextGeneration ||
              check.headers.get('X-Adventure-Session-Created') === 'true' ||
              (tripId && check.headers.get(tripHeader) !== tripId)) {
            // Между проверкой владельца и контрольным GET мог произойти выход.
            if (owner) checkSavedSession(owner)
            throw new AccessLost()
          }
          const confirmed = parseAdventure(await check.json())
          if (confirmed.stage !== next.stage || confirmed.revision !== next.revision) throw new AccessLost()
          next = confirmed
        }
        // Только сервер знает, привязана ли эта игра к аккаунту. Старые версии
        // не возвращают заголовок, поэтому для них сохраняем проверку по сессии.
        const guest = tripId === 'guest'
        if (guest && (checkout || owner)) throw new AccessLost()
        renew()
        const access = guest ? undefined : await readOwner(controller.signal, checkout ?? owner,
          checkout || tripId !== null ? undefined : confirmGame)
        if (active !== controller) return
        const expectedId = tripId ?? checkout?.tripId
        if (!guest && expectedId !== undefined) {
          if (!access || !isText(expectedId) || (checkout && checkout.tripId !== expectedId) ||
              (access.tripId !== undefined && access.tripId !== expectedId)) throw new AccessLost()
          access.tripId = expectedId
        }
        // Обработчик storage должен сравнивать с меткой именно этого чтения.
        if (access && replacedByAnotherTab(marker)) return invalidateSession()
        localMarker = marker
        setOwner(access)
        if (access && next.stage === 'finished') {
          if (!navigator.onLine) return disconnect()
          await confirmGame()
          if (active !== controller) return
          if (!navigator.onLine) return disconnect()
        }
      }
      if (owner && owner.expires <= Date.now()) return revoke()
      if (next.stage !== 'travelling') {
        closeStream()
        tracking = undefined
        positionTime = undefined
      } else if (!command || action === 'start') {
        const trip = owner && await readTracking(next, controller.signal, owner, tracking, renew)
        if (active !== controller) return
        if (trip && !confirmsTripChange(next, trip.snapshot, 'unchanged')) throw new Error()
        if (!tracking || trip?.tracking.sequence !== tracking.sequence) retryDelay = 0
        tracking = trip?.tracking
        positionTime = tracking?.updatedAt ?? new Date().toISOString()
      } else if (action === 'advance') {
        positionTime = new Date().toISOString()
      }
      // Пока читали права и позицию, другая вкладка могла создать новую сессию.
      if (owner && replacedByAnotherTab(marker)) return invalidateSession()
      localMarker = marker
      publish({
        adventure: next, generation: nextGeneration, tracking, positionTime, warning: '',
        readVersion: state.readVersion + (command ? 0 : 1),
        tripVersion: restarted ? state.tripVersion + 1 : state.tripVersion,
      })

      if (tracking && !stream) {
        renew()
        stream = openEvents(tracking, receive, interrupted)
        await stream.ready
      }
    } catch (error) {
      if (active !== controller) return
      if (error instanceof AccessLost) {
        const binding = checkout ?? owner
        if (binding && (error instanceof AccountLost || error.tripId)) void reportDenial(binding, error.tripId)
        return revoke()
      }
      publish({ warning: error instanceof WebLocksUnavailable ? error.message : failureMessage(action) })
    } finally {
      window.clearTimeout(timeout)
      if (starting === checkout) starting = undefined
      if (active === controller) {
        active = undefined
        readingGeneration = undefined
        if (needsRefresh()) refreshAfterCommand()
        else {
          if (state.warning) closeStream()
          publish({ pending: null })
        }
      }
    }
  }

  function load() {
    if (active && state.pending !== 'read') return
    closeStream()
    window.addEventListener('offline-access-lost', accessLost)
    if (!channel) {
      channel = sessionChannel()
      if (channel) channel.onmessage = sessionChanged
    }
    active?.abort()
    return request()
  }

  function disconnect(): undefined {
    closeStream()
    const final = personalFinal()
    if (!final && state.adventure?.stage !== 'travelling') return
    active?.abort()
    active = undefined
    readingGeneration = undefined
    if (final) {
      publish({ pending: null, adventure: undefined, generation: undefined,
        warning: 'Нет связи. После подключения проверим доступ к итогам поездки.' })
      return
    }
    publish({ pending: null, warning: 'Связь прервалась. После подключения обновите данные поездки.' })
  }

  // Запись привязана к снимку, который видел пользователь при выборе действия.
  async function send(page: Adventure, command: Command) {
    if (active || state.warning || !state.adventure || page !== state.adventure) return
    if (owner && owner.expires <= Date.now()) return revoke()
    if (page.stage === 'travelling' && !navigator.onLine) return disconnect()
    if (!canSend(page, command)) return
    return request(command)
  }

  return {
    load, send, disconnect, reconnect, checkoutDraft,
    confirmSession(binding: OwnerBinding, deadline: number) {
      if (!owner || ownerKey(binding) !== ownerKey(owner)) return
      const expires = Math.min(deadline, owner.absoluteExpires)
      if (expires > owner.expires) setOwner({ ...owner, expires })
    },
    version() {
      const { generation } = state
      if (active || state.warning || !state.adventure || !generation) return
      return { generation, revision: state.adventure.revision, stage: state.adventure.stage }
    },
    forget(keepDraft = false) {
      // При уходе в кеш браузер может закрыть экран раньше его обработчика pagehide.
      if (keepDraft) checkoutDraft.save()
      else checkoutDraft.clear()
      closeStream()
      setOwner()
      starting = undefined
      readingGeneration = undefined
      active?.abort()
      active = undefined
      publish({ adventure: undefined, generation: undefined, tracking: undefined, positionTime: undefined,
        envelopeNumber: undefined, sessionVersion: state.sessionVersion + 1, pending: null, warning: '' })
    },
    getSnapshot: () => state,
    subscribe(listener: () => void) {
      listeners.add(listener)
      return () => { listeners.delete(listener) }
    },
    dispose() {
      window.removeEventListener('offline-access-lost', accessLost)
      closeStream()
      setOwner()
      channel?.close()
      channel = undefined
      readingGeneration = undefined
      active?.abort()
      active = undefined
    },
  }
}
