import { accountBinding, rememberBinding } from '@/api/accountBinding'
import { accountSignal } from '@/features/account/client'
import { publishDocumentAccess } from '@/features/account/documentRevocation'
import { isText } from '@/api/adventure'
import { order as orderSchema } from '@/api/order'
import { ensureOfflineShell } from '@/offlineShell'
import { readOfflineOriginal } from './original'
import { check, permitted, project, type DocumentOrder, type Order, type Original, type Trip } from './snapshot'
import { clearCopy, copyRevision, ownerKey, readCopy, valid, writeCopy, type Access, type Copy } from './storage'
import { identity, protect } from './vault'

type Session = Access & { tripId?: string }
type TripResponse = (Trip & { gameOnly?: false }) | { tripId: string; gameOnly: true }
type Page = { period: 'current' | 'past'; cursor?: string }
type Choice = { tripId: string; destination: string; stage: string }
export type Model = {
  choices?: Choice[]; next?: Page
  session?: Session; copy?: Copy; opened?: ArrayBuffer; available?: Original[]; message?: string
}
export type Action = { session: Session; browse?: Page; selected?: string; add?: { doc: Original; password: string } }
export type LostAccess = Pick<Access, 'accountId' | 'offlineBinding'> & { tripId?: string }

export function ownerOf(raw: Record<string, unknown>): Session {
  const { accountId, role, offlineBinding, expiresAt, idleExpiresAt, tripId } = raw
  check(role === 'user' && isText(accountId) && isText(offlineBinding) && isText(expiresAt) && isText(idleExpiresAt))
  const until = Math.min(Date.parse(expiresAt), Date.parse(idleExpiresAt))
  check(until > Date.now() && (tripId === undefined || isText(tripId)))
  return { accountId, offlineBinding, until, tripId }
}

function same(a: Access, b: Access) {
  return a.accountId === b.accountId && a.offlineBinding === b.offlineBinding
}

export function context(owner: Access, tripId: string, orderId: string) {
  return JSON.stringify([owner.accountId, owner.offlineBinding, tripId, orderId])
}

class Denied extends Error {
  readonly scope: 'session' | 'trip' | 'local'

  constructor(scope: Denied['scope']) {
    super()
    this.scope = scope
  }
}
class LoginRequired extends Denied {
  constructor() { super('session') }
}
class FileDenied extends Error {}

function path(id: string) {
  check(isText(id) && id !== '.' && id !== '..')
  return encodeURIComponent(id)
}

async function get(url: string, signal: AbortSignal, scope: 'session' | 'saved' | 'other' | 'file') {
  const before = accountBinding()
  const response = await fetch(url, {
    cache: 'no-store', credentials: 'same-origin', redirect: 'error',
    signal: AbortSignal.any([signal, AbortSignal.timeout(12_000)]),
  })
  signal.throwIfAborted()
  if (response.status === 401 && !rememberBinding(before, '')) throw new Error()
  // Отказ по списку, отдельному файлу или другой поездке не отзывает сохраненную поездку.
  if (response.status === 401) throw new LoginRequired()
  if (scope === 'file' && response.status === 403) throw new FileDenied()
  if ((scope === 'saved' || scope === 'session') && [403, 404, 410].includes(response.status)) {
    throw new Denied(scope === 'saved' ? 'trip' : 'session')
  }
  check(response.status === 200)
  return response
}

async function confirm(signal: AbortSignal, account: AbortSignal) {
  const before = accountBinding()
  const response = await get('/api/v1/session', signal, 'session')
  // Обрыв тела после HTTP 200 прерывает обновление, но не подтверждает отзыв сессии.
  const raw = await response.json()
  signal.throwIfAborted()
  if (isText(raw?.offlineBinding) && !rememberBinding(before, raw.offlineBinding)) throw new Error()
  if (!account.aborted && isText(raw?.accountId) && isText(raw.offlineBinding)) {
    window.dispatchEvent(new CustomEvent('offline-session', { detail: ownerKey(raw) }))
  }
  try {
    return ownerOf(raw)
  } catch {
    // Ошибка формата закрывает копию, но не подтверждает потерю прав на игру.
    const expired = [raw?.expiresAt, raw?.idleExpiresAt].some(value => Date.parse(value) <= Date.now())
    throw new Denied(expired || (isText(raw?.role) && raw.role !== 'user') ? 'session' : 'local')
  }
}

