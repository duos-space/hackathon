import { isText } from '@/api/adventure'
import type { StaffContext } from './StaffAccess'

export const permissions = {
  view: 'Просмотр поездок',
  edit: 'Изменение состава',
  protected: 'Данные и документы',
  issue: 'Выписка',
  reissue: 'Переоформление',
  cancel: 'Отмена',
  refund: 'Возврат',
}

export type Permission = keyof typeof permissions

export function isPermissions(value: unknown): value is Permission[] {
  return Array.isArray(value) && new Set(value).size === value.length &&
    value.every(key => isText(key) && Object.hasOwn(permissions, key))
}

export function pathId(id: string) {
  if (!isText(id) || id === '.' || id === '..') throw new Error()
  return encodeURIComponent(id)
}

export class Conflict extends Error {}
export class InvalidInput extends Error {}

type Write = { method: 'POST' | 'PATCH' | 'PUT' | 'DELETE'; body?: object }

export async function request(access: StaffContext, path: string, write?: Write) {
  access.signal.throwIfAborted()
  const headers = new Headers()
  if (write) headers.set('Idempotency-Key', crypto.randomUUID())
  if (write?.body) headers.set('Content-Type', 'application/json')
  const signal = AbortSignal.any([access.signal, AbortSignal.timeout(8000)])
  const response = await fetch('/api/v1' + path, {
    method: write?.method ?? 'GET', headers, body: JSON.stringify(write?.body),
    credentials: 'same-origin', cache: 'no-store', redirect: 'error', signal,
  })
  signal.throwIfAborted()
  if (response.status === 401 || response.status === 403) access.deny()
  if (response.status === 409) throw new Conflict()
  // Ошибка контрольного GET после записи не должна открывать старую форму повторно.
  if (response.status === 422 && (write || path.startsWith('/staff/trips?'))) {
    const { fields } = await response.json()
    const messages = Object.values(fields ?? {}).filter(isText)
    throw new InvalidInput(messages.join(' ') || 'Проверьте введенные данные.')
  }
  if (response.status !== (write?.method === 'DELETE' ? 204 : 200)) throw new Error()
  return response
}

export type Page<T> = { items: T[]; nextCursor?: string }

export async function page<T>(access: StaffContext, path: string, valid: (item: T) => boolean): Promise<Page<T>> {
  const data: Page<T> = await (await request(access, path)).json()
  if (!Array.isArray(data?.items) || !data.items.every(valid) ||
      (data.nextCursor !== undefined && !isText(data.nextCursor))) throw new Error()
  return data
}
