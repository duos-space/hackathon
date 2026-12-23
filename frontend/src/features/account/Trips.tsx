import { useEffect, useState } from 'react'
import { ChevronRight } from 'lucide-react'
import { isText, parseAdventure, type Journey } from '@/api/adventure'
import { Passport } from '@/features/trip/Passport'
import { accountRequest, segment } from './client'
import { OrderDetails, orderStatus } from './TripDetails'

type Props = {
  tripId?: string
  period: 'current' | 'past'
  navigate: (path: string) => void
  onResume: (tripId: string) => void
  recovery?: { warning: string; reload: () => void }
}

const stages = { revealed: 'Маршрут открыт', travelling: 'В пути', finished: 'Поездка завершена' }
type Summary = {
  tripId: string
  destination: string
  stage: Journey['stage']
  orderStatus?: keyof typeof orderStatus
}
type Page = { items: Summary[]; nextCursor?: string }
type Leg = { from: string; to: string; departure: string; arrival: string; number: string }
type Trip = {
  tripId: string
  orderId?: string
  adventure: Journey
  itinerary: {
    legs: Leg[]; hotel: string; checkIn: string; checkOut: string; cancellationTerms: string; earlyDisclosure: boolean
  }
}

export function Trips({ tripId, period, navigate, onResume, recovery }: Props) {
  const [page, setPage] = useState<Page>({ items: [] })
  const [cursor, setCursor] = useState('')
  const [trip, setTrip] = useState<Trip>()
  const [error, setError] = useState('')
  const [loading, setLoading] = useState(true)
  const past = period === 'past'

  useEffect(() => {
    if (!loading) return
    const controller = new AbortController()
    const { signal } = controller
    async function load() {
      if (tripId) {
        const data = await accountRequest<Trip>('/trips/' + segment(tripId), { signal })
        const game = parseAdventure(data.adventure)
        const { legs, hotel, checkIn, checkOut, cancellationTerms, earlyDisclosure } = data.itinerary
        if (data.tripId !== tripId || game.stage === 'form' || game.stage === 'offers' ||
            !Array.isArray(legs) || !legs.length || !legs.every(leg =>
              [leg.from, leg.to, leg.departure, leg.arrival, leg.number].every(isText)) ||
            typeof earlyDisclosure !== 'boolean' || ![hotel, checkIn, checkOut, cancellationTerms].every(isText)) throw new Error()
        if (data.orderId !== undefined) segment(data.orderId)
        if (!signal.aborted) setTrip(data)
      } else {
        const params = new URLSearchParams({ period })
        if (cursor) params.set('cursor', cursor)
        const data = await accountRequest<Page>('/trips?' + params, { signal })
        if (!Array.isArray(data.items) || !data.items.every(item =>
          segment(item.tripId) && isText(item.destination) && Object.hasOwn(stages, item.stage) &&
          (item.orderStatus === undefined || Object.hasOwn(orderStatus, item.orderStatus))) ||
          (data.nextCursor !== undefined && (!isText(data.nextCursor) || data.nextCursor === cursor))) {
          throw new Error()
        }
        if (!signal.aborted) setPage(previous => ({
          items: [...previous.items, ...data.items], nextCursor: data.nextCursor,
        }))
      }
    }
    load().catch(() => {
      if (!signal.aborted) setError('Не удалось открыть поездки. Проверьте доступ и повторите попытку.')
    }).finally(() => { if (!signal.aborted) setLoading(false) })
    return () => controller.abort()
  }, [tripId, period, cursor, loading])

  const resume = trip && !past && trip.adventure.stage !== 'finished' && (recovery ? <>
    <p role="alert">{recovery.warning}</p>
    <button className="account-primary" onClick={recovery.reload}>Обновить данные игры</button>
  </> : <button className="account-primary" onClick={() => onResume(trip.tripId)}>Продолжить поездку</button>)

  return (
    <div className="account-stack">
      {tripId ? (
        <button className="account-secondary" onClick={() => navigate(past ? '/trips/past' : '/trips')}>
          К списку поездок
        </button>
      ) : (
        <>
          <div className="flex flex-wrap gap-2">
            <button aria-pressed={!past} className={past ? 'account-secondary' : 'account-primary'}
              onClick={() => navigate('/trips')}>Текущие</button>
            <button aria-pressed={past} className={past ? 'account-primary' : 'account-secondary'}
              onClick={() => navigate('/trips/past')}>Прошедшие</button>
          </div>
          {page.items.map(item => (
            <button key={item.tripId} className="account-card flex items-center justify-between gap-2 text-left hover:bg-blue-50"
              onClick={() => navigate('/trips/' + period + '/' + segment(item.tripId))}>
              <span>
                <strong className="block text-lg">{item.destination}</strong>
                {item.orderStatus === 'cancelled' ? orderStatus.cancelled : stages[item.stage]}
                {item.orderStatus && item.orderStatus !== 'cancelled' && ' · ' + orderStatus[item.orderStatus]}
              </span>
              <ChevronRight className="shrink-0" aria-hidden="true" />
            </button>
          ))}
          {!loading && !error && !page.items.length && !page.nextCursor &&
            <p>{past ? 'Прошедших поездок пока нет.' : 'Текущих и предстоящих поездок пока нет.'}</p>}
        </>
      )}
      {loading && <p role="status">Загружаем поездки…</p>}
      {error && <p role="alert">{error}</p>}
      {!loading && (error || page.nextCursor) && (
        <button className="account-secondary" onClick={() => {
          if (!error) setCursor(page.nextCursor!)
          setError('')
          setLoading(true)
        }}>{error ? 'Повторить' : 'Показать еще'}</button>
      )}
      {trip && (
        <>
          <Route trip={trip} />
          {trip.orderId
            ? <OrderDetails orderId={trip.orderId} tripId={trip.tripId} earlyDisclosure={trip.itinerary.earlyDisclosure}>
              {resume}
            </OrderDetails>
            : resume}
        </>
      )}
    </div>
  )
}

