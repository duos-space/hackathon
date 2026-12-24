import { watchBinding } from '@/api/accountBinding'
import { useEffect, useEffectEvent, useRef, useState } from 'react'
import { flushSync } from 'react-dom'
import { ArrowRight, BedDouble, RefreshCw } from 'lucide-react'
import {
  agree, changeOrder, CheckoutError, download, pay, readCheckout,
  type CheckoutState, type Selection,
} from '@/api/checkout'
import type { Journey } from '@/api/adventure'
import type { Errors } from '@/api/search'
import { RestartDialog } from '@/components/RestartDialog'
import { RoutePreview } from '@/features/envelopes/RoutePreview'
import { Button } from '@/components/ui/button'
import { Passengers, type PassengerChoice } from './Passengers'
import { Services } from './Services'
import { Summary } from './Summary'
import { canPay, date, paymentUrl, price, resumePaymentUrl } from './rules'
import './checkout.css'

type Props = {
  page: Extract<Journey, { stage: 'revealed' }>
  generation: string
  envelopeNumber?: number
  blocked: boolean
  onStart: () => void
  onRestart: () => Promise<Errors | undefined>
  onReload: () => void
}

type Operation = (signal: AbortSignal) => Promise<CheckoutState | void>

function expiresAt(owner: NonNullable<CheckoutState['owner']>) {
  return Math.min(Date.parse(owner.idleExpiresAt), Date.parse(owner.expiresAt))
}

function sameDraftContext(before: CheckoutState | undefined, after: CheckoutState) {
  return !!before?.owner && !!before.order && !!after.options &&
    before.owner.accountId === after.owner?.accountId &&
    before.owner.offlineBinding === after.owner.offlineBinding &&
    before.order.tripId === after.order?.tripId && before.order.orderId === after.order.orderId &&
    before.order.quote.version === after.order.quote.version &&
    before.route.adults === after.route.adults && before.route.children === after.route.children &&
    JSON.stringify(before.options) === JSON.stringify(after.options)
}

export function CheckoutScreen({ page, generation, envelopeNumber, blocked, onStart, onRestart, onReload }: Props) {
  const selection: Selection = { generation, revision: page.revision, destination: page.route.destination }
  const [opening, setOpening] = useState(envelopeNumber)
  const [state, setState] = useState<CheckoutState>()
  const [busy, setBusy] = useState(false)
  const [stale, setStale] = useState(false)
  const [draft, setDraft] = useState<PassengerChoice[]>()
  const editing = !!draft
  const [suspended, setSuspended] = useState(false)
  const [message, setMessage] = useState('')
  const [snapshot, setSnapshot] = useState(0)
  const summary = useRef<HTMLDivElement>(null)
  const active = useRef<AbortController | null>(null)
  const notice = useRef<HTMLDivElement>(null)
  const order = state?.order

  function replace(next: CheckoutState, restoreDraft = false) {
    setState(next)
    setDraft(restoreDraft && draft && sameDraftContext(state, next) ? draft : undefined)
    setSuspended(false)
    setStale(false)
    setSnapshot(n => n + 1)
  }

  async function run(operation: Operation, restoreDraft = false) {
    if (active.current || blocked || !navigator.onLine) return
    const controller = new AbortController()
    active.current = controller
    setBusy(true)
    setMessage('')
    try {
      const next = await operation(controller.signal)
      if (!next || controller.signal.aborted) return
      if (next.owner && expiresAt(next.owner) <= Date.now()) throw new CheckoutError(401, 'Время входа истекло.')
      // После resume клиент игры должен прочитать новую ревизию до следующей команды.
      if (next.bound && next.bound.adventure.revision !== selection.revision) {
        onReload()
        return
      }
      replace(next, restoreDraft)
    } catch (error) {
      if (controller.signal.aborted) return
      if (error instanceof CheckoutError && error.status === 422) {
        setMessage(error.message)
      } else if (error instanceof CheckoutError && [401, 403].includes(error.status)) {
        setState(undefined)
        setDraft(undefined)
        setStale(error.status === 401)
        setMessage('Доступ к поездке закрыт. Проверьте вход и обновите данные.')
      } else if (error instanceof CheckoutError && error.status === 409) {
        setState(undefined)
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
    // Убираем личные данные из DOM до заморозки страницы и до первого кадра после возврата.
    flushSync(() => {
      setOpening(undefined)
      setSuspended(true)
      setBusy(false)
      setMessage('')
      if (returning) {
        setState(undefined)
        setDraft(undefined)
      }
    })
    if (!returning) return
    if (!navigator.onLine) {
      setStale(true)
      setMessage('Нет связи. Обновим заказ при подключении.')
    } else if (stale || blocked) {
      onReload()
    } else {
      void run(signal => readCheckout(selection, signal, state), true)
    }
  })

  const bindingChanged = useEffectEvent((value: string | null) => {
    if (value && (!state?.owner || state.owner.offlineBinding === value)) return
    active.current?.abort()
    active.current = null
    setState(undefined)
    setDraft(undefined)
    setBusy(false)
    setStale(true)
    setSuspended(true)
    setMessage('Сессия изменилась. Проверьте вход и обновите данные.')
  })

  useEffect(() => {
    const unwatch = watchBinding(value => bindingChanged(value))
    function close() { bindingChanged(null) }
    window.addEventListener('account-closed', close)
    function offline() {
      active.current?.abort()
      active.current = null
      setBusy(false)
      setStale(true)
      setMessage('Нет связи. Обновим заказ при подключении.')
    }
    function online() { restore() }
    function transition(event: PageTransitionEvent) { cacheTransition(event) }
    let mounted = true
    queueMicrotask(() => {
      if (!mounted) return
      if (navigator.onLine) restore()
      else offline()
    })
    window.addEventListener('offline', offline)
    window.addEventListener('online', online)
    window.addEventListener('pagehide', transition)
    window.addEventListener('pageshow', transition)
    return () => {
      mounted = false
      unwatch()
      window.removeEventListener('account-closed', close)
      active.current?.abort()
      active.current = null
      window.removeEventListener('offline', offline)
      window.removeEventListener('online', online)
      window.removeEventListener('pagehide', transition)
      window.removeEventListener('pageshow', transition)
    }
  }, [])

  useEffect(() => {
    // При первом чтении заказа фокус остается на подтвержденном городе.
    if (message && (snapshot > 0 || suspended)) notice.current?.focus()
  }, [message, snapshot, suspended])

  useEffect(() => {
    if (order && snapshot > 1) summary.current?.focus()
  }, [order, snapshot])

  const owner = state?.owner
  useEffect(() => {
    if (!owner) return
    const expires = expiresAt(owner)
    const timeout = window.setTimeout(() => {
      active.current?.abort()
      active.current = null
      setBusy(false)
      setState(undefined)
      setDraft(undefined)
      setMessage('Время входа истекло. Войдите снова и обновите данные.')
    }, Math.max(0, expires - Date.now()))
    return () => window.clearTimeout(timeout)
  }, [owner])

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
    const fresh: CheckoutState = await readCheckout(selection, signal)
    signal.throwIfAborted()
    if (!navigator.onLine) throw new Error()
    const now = Date.now()
    if (!fresh.owner || expiresAt(fresh.owner) <= now) return fresh
    const next = fresh.order
    if (fresh.owner.accountId !== owner.accountId || fresh.owner.tripId !== order.tripId ||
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
              <p>{route.cancellationTerms}</p>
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
