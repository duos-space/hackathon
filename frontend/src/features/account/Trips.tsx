import { useEffect, useState } from 'react'
import { ChevronRight } from 'lucide-react'
import { z } from 'zod'
import { isText, parseAdventure, type Journey } from '@/api/adventure'
import { gameOnlyTrip, pricedTrip } from '@/api/order'
import { Passport } from '@/features/trip/Passport'
import { SavedStory } from '@/features/trip/Story'
import { accountRequest, segment, type Session } from './client'
import { OrderDetails, orderStatus } from './TripDetails'

type Props = {
  owner: Pick<Session, 'accountId' | 'offlineBinding'>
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
  orderId?: string
  orderStatus?: keyof typeof orderStatus
}
type Page = { items: Summary[]; nextCursor?: string }
const tripDetails = z.union([pricedTrip, gameOnlyTrip])
type Trip = z.infer<typeof tripDetails> & { adventure: Journey }

export function Trips({ owner, tripId, period, navigate, onResume, recovery }: Props) {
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
        const data = await accountRequest<{ adventure: unknown }>('/trips/' + segment(tripId), { signal })
        const details = tripDetails.parse(data)
        const adventure = parseAdventure(data.adventure)
        if (details.tripId !== tripId || adventure.stage === 'form' || adventure.stage === 'offers') throw new Error()
        if (!signal.aborted) setTrip({ ...details, adventure })
      } else {
        const params = new URLSearchParams({ period })
        if (cursor) params.set('cursor', cursor)
        const data = await accountRequest<Page>('/trips?' + params, { signal })
        if (!Array.isArray(data.items) || !data.items.every(item =>
          segment(item.tripId) && isText(item.destination) && Object.hasOwn(stages, item.stage) &&
          (item.orderId === undefined || isText(item.orderId)) &&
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
                {item.orderId && <span className="block">Заказ № {item.orderId}</span>}
                {item.orderStatus === 'cancelled' ? orderStatus.cancelled : stages[item.stage]}
                {item.orderStatus && item.orderStatus !== 'cancelled' && ' · ' + orderStatus[item.orderStatus]}
              </span>
              <ChevronRight className="shrink-0" aria-hidden="true" />
            </button>
          ))}
          {!loading && !error && !page.items.length && !page.nextCursor &&
            <div className="account-card account-stack">
              <p>{past ? 'Прошедших поездок пока нет.' : 'Текущих и предстоящих поездок пока нет.'}</p>
              {!past && <a href="/?search" className="account-primary text-center">Перейти к путешествию</a>}
            </div>}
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
            ? <OrderDetails owner={owner} orderId={trip.orderId} tripId={trip.tripId}
              earlyDisclosure={trip.itinerary.earlyDisclosure} cancellationTerms={trip.itinerary.cancellationTerms}>
              {resume}
            </OrderDetails>
            : resume}
        </>
      )}
    </div>
  )
}

function Route({ trip: { adventure: game, itinerary, orderId } }: { trip: Trip }) {
  const { route } = game
  return (
    <section className="account-stack">
      <div>
        <h3 className="text-2xl font-bold">{route.destination}</h3>
        <p>{stages[game.stage]} · Демо</p>
      </div>
      {itinerary ? <div className="account-card space-y-2">
        {itinerary.legs.map((leg, index) => (
          <p key={index}>
            <strong>{leg.number} · {leg.from} - {leg.to}</strong><br />
            {leg.departure.slice(0, 16).replace('T', ' ')} - {leg.arrival.slice(0, 16).replace('T', ' ')}
          </p>
        ))}
        <p>{itinerary.hotel} · {itinerary.checkIn} - {itinerary.checkOut}</p>
        {!orderId && <p>Условия отмены. {itinerary.cancellationTerms}</p>}
      </div> : <p>Игра сохранена без расчета стоимости. Для оформления нужен новый подбор.</p>}
      <ol className="list-inside list-decimal space-y-2" aria-label="Маршрут">
        {route.points.map(point => (
          <li key={point.pointId}>
            {point.name}
            {point.task && point.story && (
              <SavedStory name={point.name} story={point.story} task={point.task} trigger={
                <button className="mt-1 flex w-full cursor-pointer items-center justify-between rounded-xl bg-blue-50 p-3">
                  История и задание<span className="sr-only">, {point.name}</span>
                  <ChevronRight size={18} aria-hidden="true" />
                </button>
              } />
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
