import { accountBinding, rememberBinding, watchBinding } from '@/api/accountBinding'
import { useEffect, useState, type ReactNode } from 'react'
import { isText } from '@/api/adventure'
import { clearCopy, marker } from '@/features/offline/storage'
import { isPermissions, type Permission } from './staffApi'

export type StaffSession = {
  accountId: string
  offlineBinding: string
  displayName: string
  role: 'manager' | 'supervisor'
  permissions: Permission[]
  expiresAt: string
  idleExpiresAt: string
}

export type StaffContext = {
  session: StaffSession
  signal: AbortSignal
  activity: () => Promise<void>
  deny: () => void
}

type Access = StaffContext | 'checking' | 'closed'
type Binding = Pick<StaffSession, 'accountId' | 'offlineBinding'>

function matches(a: Binding, b: Binding) {
  return a.accountId === b.accountId && a.offlineBinding === b.offlineBinding
}

function sessionTime(value: unknown) {
  if (!isText(value) || !/^\d{4}-\d\d-\d\dT\d\d:\d\d:\d\d(?:\.\d+)?(?:Z|[+-]\d\d:\d\d)$/.test(value)) {
    throw new Error()
  }
  return Date.parse(value)
}

function channelUrl() {
  const url = new URL('/api/v1/staff/access-events', location.origin)
  const local = ['localhost', '127.0.0.1', '[::1]'].includes(url.hostname)
  url.protocol = local && url.protocol === 'http:' ? 'ws:' : 'wss:'
  return url.href
}

// Один канал и один сигнал отмены на весь срок жизни служебного экрана.
function connect(controller: AbortController, publish: (state: Access) => void, mismatch: () => void) {
  const { signal } = controller
  function deny() {
    if (signal.aborted) return
    controller.abort()
    publish('closed')
  }

  let socket: WebSocket
  try {
    socket = new WebSocket(channelUrl())
  } catch {
    deny()
    return
  }

  let binding: Binding | undefined
  let heartbeatUntil = Date.now() + 10_000
  let expires = Infinity
  let timer: number
  function checkDeadline() {
    const remaining = Math.min(heartbeatUntil, expires) - Date.now()
    if (signal.aborted || remaining <= 0 || document.hidden || !navigator.onLine) {
      deny()
      return false
    }
    window.clearTimeout(timer)
    timer = window.setTimeout(deny, remaining)
    return true
  }
  signal.addEventListener('abort', () => {
    window.clearTimeout(timer)
    socket.close()
  }, { once: true })

  async function readSession(previous?: StaffSession): Promise<StaffSession> {
    if (!checkDeadline()) throw new Error()
    const timeout = window.setTimeout(deny, 8000)
    try {
      const before = accountBinding()
      const response = await fetch(previous ? '/api/v1/session/activity' : '/api/v1/session', {
        method: previous ? 'POST' : 'GET', credentials: 'same-origin', cache: 'no-store', redirect: 'error', signal,
      })
      signal.throwIfAborted()
      if (response.status === 401) rememberBinding(before, '')
      if (response.status !== 200) throw new Error()
      const next: StaffSession = await response.json()
      if (!checkDeadline() || !isText(next?.displayName) || !isPermissions(next.permissions) ||
          !['manager', 'supervisor'].includes(next.role)) throw new Error()
      if (!rememberBinding(before, next.offlineBinding)) throw new Error()
      if (!binding || !matches(binding, next)) {
        mismatch()
        throw new Error()
      }
      if (previous && (next.role !== previous.role || next.permissions.length !== previous.permissions.length ||
          next.permissions.some(right => !previous.permissions.includes(right)))) throw new Error()
      expires = Math.min(sessionTime(next.expiresAt), sessionTime(next.idleExpiresAt))
      if (!Number.isFinite(expires) || !checkDeadline()) throw new Error()
      // Служебная сессия не может владеть копией пассажира. Удаляем ее только после сверки канала и сессии.
      if (!previous && localStorage.getItem(marker) !== null) await clearCopy()
      return next
    } catch {
      deny()
      throw new Error('Не удалось подтвердить доступ.')
    } finally {
      window.clearTimeout(timeout)
    }
  }

  socket.onclose = socket.onerror = deny
  socket.onmessage = event => {
    if (!checkDeadline()) return
    try {
      const frame = JSON.parse(event.data)
      if (frame?.type !== 'active' || !isText(frame.accountId) || !isText(frame.offlineBinding) ||
          Object.keys(frame).length !== 3) return deny()
      heartbeatUntil = Date.now() + 10_000
      checkDeadline()
      if (binding) {
        if (!matches(binding, frame)) mismatch()
        return
      }
      binding = frame
      void readSession().then(session => {
        if (!checkDeadline()) return
        publish({ session, signal, deny, activity: async () => { await readSession(session) } })
      }, deny)
    } catch {
      deny()
    }
  }
  checkDeadline()
}

export function StaffAccess({ children }: { children: (access: StaffContext) => ReactNode }) {
  const [access, setAccess] = useState<Access>('checking')
  const [attempt, setAttempt] = useState(0)

  useEffect(() => {
    let channel: AbortController | undefined
    let currentBinding: string | undefined
    function pause() {
      channel?.abort()
      setAccess('closed')
    }
    function start(retry: boolean) {
      if (document.hidden || !navigator.onLine) return pause()
      channel?.abort()
      channel = new AbortController()
      setAccess('checking')
      currentBinding = undefined
      connect(channel, value => {
        if (typeof value !== 'string') currentBinding = value.session.offlineBinding
        setAccess(value)
      }, () => retry ? start(false) : pause())
    }
    function resume() { start(true) }
    function restore(event: PageTransitionEvent) {
      if (event.persisted) resume()
    }
    const unwatch = watchBinding(value => {
      if (!value || (currentBinding && currentBinding !== value)) pause()
    })
    resume()
    document.addEventListener('visibilitychange', resume)
    window.addEventListener('offline', pause)
    window.addEventListener('online', resume)
    window.addEventListener('pagehide', pause)
    window.addEventListener('pageshow', restore)
    return () => {
      unwatch()
      channel?.abort()
      document.removeEventListener('visibilitychange', resume)
      window.removeEventListener('offline', pause)
      window.removeEventListener('online', resume)
      window.removeEventListener('pagehide', pause)
      window.removeEventListener('pageshow', restore)
    }
  }, [attempt])

  if (access === 'checking') return <p className="staff-panel" role="status">Проверяем служебный доступ…</p>
  if (access === 'closed') return (
    <section className="staff-panel">
      <p role="alert">Служебный доступ закрыт. Проверьте соединение и вход в учетную запись сотрудника.</p>
      <button type="button" className="staff-button" onClick={() => setAttempt(n => n + 1)}>Проверить доступ</button>
    </section>
  )
  return children(access)
}
