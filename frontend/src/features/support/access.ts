import { isText } from '@/api/adventure'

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
export function connect(staff: boolean, ready: (access: Access) => void, failed: () => void) {
  const controller = new AbortController()
  const { signal } = controller
  let socket: WebSocket | undefined
  let binding: Identity | undefined
  let heartbeat: number
  let expiry: number

  function dispose() {
    controller.abort()
    window.clearTimeout(heartbeat)
    window.clearTimeout(expiry)
    socket?.close()
  }

  function deny() {
    if (signal.aborted) return
    dispose()
    failed()
  }

  async function request(path: string, command?: object): Promise<unknown> {
    signal.throwIfAborted()
    const timeout = AbortSignal.any([signal, AbortSignal.timeout(8000)])
    const response = await fetch('/api/v1' + path, {
      credentials: 'same-origin', cache: 'no-store', redirect: 'error', signal: timeout,
      method: command || path === '/session/activity' ? 'POST' : 'GET',
      headers: command && { 'Content-Type': 'application/json', 'Idempotency-Key': crypto.randomUUID() },
      body: JSON.stringify(command),
    })
    timeout.throwIfAborted()
    if (response.status === 401 || response.status === 403) deny()
    if (response.status === 409) throw new Conflict()
    if (command && response.status === 422) {
      const error = await response.json().catch(() => null)
      timeout.throwIfAborted()
      throw new InvalidCommand(error?.fields)
    }
    if (response.status !== 200) throw new Error()
    const data: unknown = await response.json()
    timeout.throwIfAborted()
    return data
  }

  async function verify(previous?: Session) {
    const data = await request(previous ? '/session/activity' : '/session') as Session
    const ttl = Math.min(Date.parse(data?.expiresAt), Date.parse(data?.idleExpiresAt)) - Date.now()
    if (!(ttl > 0) || !isText(data.accountId) || !isText(data.offlineBinding) ||
        !Array.isArray(data.permissions) || !data.permissions.every(isText) ||
        (binding && !matches(binding, data)) ||
        (staff ? !(data.role === 'supervisor' || (data.role === 'manager' && data.permissions.includes('view')))
          : data.role !== 'user')) throw new Error()
    if (previous && (previous.role !== data.role || !matches(previous, data) ||
      previous.permissions.length !== data.permissions.length ||
      !previous.permissions.every(key => data.permissions.includes(key)))) throw new Error()
    signal.throwIfAborted()
    window.clearTimeout(expiry)
    expiry = window.setTimeout(deny, ttl)
    return data
  }

  async function start() {
    try {
      const session = await verify()
      const activity = async () => {
        try {
          if (document.hidden || !navigator.onLine) throw new Error()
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
      url.protocol = location.protocol === 'https:' ? 'wss:' : 'ws:'
      socket = new WebSocket(url)
      socket.onclose = socket.onerror = deny
      heartbeat = window.setTimeout(deny, 10000)
      socket.onmessage = event => {
        if (signal.aborted) return
        try {
          const frame = JSON.parse(event.data)
          if (frame.type !== 'active' || !isText(frame.accountId) || !isText(frame.offlineBinding) ||
              (binding && !matches(binding, frame))) return deny()
          window.clearTimeout(heartbeat)
          heartbeat = window.setTimeout(deny, 10000)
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
