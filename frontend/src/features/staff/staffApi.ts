import { isText } from '@/api/adventure'
import type { StaffContext } from './StaffAccess'

export const permissions = {
  view: 'Просмотр поездок',
  edit: 'Изменение состава, взятие и закрытие платежных обращений',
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

const fieldLabels = new Map([
  ['login', 'Логин'], ['password', 'Пароль'], ['permissions', 'Права'], ['permissionsVersion', 'Версия прав'],
  ['action', 'Действие'], ['period', 'Период'], ['orderId', 'Номер заказа'], ['cursor', 'Страница'],
  ['serviceIds', 'Состав услуг'], ['revision', 'Версия поездки'], ['quoteVersion', 'Версия расчета'],
])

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
    const messages = Object.entries(fields ?? {}).flatMap(([field, message]) =>
      isText(message) ? [`${fieldLabels.get(field) ?? field} - ${message}`] : [])
    throw new InvalidInput(messages.join(' · ') || 'Проверьте введенные данные.')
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

export async function findInPages<T>(access: StaffContext, path: string,
  valid: (item: T) => boolean, matches: (item: T) => boolean) {
  const seen = new Set<string>()
  let query = ''
  do {
    const { items, nextCursor } = await page(access, path + query, valid)
    const match = items.find(matches)
    if (match || !nextCursor) return match
    if (seen.has(nextCursor)) throw new Error()
    seen.add(nextCursor)
    query = '?' + new URLSearchParams({ cursor: nextCursor })
  } while (!access.signal.aborted)
}
