import { permitted, type DocumentOrder, type Original } from '@/features/offline/snapshot'
import type { Session } from './client'

type Owner = Pick<Session, 'accountId' | 'offlineBinding'>
type Source = { denied: Original } | { revision: string | null }
type Update = { scope: string } & ({ denied: string } | { available: string[] })

const channel = 'tutu:document-access'
const scope = (owner: Owner, order: DocumentOrder) =>
  JSON.stringify([owner.accountId, owner.offlineBinding, order.tripId, order.orderId])
const version = (file: Original) => JSON.stringify([file.documentId, file.version])

function connect() {
  try {
    if (typeof BroadcastChannel === 'function') return new BroadcastChannel(channel)
  } catch {
    // В изолированных вкладках канал может быть запрещен.
  }
}

// Сообщаем только идентификаторы. Отзыв действует и без сохраненной копии.
export function publishDocumentAccess(owner: Owner, order: DocumentOrder, source: Source) {
  const key = scope(owner, order)
  const update: Update = 'denied' in source
    ? { scope: key, denied: version(source.denied) }
    : { scope: key, available: permitted(order).map(version) }
  const bus = connect()
  if (bus) {
    try {
      bus.postMessage(update)
      return
    } catch {
      // Канал мог закрыться после создания. Пробуем событие хранилища.
    } finally {
      bus.close()
    }
  }
  window.dispatchEvent(new CustomEvent(channel, { detail: update }))
  try {
    localStorage.setItem(channel, JSON.stringify(update))
    localStorage.removeItem(channel)
  } catch {
    // Отказ хранилища не мешает закрыть оригинал в этой вкладке.
  }
}

export function watchDocument(owner: Owner, order: DocumentOrder, file: Original, revoke: () => void) {
  const key = scope(owner, order)
  const target = version(file)
  function receive(update: Update) {
    if (update?.scope !== key) return
    if ('denied' in update ? update.denied === target :
      Array.isArray(update.available) && !update.available.includes(target)) revoke()
  }
  function local(event: Event) { receive((event as CustomEvent<Update>).detail) }
  function changed(event: StorageEvent) {
    if (event.key !== channel || !event.newValue) return
    try { receive(JSON.parse(event.newValue)) } catch { return }
  }
  const bus = connect()
  if (bus) bus.onmessage = event => receive(event.data)
  window.addEventListener(channel, local)
  window.addEventListener('storage', changed)
  return () => {
    bus?.close()
    window.removeEventListener(channel, local)
    window.removeEventListener('storage', changed)
  }
}
