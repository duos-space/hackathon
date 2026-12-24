import { watchBinding } from '@/api/accountBinding'
import { useEffect, useEffectEvent, useLayoutEffect, useRef, useState } from 'react'
import { flushSync } from 'react-dom'
import { ArrowRight, BedDouble, RefreshCw } from 'lucide-react'
import {
  agree, changeOrder, CheckoutError, download, pay, readCheckout,
  type CheckoutView, type Selection,
} from '@/api/checkout'
import type { CheckoutTrip, Journey } from '@/api/adventure'
import type { Errors } from '@/api/search'
import { atDeadline } from '@/api/session'
import { RestartDialog } from '@/components/RestartDialog'
import { accountSignal, deadline, sameSession, type Session } from '@/features/account/client'
import { RoutePreview } from '@/features/envelopes/RoutePreview'
import type { LostAccess } from '@/features/offline/sync'
import { Button } from '@/components/ui/button'
import { Passengers, type PassengerChoice } from './Passengers'
import type { CheckoutDraft } from './checkoutDraft'
import { Services } from './Services'
import { Summary } from './Summary'
import { cancellationUnavailable, canPay, date, paymentUrl, price, resumePaymentUrl } from './rules'
import './checkout.css'

type Props = {
  page: Extract<Journey, { stage: 'revealed' }>
  session?: Session
  checkoutDraft: CheckoutDraft
  generation: string
  envelopeNumber?: number
  blocked: boolean
  onStart: (trip: CheckoutTrip) => void
  onRestart: () => Promise<Errors | undefined>
  onBack?: () => void
  onReload: () => void
}

type Operation = (signal: AbortSignal) => Promise<CheckoutView | void>

function matchesAccess(view: CheckoutView | undefined, lost: LostAccess) {
  if (!view?.owner) return false
  const { owner } = view
  const tripId = 'gameOnly' in view ? owner.tripId : view.order?.tripId ?? view.bound?.tripId ?? owner.tripId
  return owner.accountId === lost.accountId && owner.offlineBinding === lost.offlineBinding &&
    (!lost.tripId || lost.tripId === tripId)
}