function Route({ trip: { adventure: game, itinerary } }: { trip: Trip }) {
  const { route } = game
  return (
    <section className="account-stack">
      <div>
        <h3 className="text-2xl font-bold">{route.destination}</h3>
        <p>{stages[game.stage]} · Демо</p>
      </div>
      <div className="account-card space-y-2">
        {itinerary.legs.map((leg, index) => (
          <p key={index}>
            <strong>{leg.number} · {leg.from} - {leg.to}</strong><br />
            {leg.departure.slice(0, 16).replace('T', ' ')} - {leg.arrival.slice(0, 16).replace('T', ' ')}
          </p>
        ))}
        <p>{itinerary.hotel} · {itinerary.checkIn} - {itinerary.checkOut}</p>
        <p>Условия отмены. {itinerary.cancellationTerms}</p>
      </div>
      <ol className="list-inside list-decimal space-y-2" aria-label="Маршрут">
        {route.points.map(point => (
          <li key={point.pointId}>
            {point.name}
            {point.task && (
              <details className="mt-1 rounded-xl bg-blue-50 p-3">
                <summary className="cursor-pointer">История и задание</summary>
                <p className="my-2">{point.story}</p>
                <strong>{point.task.question}</strong>
                <p>{point.task.options.map(option => option.text).join(' · ')}</p>
                <p>{{ correct: 'Выполнено', incorrect: 'Неверный ответ', unanswered: 'Нет ответа' }[point.task.result]}</p>
              </details>
            )}
          </li>
        ))}
      </ol>
      {game.stage !== 'revealed' && (
        <div>
          {game.stage === 'finished' &&
            <strong>Выполнено заданий {game.summary.completedCount} из {route.points.length}</strong>}
          <Passport page={game} />
        </div>
      )}
    </section>
  )
}