async function choices({ period, cursor }: Page, signal: AbortSignal) {
  const query = new URLSearchParams({ period })
  if (cursor) query.set('cursor', cursor)
  const { items, nextCursor } = await (await get('/api/v1/trips?' + query, signal, 'other')).json()
  check(Array.isArray(items) && (nextCursor === undefined || isText(nextCursor) && nextCursor !== cursor))
  const choices = items.map(({ tripId, destination, stage }: Choice) => {
    check(isText(tripId) && isText(destination) && ['revealed', 'travelling', 'finished'].includes(stage))
    return { tripId, destination, stage }
  })
  const next: Page | undefined = nextCursor ? { period, cursor: nextCursor } :
    period === 'current' ? { period: 'past' } : undefined
  return { choices, next }
}

async function postcard(url: string, signal: AbortSignal) {
  check(/^\/?postcards\/(?:[\w-]+\/)*[\w-]+\.svg$/.test(url))
  const response = await fetch('/' + url.replace(/^\//, ''), {
    cache: 'no-store', credentials: 'omit', redirect: 'error', signal: AbortSignal.any([signal, AbortSignal.timeout(12_000)]),
  })
  check(response.status === 200)
  const blob = await response.blob()
  check(blob.type.split(';')[0] === 'image/svg+xml' && blob.size > 0)
  const src = await new Promise<string>((resolve, reject) => {
    const reader = new FileReader()
    reader.onerror = () => reject(reader.error)
    reader.onload = () => resolve(String(reader.result))
    reader.readAsDataURL(blob.slice(0, blob.size, 'image/svg+xml'))
  })
  const image = new Image()
  image.src = src
  await image.decode()
  check(image.naturalWidth > 0 && image.naturalHeight > 0)
  return src
}

async function original(orderId: string, doc: Original, signal: AbortSignal) {
  const response = await get('/api/v1/orders/' + path(orderId) + '/documents/' +
    path(doc.documentId) + '/versions/' + doc.version, signal, 'file')
  return readOfflineOriginal(response)
}

const login = 'Для доступа войдите в свой аккаунт с подключением к интернету.'

function retainedFiles(copy: Copy, available: Original[], rechecking = false) {
  const allowed = new Set(available.map(identity))
  const files = rechecking ? copy.files : copy.files.concat(copy.held ?? [])
  return files.filter(f => allowed.has(identity(f.doc)))
}

// Чтение заказа может отозвать файлы, но не добавляет их и не продлевает срок копии.
export async function revokeUnavailableFiles(
  owner: Pick<Access, 'accountId' | 'offlineBinding'>, order: DocumentOrder,
  source: { revision: string | null } | { denied: Original },
) {
  const key = ownerKey(owner)
  const ownsCopy = () => copyRevision()?.startsWith(key)
  try {
    if (!ownsCopy()) return
    return await navigator.locks.request('tutu:offline', async () => {
      const save = async (next: Copy) => {
        await writeCopy(next)
        window.dispatchEvent(new Event('offline-files-revoked'))
      }
      const copy = await readCopy()
      if (!copy || ownerKey(copy.owner) !== key || copy.trip.tripId !== order.tripId ||
          copy.trip.order?.orderId !== order.orderId) return
      // 403 подтверждает отказ только для версии из URL. Остальные файлы сверять по старому заказу нельзя.
      if ('denied' in source) {
        const keep = ({ doc }: { doc: Original }) =>
          doc.documentId !== source.denied.documentId || doc.version !== source.denied.version
        const files = copy.files.filter(keep)
        const held = copy.held?.filter(keep)
        if (files.length !== copy.files.length || held?.length !== copy.held?.length) {
          await save({ ...copy, files, held })
        }
        return
      }
      const available = permitted(order)
      if (source.revision !== copyRevision()) {
        // Ответ мог опередить отмену или выдачу новой версии. До свежей сверки
        // спорные файлы остаются зашифрованными вне списка доступных оригиналов.
        const files = retainedFiles(copy, available, true)
        if (files.length !== copy.files.length) {
          const held = (copy.held ?? []).concat(copy.files.filter(f => !files.includes(f)))
          await save({ ...copy, files, held })
          return 'recheck'
        }
        return copy.held?.length ? 'recheck' : undefined
      }
      const files = retainedFiles(copy, available)
      if (copy.held?.length || files.length !== copy.files.length) await save({ ...copy, files, held: undefined })
    })
  } catch {
    // Сбой хранилища не должен скрывать результат отмены или оставлять доступ к старым PDF.
    if (ownsCopy()) window.dispatchEvent(new Event('account-expired'))
  } finally {
    // Просмотр в аккаунте может быть открыт без локальной копии.
    publishDocumentAccess(owner, order, source)
  }
}