export function CheckoutScreen({ page, session, checkoutDraft, generation, envelopeNumber, blocked, onStart: startTrip, onBack, onRestart, onReload }: Props) {
  const selection: Selection = { generation, revision: page.revision, destination: page.route.destination }
  const [opening, setOpening] = useState(envelopeNumber)
  const [view, setView] = useState<CheckoutView>()
  const state = view && 'route' in view ? view : undefined
  const [busy, setBusy] = useState(false)
  const [stale, setStale] = useState(false)
  const [draft, setDraft] = useState<PassengerChoice[]>()
  const editing = !!draft
  const [suspended, setSuspended] = useState(false)
  const [message, setMessage] = useState('')
  const [snapshot, setSnapshot] = useState(0)
  const summary = useRef<HTMLDivElement>(null)
  const active = useRef<AbortController | null>(null)
  const lostDuringRequest = useRef<LostAccess[]>([])
  const notice = useRef<HTMLDivElement>(null)
  const order = state?.order
  const currentSession = useRef(session)
  // Проверка заказа может завершиться после продления входа в открытом профиле.
  useLayoutEffect(() => { currentSession.current = session }, [session])
  useLayoutEffect(() => {
    if (draft && state && !stale && !blocked) {
      return checkoutDraft.track({ generation, revision: page.revision, destination: page.route.destination }, state, draft)
    }
  }, [checkoutDraft, draft, state, stale, blocked, generation, page.revision, page.route.destination])

  function closeAccess() {
    active.current?.abort()
    active.current = null
    lostDuringRequest.current = []
    setBusy(false)
    setView(undefined)
    checkoutDraft.clear()
    setDraft(undefined)
    setOpening(undefined)
    setSuspended(true)
    setStale(true)
    setMessage('Доступ к поездке закрыт. Проверьте вход и обновите данные.')
  }

  const accessLost = useEffectEvent((event: Event) => {
    const lost = (event as CustomEvent<LostAccess>).detail
    if (!lost || matchesAccess(view, lost)) {
      if (view?.owner || active.current) closeAccess()
    } else if (active.current) {
      // При первом чтении и смене заказа привязка станет известна только из ответа.
      lostDuringRequest.current.push(lost)
    }
  })

  function replace(next: CheckoutView) {
    setView(next)
    setDraft(checkoutDraft.take(selection, next))
    setSuspended(false)
    setStale(false)
    setSnapshot(n => n + 1)
  }

  async function run(operation: Operation) {
    if (active.current || blocked || !navigator.onLine) return
    const controller = new AbortController()
    const signal = AbortSignal.any([controller.signal, accountSignal()])
    active.current = controller
    lostDuringRequest.current = []
    setBusy(true)
    setMessage('')
    try {
      const next = await operation(signal)
      if (!next || signal.aborted) return
      if (lostDuringRequest.current.some(lost => matchesAccess(next, lost))) return closeAccess()
      if (next.owner && currentSession.current && !sameSession(currentSession.current, next.owner)) {
        throw new CheckoutError(409, 'Сессия изменилась.')
      }
      if (next.owner && deadline(next.owner, currentSession.current) <= Date.now()) throw new CheckoutError(401, 'Время входа истекло.')
      // После resume клиент игры должен прочитать новую ревизию до следующей команды.
      if ('bound' in next && next.bound && next.bound.adventure.revision !== selection.revision) {
        onReload()
        return
      }
      replace(next)
    } catch (error) {
      if (signal.aborted) return
      checkoutDraft.clear()
      if (error instanceof CheckoutError && error.status === 422) {
        setMessage(error.message)
      } else if (error instanceof CheckoutError && [401, 403].includes(error.status)) {
        setView(undefined)
        setDraft(undefined)
        setStale(error.status === 401)
        setMessage('Доступ к поездке закрыт. Проверьте вход и обновите данные.')
      } else if (error instanceof CheckoutError && error.status === 409) {
        setView(undefined)
        setDraft(undefined)
        setMessage(error.message + ' Проверьте актуальные условия.')
        setStale(true)
      } else {
        setStale(true)
        setMessage('Не удалось подтвердить результат. Обновите заказ, чтобы проверить его состояние.')
      }
    } finally {
      if (active.current === controller) {
        active.current = null
        setBusy(false)
      }
    }
  }

  function refresh() {
    if (stale) return onReload()
    void run(signal => readCheckout(selection, signal, state))
  }
  const restore = useEffectEvent(() => {
    if (!editing || stale) refresh()
  })

  const cacheTransition = useEffectEvent((event: PageTransitionEvent) => {
    if (!event.persisted) return
    active.current?.abort()
    active.current = null
    const returning = event.type === 'pageshow'
    if (!returning) checkoutDraft.save()
    // Убираем личные данные из DOM до заморозки страницы и до первого кадра после возврата.
    flushSync(() => {
      setOpening(undefined)
      setSuspended(true)
      setBusy(false)
      setMessage('')
      if (returning) {
        setView(undefined)
        setDraft(undefined)
      }
    })
    if (!returning) return
    if (!navigator.onLine) {
      checkoutDraft.clear()
      setStale(true)
      setMessage('Нет связи. Обновим заказ при подключении.')
    } else if (stale || blocked) {
      onReload()
    } else {
      void run(signal => readCheckout(selection, signal, state))
    }
  })

  const bindingChanged = useEffectEvent((value: string | null) => {
    const current = view?.owner ?? currentSession.current
    if (value && (!current || current.offlineBinding === value)) return
    closeAccess()
  })

  useEffect(() => {
    const unwatch = watchBinding(value => bindingChanged(value))
    function offline() {
      checkoutDraft.clear()
      active.current?.abort()
      active.current = null
      setBusy(false)
      setStale(true)
      setMessage('Нет связи. Обновим заказ при подключении.')
    }
    function online() { restore() }
    function revoke(event: Event) { accessLost(event) }
    function transition(event: PageTransitionEvent) { cacheTransition(event) }
    let mounted = true
    queueMicrotask(() => {
      if (!mounted) return
      if (navigator.onLine) restore()
      else offline()
    })
    window.addEventListener('offline', offline)
    window.addEventListener('online', online)
    window.addEventListener('offline-access-lost', revoke)
    window.addEventListener('pagehide', transition)
    window.addEventListener('pageshow', transition)
    return () => {
      mounted = false
      unwatch()
      active.current?.abort()
      active.current = null
      window.removeEventListener('offline', offline)
      window.removeEventListener('online', online)
      window.removeEventListener('offline-access-lost', revoke)
      window.removeEventListener('pagehide', transition)
      window.removeEventListener('pageshow', transition)
    }
  }, [checkoutDraft])

  useEffect(() => {
    // При первом чтении заказа фокус остается на подтвержденном городе.
    if (message && (snapshot > 0 || suspended)) notice.current?.focus()
  }, [message, snapshot, suspended])

  useEffect(() => {
    if (order && snapshot > 1) summary.current?.focus()
  }, [order, snapshot])

  const owner = view?.owner
  const expires = owner && deadline(owner, session)
  useEffect(() => {
    if (expires === undefined) return
    return atDeadline(expires, () => {
      active.current?.abort()
      active.current = null
      setBusy(false)
      setView(undefined)
      setDraft(undefined)
      setMessage('Время входа истекло. Войдите снова и обновите данные.')
    })
  }, [expires])

  function onStart() {
    const tripId = view && 'gameOnly' in view ? owner?.tripId : order?.tripId
    if (owner && tripId) {
      startTrip({ accountId: owner.accountId, offlineBinding: owner.offlineBinding, tripId })
    }
  }

  async function payment(signal: AbortSignal) {
    if (editing || !order || !state || !canPay(order, state.route, Date.now())) throw new Error()
    const result = await pay(order, signal)
    signal.throwIfAborted()
    const url = paymentUrl(order, result)
    if (url && canPay(order, state.route, Date.now())) {
      setStale(true)
      window.location.assign(url)
      return
    }
    return readCheckout(selection, signal, state)
  }

  async function resumePayment(signal: AbortSignal) {
    if (!order?.payment || !owner || !state?.bound) throw new Error()
    // Проверяем текущую привязку без подстановки поездки из прежней сессии.
    const fresh = await readCheckout(selection, signal)
    signal.throwIfAborted()
    if (!navigator.onLine) throw new Error()
    const now = Date.now()
    if (!fresh.owner || deadline(fresh.owner, currentSession.current) <= now) return fresh
    if ('gameOnly' in fresh || !sameSession(owner, fresh.owner) ||
        (currentSession.current && !sameSession(currentSession.current, fresh.owner))) {
      throw new CheckoutError(409, 'Изменилась активная поездка или сессия.')
    }
    const next = fresh.order
    if (fresh.owner.tripId !== order.tripId ||
        fresh.bound?.routeVersion !== state.bound.routeVersion || next?.orderId !== order.orderId) {
      throw new CheckoutError(409, 'Изменилась активная поездка.')
    }
    if (next.payment?.status !== 'pending') return fresh
    if (next.payment.paymentId !== order.payment.paymentId || next.quote.version !== order.quote.version ||
        next.quote.totalKopecks !== order.quote.totalKopecks) {
      throw new CheckoutError(409, 'Изменились условия оплаты.')
    }
    const url = resumePaymentUrl(next, fresh.route, now)
    if (!url) return fresh
    setStale(true)
    window.location.assign(url)
  }

  const disabled = busy || blocked || stale
  const route = !suspended && state?.route
  if (!suspended && view && 'gameOnly' in view && !stale) {
    return <div className="checkout">
      <RoutePreview route={page.route} envelopeNumber={opening} />
      <p>Игра сохранена без расчета стоимости. Для оформления нужен новый подбор.</p>
      <Button disabled={disabled} onClick={onStart}>Начать игру</Button>
      <RestartDialog disabled={disabled} onRestart={onRestart}>
        <Button disabled={disabled} variant="outline">Новый подбор</Button>
      </RestartDialog>
    </div>
  }
  return (
    <div className="checkout">
      {!suspended && <RoutePreview route={page.route} envelopeNumber={opening} />}
      <header>
        <h2>Оформление поездки</h2>
        <Button variant="outline" size="sm" disabled={busy || blocked}
          onClick={refresh}>
          <RefreshCw size={17} aria-hidden />
          {busy ? 'Проверяем данные…' : editing ? 'Сбросить правки и обновить заказ' : 'Обновить заказ'}
        </Button>
      </header>
      <p>Демонстрационная поездка. Цены, оплата и документы тестовые. Расписание, время посадки и отправления условные.</p>
      {message && <div ref={notice} tabIndex={-1} role="alert" className="order-note">{message}</div>}
      {state && route && (
        <fieldset className="checkout-grid" disabled={disabled} data-order={order?.status}>
          <div>
            <section className="order-panel">
              <h2>Маршрут и проживание</h2>
              <p>Взрослых {route.adults} · детей {route.children} · время местное</p>
              {route.legs.map((leg, i) => (
                <article key={i}>
                  <h3>{leg.from} <ArrowRight size={18} aria-hidden /> {leg.to}</h3>
                  <p>№ {leg.number} · отправление {date(leg.departure)}</p>
                  <p>Прибытие {date(leg.arrival)}</p>
                </article>
              ))}
              <article>
                <h3><BedDouble aria-hidden /> {route.hotel}</h3>
                <p>Заезд {date(route.checkIn)} · выезд {date(route.checkOut)}</p>
              </article>
              <strong>При выборе {price(route.totalKopecks)} за группу</strong>
              <p>{order?.canCancel === false ? cancellationUnavailable : route.cancellationTerms}</p>
              {route.earlyDisclosure && <p className="order-note">Оригинал может понадобиться до посадки и раскрыть направление.</p>}
            </section>
            {order && <Services key={snapshot} order={order}
              onCancel={serviceIds => void run(signal => changeOrder(state, 'cancellations', { serviceIds }, signal))}
              onDownload={doc => void run(signal => download(state, doc, signal))} />}
          </div>
          <div ref={summary} tabIndex={-1}>
            {order ? <>
              <Summary disabled={disabled} key={[snapshot, editing].join(':')} order={order} route={route} onPay={() => void run(payment)}
                onResume={() => void run(resumePayment)} onStart={onStart}
                onDiscard={editing ? () => { setMessage(''); replace(state) } : undefined} />
              {state.options && <Passengers route={route} options={state.options} draft={draft} onEdit={setDraft}
                onRefresh={consents => void run(signal => changeOrder(state, 'refresh', { consents }, signal))} />}
            </> : <section className="order-panel">
              <h2>Оформление в Туту</h2>
              {owner ? <>
                <p>Покупатель · {owner.displayName}</p>
                <Button onClick={() => void run(signal => agree(state, selection, 'checkout', signal))}>
                  Согласовать маршрут
                </Button>
                <Button size="sm" variant="outline" onClick={() => void run(signal => agree(state, selection, 'prepaid', signal))}>
                  Открыть оплаченный демозаказ
                </Button>
              </> : <p>Войдите в аккаунт для оформления и обновите заказ. Маршрут уже выбран.</p>}
            </section>}
            <div className="order-panel order-actions">
              {!order && onBack && <Button size="sm" variant="outline" disabled={disabled} onClick={onBack}>
                Назад к конвертам
              </Button>}
              <RestartDialog disabled={disabled} onRestart={onRestart}>
                <Button size="sm" variant="outline" disabled={disabled}>
                  {order?.payment ? 'Начать новую игру' : 'Вернуться к подбору'}
                </Button>
              </RestartDialog>
              {order && <p>Новая игра не отменяет заказ.</p>}
            </div>
          </div>
        </fieldset>
      )}
    </div>
  )
}
