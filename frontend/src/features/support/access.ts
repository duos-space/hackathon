import { accountBinding, rememberBinding } from '@/api/accountBinding'
import { isText } from '@/api/adventure'
import { clearCopy, copyRevision, ownerKey } from '@/features/offline/storage'

type Identity = { accountId: string; offlineBinding: string }
type Session = Identity & {
  role: 'manager' | 'supervisor' | 'user'
  permissions: string[]
  expiresAt: string
  idleExpiresAt: string
}

export type Access = {
  signal: AbortSignal
  session: Session
  activity: () => Promise<void>
  request: (path: string, command?: object) => Promise<unknown>
}

export class Conflict extends Error {}

export class InvalidCommand extends Error {
  readonly fields: Record<string, string>

  constructor(fields: unknown) {
    super('Проверьте данные действия.')
    this.fields = fields && typeof fields === 'object' && !Array.isArray(fields) &&
      Object.keys(fields).length && Object.values(fields).every(isText)
      ? fields as Record<string, string> : { action: this.message }
  }
}

export function pathId(value: string) {
  if (!isText(value) || value === '.' || value === '..') throw new Error()
  return encodeURIComponent(value)
}

function matches(left: Identity, right: Identity) {
  return left.accountId === right.accountId && left.offlineBinding === right.offlineBinding
}

// Один экземпляр на видимую вкладку и подтвержденную сессию.
export function connect(staff: boolean, ready: (access: Access) => void, failed: () => void,
  mismatch: () => void, notify: () => void, last?: Identity) {
  let owner = last
  // Запоздалый ответ старого окна не должен удалить новую привязку.
  async function invalidate(revision: string | null) {
    notify()
    const current = copyRevision()
    if (!current || (owner ? !current.startsWith(ownerKey(owner)) : current !== revision)) return
    await clearCopy().catch(() => {
      if (copyRevision() === current) throw new Error()
    })
  }

  const controller = new AbortController()
  const { signal } = controller
  let socket: WebSocket | undefined
  let binding: Identity | undefined
  let heartbeatUntil = staff ? Date.now() + 10_000 : Infinity
  let expires = Infinity
  let timer: number

  function dispose() {
    controller.abort()
    window.clearTimeout(timer)
    socket?.close()
  }

  function deny() {
    if (signal.aborted) return
    dispose()
    failed()
  }

  function recheck() {
    if (signal.aborted) return
    dispose()
    mismatch()
  }

  function checkDeadline(reschedule = false) {
    const remaining = Math.min(heartbeatUntil, expires) - Date.now()
    if (signal.aborted || remaining <= 0 || document.hidden || !navigator.onLine) {
      deny()
      return false
    }
    if (reschedule) {
      window.clearTimeout(timer)
      timer = window.setTimeout(deny, remaining)
    }
    return true
  }

  async function request(path: string, command?: object): Promise<unknown> {
    if (!checkDeadline()) throw new Error()
    const revision = copyRevision()
    const before = accountBinding()
    if (command && (!binding || !owner || !matches(binding, owner) ||
        (before !== null && before !== binding.offlineBinding))) {
      deny()
      throw new Error()
    }
    const timeout = AbortSignal.any([signal, AbortSignal.timeout(8000)])
    const response = await fetch('/api/v1' + path, {
      credentials: 'same-origin', cache: 'no-store', redirect: 'error', signal: timeout,
      method: command || path === '/session/activity' ? 'POST' : 'GET',
      headers: command && { 'Content-Type': 'application/json', 'Idempotency-Key': crypto.randomUUID(),
        'X-Expected-Session-Binding': binding!.offlineBinding },
      body: JSON.stringify(command),
    })
    if (!checkDeadline()) throw new Error()
    timeout.throwIfAborted()
    if (response.status === 401) {
      deny()
      if (rememberBinding(before, '')) await invalidate(revision)
    }
    if (response.status === 403) deny()
    if (response.status === 409) {
      if (command && (await response.json().catch(() => null))?.code === 'revision_conflict') deny()
      throw new Conflict()
    }
    if (command && response.status === 422) {
      const error = await response.json().catch(() => null)
      if (!checkDeadline()) throw new Error()
      timeout.throwIfAborted()
      throw new InvalidCommand(error?.fields)
    }
    if (response.status !== 200) throw new Error()
    const data: unknown = await response.json()
    if (!checkDeadline()) throw new Error()
    timeout.throwIfAborted()
    return data
  }

  async function verify(previous?: Session) {
    const revision = copyRevision()
    const before = accountBinding()
    const data = await request(previous ? '/session/activity' : '/session') as Session
    expires = Math.min(Date.parse(data?.expiresAt), Date.parse(data?.idleExpiresAt))
    if (!Number.isFinite(expires) || !checkDeadline(true) || !isText(data.accountId) || !isText(data.offlineBinding) ||
        !Array.isArray(data.permissions) || !data.permissions.every(isText) ||
        !['user', 'supervisor', 'manager'].includes(data.role)) throw new Error()
    if (!rememberBinding(before, data.offlineBinding)) throw new Error()
    if (binding && !matches(binding, data)) {
      if (previous) notify()
      recheck()
      throw new Error()
    }
    const changed = owner && !matches(owner, data)
    const stale = revision && (data.role !== 'user' || !revision.startsWith(ownerKey(data)))
    if (changed || stale) {
      await invalidate(revision)
      if (!checkDeadline() || previous) throw new Error()
    }
    if (staff ? !(data.role === 'supervisor' || (data.role === 'manager' && data.permissions.includes('view')))
      : data.role !== 'user') throw new Error()
    owner = data
    if (previous && (previous.role !== data.role ||
      previous.permissions.length !== data.permissions.length ||
      !previous.permissions.every(key => data.permissions.includes(key)))) throw new Error()
    return data
  }

  async function start() {
    try {
      const session = await verify()
      const activity = async () => {
        try {
          await verify(session)
          signal.throwIfAborted()
        } catch (error) {
          deny()
          throw error
        }
      }
      if (!signal.aborted) ready({ session, activity, signal, request })
    } catch { deny() }
  }

  if (!staff) void start()
  else {
    try {
      const url = new URL('/api/v1/staff/access-events', location.href)
      if (!window.isSecureContext && !['localhost', '127.0.0.1', '[::1]'].includes(url.hostname)) throw new Error()
      url.protocol = location.protocol === 'https:' ? 'wss:' : 'ws:'
      socket = new WebSocket(url)
      socket.onclose = socket.onerror = deny
      if (!checkDeadline(true)) return dispose
      socket.onmessage = event => {
        if (!checkDeadline()) return
        try {
          const frame = JSON.parse(event.data)
          if (frame.type !== 'active' || !isText(frame.accountId) || !isText(frame.offlineBinding)) return deny()
          if (binding && !matches(binding, frame)) return recheck()
          heartbeatUntil = Date.now() + 10_000
          if (!checkDeadline(true)) return
          if (!binding) {
            binding = frame
            void start()
          }
        } catch { deny() }
      }
    } catch { deny() }
  }
  return dispose
}