// Повторное чтение и запись сериализованы между вкладками. Выход отменяет и ожидающие операции.
export async function synchronize(signal: AbortSignal, action: Action | undefined, onLost?: (detail: LostAccess) => void): Promise<Model> {
  return navigator.locks.request('tutu:offline', { signal }, async () => {
    let copy = await readCopy()
    signal.throwIfAborted()
    if (!navigator.onLine) return { copy, message: copy ? 'Нет сети. Доступен только просмотр.' : login }
    const account = accountSignal()
    let session: Session | undefined
    try {
      session = await confirm(signal, account)
      if (copy && !same(copy.owner, session)) throw new Denied('session')
      // За время ожидания блокировки другая вкладка могла сохранить новую копию.
      if (action && !same(action.session, session)) return { message: login }
      if (copy && session.until < copy.owner.until) {
        copy = { ...copy, owner: { ...copy.owner, until: session.until } }
        await writeCopy(copy, signal)
      }
      if (action?.browse) {
        const page = await choices(action.browse, signal)
        const owner = await confirm(signal, account)
        if (!same(owner, session) || session.until <= Date.now()) throw new Denied('session')
        return { session: owner, copy, ...page }
      }
      if (!copy && !action) return { session }
      const tripId = action?.add ? copy?.trip.tripId : action?.selected ?? action?.session.tripId ?? copy?.trip.tripId
      check(tripId && (!action || action.add || action.selected || action.session.tripId === session.tripId))
      const scope = copy?.trip.tripId === tripId ? 'saved' : 'other'
      const trip: TripResponse = await (await get('/api/v1/trips/' + path(tripId), signal, scope)).json()
      check(trip.tripId === tripId)
      if (trip.gameOnly === true) {
        if (session.until <= Date.now()) return { message: login }
        return {
          session, copy: copy && valid(copy) ? copy : undefined,
          message: 'Поездку без расчета нельзя сохранить для просмотра без сети.',
        }
      }
      const order: Order | undefined = trip.orderId === undefined ? undefined :
        orderSchema.parse(await (await get('/api/v1/orders/' + path(trip.orderId), signal, scope)).json())
      signal.throwIfAborted()
      check(!order || (order.orderId === trip.orderId && order.tripId === tripId))
      if (order) publishDocumentAccess(session, order, { revision: copyRevision() })
      const available = order ? permitted(order) : []
      const current = copy && copy.trip.tripId === tripId && copy.trip.order?.orderId === order?.orderId
      const files = current ? retainedFiles(copy!, available) : []
      // Отзыв фиксируется раньше загрузки изображений и замены снимка.
      if (copy && copy.trip.tripId === tripId && (copy.held?.length || files.length !== copy.files.length)) {
        copy = { ...copy, files, held: undefined }
        try {
          await writeCopy(copy, signal)
        } catch {
          throw new Denied('local')
        }
      }
      const snapshot = project(trip, order)
      await Promise.all(snapshot.adventure.passport.map(async card => {
        card.imagePath = await postcard(card.imagePath, signal)
      }))
      let opened: ArrayBuffer | undefined
      const add = action?.add
      if (add) {
        const doc = available.find(item => identity(item) === identity(add.doc))
        check(doc && order && current && add.password.length >= 10)
        try {
          opened = await original(order.orderId, doc, signal)
        } catch (error) {
          if (error instanceof FileDenied) publishDocumentAccess(session, order, { denied: doc })
          throw error
        }
        const file = await protect(doc, opened, add.password, context(session, tripId, order.orderId))
        check(!files.some(f => identity(f.doc) === identity(doc)))
        files.push(file)
      }
      if (action && !add) await ensureOfflineShell()
      const owner = await confirm(signal, account)
      if (!same(owner, session) || session.until <= Date.now()) throw new Denied('session')
      const { accountId, offlineBinding, until } = owner
      const saved = { owner: { accountId, offlineBinding, until }, savedAt: Date.now(), files, trip: snapshot }
      await writeCopy(saved, signal)
      return { session: owner, copy: saved, available, opened }
    } catch (error) {
      signal.throwIfAborted()
      if (error instanceof Denied) {
        if (copy && error.scope !== 'local') {
          const { accountId, offlineBinding } = copy.owner
          const detail: LostAccess = { accountId, offlineBinding }
          if (error.scope === 'trip') detail.tripId = copy.trip.tripId
          onLost?.(detail)
        }
        // Отказ по отдельному файлу или поездке не закрывает аккаунт.
        if (error instanceof LoginRequired && !account.aborted) {
          window.dispatchEvent(new CustomEvent('offline-session', { detail: null }))
        }
        await clearCopy()
        return { message: login }
      }
      if (session ? session.until <= Date.now() : !(error instanceof TypeError)) return { message: login }
      return {
        session, copy: copy && valid(copy) ? copy : undefined,
        message: 'Не удалось обновить поездку. Проверьте доступ к поездке, связь и свободное место. Повторите попытку.',
      }
    }
  })
}
