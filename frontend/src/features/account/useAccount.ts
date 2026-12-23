import { useCallback, useEffect, useRef, useState } from 'react'
import type { createAdventureClient } from '@/api/client'
import { AccountError, accountRequest, clearRequests, deadline, readSession, segment, type Session } from './client'

export type Game = ReturnType<typeof createAdventureClient>

function route() {
  const path = location.hash.slice(1)
  return /^\/(account|profile|travellers|trips(\/(current|past)(\/[^/]+)?)?)$/.test(path) ? path : ''
}

export function useAccount(game: Game, search: boolean) {
  const [path, setPath] = useState(route)
  const [session, setSession] = useState<Session>()
  const [busy, setBusy] = useState(true)
  const [error, setError] = useState('')
  const [logoutFailed, setLogoutFailed] = useState(false)
  const channel = useRef<BroadcastChannel | null>(null)
  const owner = useRef<Session | undefined>(undefined)
  const operation = useRef(0)

  const navigate = useCallback((next: string) => {
    const url = location.pathname + location.search + (next ? '#' + next : '')
    if (next && !route()) history.pushState(null, '', url)
    else history.replaceState(null, '', url)
    setPath(next)
  }, [])

  const forget = useCallback(() => {
    operation.current++
    clearRequests()
    owner.current = undefined
    setSession(undefined)
    setBusy(false)
    game.forget()
  }, [game])

  const expire = useCallback(() => {
    if (!owner.current) return
    forget()
    setError('Срок входа истек. Войдите снова.')
    if (!route()) navigate('/account')
    if (search) void game.load()
  }, [forget, game, navigate, search])

  const restore = useCallback(async () => {
    const id = ++operation.current
    setBusy(true)
    setError('')
    try {
      const next = await readSession()
      if (id !== operation.current) return
      const previous = owner.current
      if (previous && (previous.accountId !== next.accountId || previous.offlineBinding !== next.offlineBinding)) {
        forget()
        if (search) void game.load()
      }
      owner.current = next
      setSession(next)
    } catch (e) {
      if (id !== operation.current) return
      if (owner.current) expire()
      if (!(e instanceof AccountError && e.status === 401)) setError((e as Error).message)
    } finally {
      if (id === operation.current) setBusy(false)
    }
  }, [expire, forget, game, search])

  useEffect(() => {
    const sync = () => setPath(route())
    const changed = () => {
      forget()
      setLogoutFailed(false)
      void restore()
      if (search) void game.load()
    }
    const show = (event: PageTransitionEvent) => { if (event.persisted) changed() }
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
      if (owner.current && deadline(owner.current) <= Date.now()) expire()
    }, deadline(session) - Date.now())
    return () => window.clearTimeout(timer)
  }, [session, expire])

  useEffect(() => {
    let pending = false
    function activity(event: Event) {
      if (!owner.current || document.hidden) return
      if (deadline(owner.current) <= Date.now()) {
        event.preventDefault()
        event.stopPropagation()
        expire()
        return
      }
      if (pending || !navigator.onLine || (event instanceof KeyboardEvent && event.repeat)) return
      const id = operation.current
      pending = true
      void readSession('/session/activity', { method: 'POST' }).then(next => {
        if (id !== operation.current) return
        if (next.accountId !== owner.current?.accountId || next.offlineBinding !== owner.current.offlineBinding) {
          expire()
          return
        }
        owner.current = next
        setSession(next)
      }).catch(e => {
        // При потере сети остается в силе только ранее подтвержденный срок.
        if (id === operation.current && e.status === 401) expire()
      }).finally(() => { pending = false })
    }
    function visible() {
      if (!document.hidden && owner.current) {
        if (deadline(owner.current) <= Date.now()) expire()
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
  }, [expire, restore])

  async function perform(action: (id: number) => Promise<void>) {
    if (busy) return
    const id = ++operation.current
    setError('')
    setBusy(true)
    try {
      await action(id)
    } catch (e) {
      if (id !== operation.current) return
      if (e instanceof AccountError && e.status === 409) {
        await Promise.all([search ? game.load() : undefined, restore()])
      }
      setError((e as Error).message)
    } finally {
      if (id === operation.current) setBusy(false)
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
      owner.current = next
      setSession(next)
      channel.current?.postMessage('changed')
      if (choice) await game.load()
    })
  }

  async function logout() {
    forget()
    const id = operation.current
    setBusy(true)
    setError('')
    try {
      await accountRequest('/session', { method: 'DELETE' })
    } catch (e) {
      if (id !== operation.current) return
      if (!(e instanceof AccountError && e.status === 401)) {
        setLogoutFailed(true)
        setBusy(false)
        return
      }
    }
    if (id !== operation.current) return
    setLogoutFailed(false)
    setBusy(false)
    channel.current?.postMessage('changed')
    navigate('')
    if (search) void game.load()
  }

  function resume(tripId: string) {
    if (!session) return
    return perform(async id => {
      if (!search) await game.load()
      if (id !== operation.current) return
      const version = game.version()
      if (!version) throw new Error('Обновите данные игры и повторите выбор.')
      await accountRequest('/trips/' + segment(tripId) + '/resume', {
        method: 'POST', headers: { 'X-Adventure-Generation': version.generation },
        body: JSON.stringify({ revision: version.revision, expectedAccountId: session.accountId }),
      })
      if (id !== operation.current) return
      if (!search) location.assign('?search')
      else {
        game.forget()
        await game.load()
        if (id === operation.current) navigate('')
      }
    })
  }

  return { session, busy, path, navigate, error, restore, login, logout, logoutFailed, resume }
}
