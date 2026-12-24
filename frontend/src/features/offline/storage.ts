import type { Snapshot } from './snapshot'
import type { Encrypted } from './vault'

export type Access = { accountId: string; offlineBinding: string; until: number }
export type Copy = { owner: Access; trip: Snapshot; savedAt: number; files: Encrypted[] }
export const marker = 'tutu:offline:v1'
export const accessChannel = 'tutu:offline:access-lost'

// Каждая запись копии меняет маркер, даже если владелец и срок остались прежними.
export function copyRevision() {
  try {
    return localStorage.getItem(marker)
  } catch {
    return null
  }
}

export function ownerKey({ accountId, offlineBinding }: Pick<Access, 'accountId' | 'offlineBinding'>) {
  return JSON.stringify([accountId, offlineBinding]) + ':'
}

// Для адресного отзыва до завершения чтения IndexedDB. Метка не дает доступа к копии.
export function copyOwner(revision: string | null) {
  if (!revision) return
  try {
    const pair = JSON.parse(revision.slice(0, revision.lastIndexOf(']:') + 1))
    if (!Array.isArray(pair) || pair.length !== 2 || !pair.every(value => typeof value === 'string' && value)) return
    return { accountId: pair[0] as string, offlineBinding: pair[1] as string }
  } catch {
    return
  }
}

export function binding(owner: Access) {
  return ownerKey(owner) + owner.until
}

export function valid(copy: Copy) {
  return Date.now() >= copy.savedAt && Date.now() < copy.owner.until &&
    localStorage.getItem(marker)?.startsWith(binding(copy.owner) + ':') === true
}

// Снимок и защищенный раздел записываются одной транзакцией. Маркер не дает прав на API.
async function database() {
  return new Promise<IDBDatabase>((resolve, reject) => {
    const request = indexedDB.open(marker, 1)
    request.onupgradeneeded = () => request.result.createObjectStore('offline')
    request.onerror = () => reject(request.error)
    request.onsuccess = () => resolve(request.result)
  })
}

async function transaction(mode: IDBTransactionMode, run: (store: IDBObjectStore) => void) {
  const db = await database()
  try {
    await new Promise<void>((resolve, reject) => {
      const tx = db.transaction('offline', mode)
      tx.oncomplete = () => resolve()
      tx.onabort = () => reject(tx.error)
      run(tx.objectStore('offline'))
    })
  } finally {
    db.close()
  }
}

export async function readCopy() {
  if (!localStorage.getItem(marker)) return
  let copy: Copy | undefined
  await transaction('readonly', store => {
    const snapshot = store.get('snapshot')
    const files = store.get('files')
    files.onsuccess = () => {
      if (snapshot.result) copy = { ...snapshot.result, files: files.result ?? [] }
    }
  })
  if (copy && valid(copy)) return copy
}

export async function writeCopy(copy: Copy, signal?: AbortSignal) {
  const { files, ...snapshot } = copy
  const last = localStorage.getItem(marker)
  function guard() {
    signal?.throwIfAborted()
    if (Date.now() >= copy.owner.until || last !== localStorage.getItem(marker)) throw new Error('Доступ изменился')
  }
  await transaction('readwrite', store => {
    guard()
    store.put(snapshot, 'snapshot')
    store.put(files, 'files')
  })
  guard()
  localStorage.setItem(marker, binding(copy.owner) + ':' + crypto.randomUUID())
}

export async function clearCopy() {
  localStorage.removeItem(marker)
  await transaction('readwrite', store => store.clear())
}
