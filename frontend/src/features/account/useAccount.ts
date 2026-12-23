import { useCallback, useEffect, useEffectEvent, useRef, useState, useSyncExternalStore } from 'react'
import type { createAdventureClient } from '@/api/client'
import { AccountError, accountRequest, clearRequests, deadline, GameSessionRequired, readSession, sameSession, segment, type Session } from './client'

export type Game = ReturnType<typeof createAdventureClient>

function invalidateAccess() {
  window.dispatchEvent(new Event('account-expired'))
}

function route() {
  const path = location.hash.slice(1)
  return /^\/(account|profile|travellers|trips(\/(current|past)(\/[^/]+)?)?)$/.test(path) ? path : ''
}

export function useAccount(game: Game, search: boolean, leaveCopy?: () => void) {
  const [path, setPath] = useState(route)
  const [session, setSession] = useState<Session>()
  const gameWarning = useSyncExternalStore(game.subscribe, () => game.getSnapshot().warning)
  const [checking, setChecking] = useState(true)
  const [sending, setSending] = useState(false)
  const busy = checking || sending
  const [error, setError] = useState('')
  const [logoutState, setLogoutState] = useState<'idle' | 'pending' | 'failed'>('idle')
  const channel = useRef<BroadcastChannel | null>(null)
  const owner = useRef<Session | undefined>(undefined)
  const operation = useRef(0)
  const verification = useRef<Promise<void> | undefined>(undefined)

  const acceptSession = useCallback((next: Session, atRequest?: Session) => {
    const current = owner.current
    // Ответ на фоновое чтение может прийти после подтвержденного продления той же сессии.
    if (atRequest && current && current !== atRequest && sameSession(current, next) &&
        Date.parse(current.idleExpiresAt) > Date.parse(next.idleExpiresAt)) {
      next = { ...next, idleExpiresAt: current.idleExpiresAt }
    }
    // Проверяем оба срока только после учета уже подтвержденной активности.
    if (deadline(next) <= Date.now()) throw new AccountError(401)
    owner.current = next
    setSession(next)
  }, [])

  const navigate = useCallback((next: string) => {
    const url = location.pathname + location.search + (next ? '#' + next : '')
    if (next && !route()) history.pushState(null, '', url)
    else history.replaceState(null, '', url)
    setPath(next)
  }, [])

  const forget = useCallback(() => {
    operation.current++
    verification.current = undefined
    clearRequests()
    owner.current = undefined
    setSession(undefined)
    setSending(false)
    setChecking(false)
    game.forget()
  }, [game])

  const expire = useCallback(() => {
    if (!owner.current) return
    forget()
    setError('Срок входа истек. Войдите снова.')
    if (!route()) navigate('/account')
    if (search) void game.load()
  }, [forget, game, navigate, search])

  const restore = useCallback(() => {
    // Фоновое чтение не отменяет команду. Смену владельца обрабатывает forget.
    if (verification.current) return verification.current
    const id = operation.current
    const atRequest = owner.current
    setChecking(true)
    if (!owner.current) setError('')
    const check = readSession().then(next => {
      if (id !== operation.current) return
      const previous = owner.current
      if (previous && !sameSession(previous, next)) {
        forget()
        invalidateAccess()
        if (search) void game.load()
      }
      acceptSession(next, atRequest)
    }).catch(e => {
      if (id !== operation.current) return
      if (e instanceof AccountError && e.status === 401) {
        if (owner.current) invalidateAccess()
      } else {
        // Ошибка сети закрывает личный раздел, но не отзывает действующую офлайн-копию.
        if (owner.current) expire()
        setError((e as Error).message)
      }
    }).finally(() => {
      if (verification.current === check) {
        verification.current = undefined
        setChecking(false)
      }
    })
    verification.current = check
    return check
  }, [acceptSession, expire, forget, game, search])

  const resumeLogout = useEffectEvent(() => {
    if (logoutState === 'idle') return false
    // pagehide прервал запрос выхода. До подтверждения не восстанавливаем прежний вход.
    setLogoutState('failed')
    return true
  })

  useEffect(() => {
    const sync = () => setPath(route())
    const changed = () => {
      forget()
      setLogoutState('idle')
      void restore()
      if (search) void game.load()
    }
    const show = (event: PageTransitionEvent) => { if (event.persisted && !resumeLogout()) changed() }
    const bus = typeof BroadcastChannel === 'function' ? new BroadcastChannel('tutu:account') : null
    channel.current = bus
    if (bus) bus.onmessage = changed
    window.addEventListener('pageshow', show)
    window.addEventListener('pagehide', forget)
    window.addEventListener('hashchange', sync)
    window.addEventListener('account-expired', expire)
    let active = true
    queueMicrotask(() => { if (active) void restore() })
    return () => {
      active = false
      clearRequests()
      bus?.close()
      window.removeEventListener('pageshow', show)
      window.removeEventListener('pagehide', forget)
      window.removeEventListener('hashchange', sync)
      window.removeEventListener('account-expired', expire)
    }
  }, [expire, forget, game, restore, search])

  useEffect(() => {
    if (!session) return
    const timer = window.setTimeout(() => {
      if (owner.current && deadline(owner.current) <= Date.now()) invalidateAccess()
    }, deadline(session) - Date.now())
    return () => window.clearTimeout(timer)
  }, [session])

  useEffect(() => {
    let pending = false
    function activity(event: Event) {
      if (!owner.current || document.hidden) return
      if (deadline(owner.current) <= Date.now()) {
        event.preventDefault()
        event.stopPropagation()
        invalidateAccess()
        return
      }
      if (pending || !navigator.onLine || (event instanceof KeyboardEvent && event.repeat)) return
      const activeSession = owner.current
      pending = true
      void readSession('/session/activity', { method: 'POST' }).then(next => {
        if (!sameSession(owner.current, activeSession)) return
        if (!sameSession(next, activeSession)) {
          invalidateAccess()
          return
        }
        acceptSession(next, activeSession)
      }).catch(e => {
        // При потере сети остается в силе только ранее подтвержденный срок.
        if (sameSession(owner.current, activeSession) && e.status === 401) invalidateAccess()
      }).finally(() => { pending = false })
    }
    function visible() {
      if (!document.hidden && owner.current) {
        if (deadline(owner.current) <= Date.now()) invalidateAccess()
        else void restore()
      }
    }
    document.addEventListener('visibilitychange', visible)
    document.addEventListener('click', activity, true)
    document.addEventListener('keydown', activity, true)
    return () => {
      document.removeEventListener('visibilitychange', visible)
      document.removeEventListener('click', activity, true)
      document.removeEventListener('keydown', activity, true)
    }
  }, [acceptSession, restore])

  async function perform(action: (id: number) => Promise<void>) {
    if (busy) return
    const id = ++operation.current
    setError('')
    setSending(true)
    try {
      await action(id)
    } catch (e) {
      if (id !== operation.current) return
      if (e instanceof GameSessionRequired || (e instanceof AccountError && e.status === 409)) {
        await restore()
        if (id !== operation.current) return
        if (e instanceof GameSessionRequired) game.forget()
        if (search || e instanceof GameSessionRequired) await game.load()
        if (session && game.getSnapshot().warning) return
      }
      if (id === operation.current) setError((e as Error).message)
    } finally {
      if (id === operation.current) setSending(false)
    }
  }

  function login(register: boolean, login: string, password: string) {
    return perform(async id => {
      const version = game.version()
      if (search && !version) {
        await game.load()
        throw new Error('Проверьте состояние игры и повторите вход.')
      }
      const choice = search && version?.stage === 'revealed' ? version : undefined
      const next = await readSession(register ? '/accounts' : '/session', {
        method: 'POST',
        headers: choice ? { 'X-Adventure-Generation': choice.generation } : {},
        body: JSON.stringify({ login, password, guestRevision: choice?.revision }),
      })
      if (id !== operation.current) return
      acceptSession(next)
      // Поздний 401 от гостевого оформления не должен закрыть новый вход.
      clearRequests()
      channel.current?.postMessage('changed')
      if (choice) await game.load()
    })
  }

  async function logout() {
    forget()
    invalidateAccess()
    const id = operation.current
    setLogoutState('pending')
    setError('')
    try {
      await accountRequest('/session', { method: 'DELETE' })
    } catch (e) {
      if (id !== operation.current) return
      if (!(e instanceof AccountError && e.status === 401)) {
        setLogoutState('failed')
        return
      }
    }
    if (id !== operation.current) return
    setLogoutState('idle')
    channel.current?.postMessage('changed')
    navigate('')
  }

  function resume(tripId: string) {
    if (!session) return
    return perform(async id => {
      // При запуске без сети экран игры еще не запрашивал ее версию.
      if (!search || (leaveCopy && !game.version())) await game.load()
      if (id !== operation.current) return
      const version = game.version()
      if (!version) throw new Error('Обновите данные игры и повторите выбор.')
      await accountRequest('/trips/' + segment(tripId) + '/resume', {
        method: 'POST', headers: { 'X-Adventure-Generation': version.generation },
        body: JSON.stringify({ revision: version.revision, expectedAccountId: session.accountId }),
      })
      // Ответ команды может прийти раньше проверки при возвращении во вкладку.
      if (verification.current) await verification.current
      if (id !== operation.current) return
      if (!search) location.assign('?search')
      else {
        game.forget()
        // При выходе из копии первый GET выполнит сам экран игры.
        if (leaveCopy) leaveCopy()
        else await game.load()
        if (id === operation.current) navigate('')
      }
    })
  }

  const gameRecovery = gameWarning ? {
    warning: gameWarning,
    reload: () => perform(async () => { await game.load() }),
  } : undefined
  return { session, busy, path, navigate, error, restore, login, logout, logoutState, resume, gameRecovery }
}
