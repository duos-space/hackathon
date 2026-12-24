import { accountBinding, rememberBinding } from '@/api/accountBinding'
import { isText } from '@/api/adventure'

export type Session = {
  accountId: string
  displayName: string
  role: 'user' | 'manager' | 'supervisor'
  offlineBinding: string
  expiresAt: string
  idleExpiresAt: string
  tripId?: string
}

export function sameSession(current: Session | undefined, expected: Session) {
  return current?.accountId === expected.accountId && current.offlineBinding === expected.offlineBinding
}

export function deadline(session: Session, confirmed?: Session) {
  const absolute = Date.parse(session.expiresAt)
  const idle = Date.parse(session.idleExpiresAt)
  if (!confirmed || !sameSession(confirmed, session)) return Math.min(absolute, idle)
  // Два снимка одной сессии могут прийти в обратном порядке. Продлевается только срок простоя.
  return Math.min(absolute, Date.parse(confirmed.expiresAt), Math.max(idle, Date.parse(confirmed.idleExpiresAt)))
}

export function segment(id: string) {
  if (!isText(id) || id === '.' || id === '..') throw new Error('Неверный идентификатор.')
  return encodeURIComponent(id)
}

export class AccountError extends Error {
  readonly status: number
  constructor(status: number) {
    const messages: Record<number, string> = {
      401: 'Проверьте тестовый логин и пароль.',
      403: 'Нет доступа к этим данным.',
      409: 'Данные изменились. Проверьте их и повторите действие.',
      422: 'Проверьте введенные данные.',
    }
    super(messages[status] ?? 'Сервис аккаунта недоступен. Проверьте соединение и обновите данные.')
    this.status = status
  }
}

export class GameSessionRequired extends AccountError {
  constructor() {
    super(401)
    this.message = 'Игровая сессия изменилась. Продолжите поездку еще раз.'
  }
}

export class LoginTaken extends AccountError {
  constructor() {
    super(409)
    this.message = 'Логин занят. Выберите другой логин или войдите в аккаунт.'
  }
}

// Все запросы предыдущего владельца утрачивают силу одновременно.
let scope = new AbortController()
export function accountSignal() {
  return scope.signal
}

export function clearRequests() {
  scope.abort()
  scope = new AbortController()
}

export async function accountRequest<T>(
  path: string, options: RequestInit = {}, read: (response: Response) => Promise<T> = response => response.json(),
): Promise<T> {
  const before = accountBinding()
  const signals = [scope.signal, AbortSignal.timeout(8000)]
  if (options.signal) signals.push(options.signal)
  const signal = AbortSignal.any(signals)
  const headers = new Headers(options.headers)
  if (options.body) headers.set('Content-Type', 'application/json')
  const login = path === '/session' || path === '/accounts'
  if (options.method && options.method !== 'GET' && !login && path !== '/session/activity') {
    headers.set('Idempotency-Key', crypto.randomUUID())
  }
  try {
    const response = await fetch('/api/v1' + path, {
      ...options, headers, signal, credentials: 'same-origin', cache: 'no-store', redirect: 'error',
    })
    signal.throwIfAborted()
    if (path === '/accounts' && response.status === 409) {
      const problem = await response.json().catch(() => null)
      signal.throwIfAborted()
      if (problem?.code === 'key_conflict') throw new LoginTaken()
    }
    if (response.status === 401 && path === '/session' && !options.method) rememberBinding(before, '')
    if (response.status === 204 && path === '/session' && options.method === 'DELETE') rememberBinding(before, '')
    if (response.status === 401 && !login) {
      // Продолжение требует обе cookie. Остальные личные запросы требуют только вход.
      if (path.endsWith('/resume') && options.method === 'POST') {
        const problem = await response.json().catch(() => null)
        signal.throwIfAborted()
        if (problem?.code === 'session_required') throw new GameSessionRequired()
      }
      if (rememberBinding(before, '')) window.dispatchEvent(new Event('account-expired'))
    }
    if (response.status === 204 && options.method === 'DELETE') return undefined as T
    if (response.status !== 200) throw new AccountError(response.status)
    const result = await read(response)
    signal.throwIfAborted()
    if (!result || typeof result !== 'object') throw new AccountError(0)
    return result
  } catch (error) {
    throw error instanceof AccountError ? error : new AccountError(0)
  }
}

export async function readSession(path = '/session', options?: RequestInit) {
  const before = accountBinding()
  const data = await accountRequest<Session>(path, options)
  if (![data.accountId, data.displayName, data.offlineBinding].every(isText) ||
      !['user', 'manager', 'supervisor'].includes(data.role) ||
      !Number.isFinite(deadline(data))) throw new AccountError(0)
  if (data.tripId !== undefined) segment(data.tripId)
  if (!rememberBinding(before, data.offlineBinding)) throw new AccountError(0)
  return data
}
