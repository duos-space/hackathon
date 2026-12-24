import { useEffect, useState } from 'react'
import { ChevronRight } from 'lucide-react'
import { z } from 'zod'
import { PostcardList } from '@/features/trip/Passport'
import { accountRequest, segment } from './client'

type Navigate = (path: string) => void
const periods = { current: 'Текущие поездки', past: 'Прошедшие поездки' }
const id = z.string().min(1)
const postcard = z.object({ pointId: id, title: z.string(), imagePath: z.string() })
const pageSchema = z.object({
  items: z.array(z.object({
    tripId: id.refine(value => value !== '.' && value !== '..'),
    destination: id,
    stage: z.enum(['revealed', 'travelling', 'finished']),
    orderId: id.optional(),
    passport: z.array(postcard).max(5).refine(cards =>
      new Set(cards.map(card => card.pointId)).size === cards.length).default([]),
  })),
  nextCursor: id.optional(),
})
type Page = z.infer<typeof pageSchema>

function Collection({ period, navigate }: { period: keyof typeof periods; navigate: Navigate }) {
  const [page, setPage] = useState<Page>({ items: [] })
  const [status, setStatus] = useState<'loading' | 'error' | 'ready'>('loading')
  const cursor = page.nextCursor

  useEffect(() => {
    if (status !== 'loading') return
    const controller = new AbortController()
    const { signal } = controller
    const params = new URLSearchParams({ period })
    if (cursor) params.set('cursor', cursor)
    accountRequest('/trips?' + params, { signal }).then(raw => {
      if (signal.aborted) return
      const { items, nextCursor } = pageSchema.parse(raw)
      if (nextCursor && nextCursor === cursor) throw new Error()
      setPage(previous => ({
        items: [...previous.items, ...items.filter(trip => trip.passport.length)],
        nextCursor,
      }))
      setStatus('ready')
    }).catch(() => { if (!signal.aborted) setStatus('error') })
    return () => controller.abort()
  }, [cursor, period, status])

  return (
    <section className="account-stack" aria-label={periods[period]}>
      <h3 className="text-xl font-bold">{periods[period]}</h3>
      {page.items.map(({ tripId, destination, orderId, passport }) =>
        <article className="account-card" key={tripId}>
          <button className="flex min-h-11 w-full items-center justify-between gap-2 text-left"
            onClick={() => navigate('/trips/' + period + '/' + segment(tripId))}>
            <span>
              <strong className="block text-lg">{destination}</strong>
              {orderId && <span className="block">Заказ № {orderId}</span>}
              <span className="text-sm font-semibold text-blue-800">Открыть поездку</span>
            </span>
            <ChevronRight aria-hidden="true" className="shrink-0" />
          </button>
          <PostcardList cards={passport} />
        </article>)}
      {status === 'loading' && <p role="status">Загружаем открытки…</p>}
      {status === 'error' && <p role="alert">Не удалось загрузить открытки.</p>}
      {status === 'ready' && !page.items.length && !cursor && <p>{period === 'current'
        ? 'Выполняйте задания в поездке, чтобы собрать открытки.'
        : 'В прошедших поездках пока нет открыток.'}</p>}
      {status !== 'loading' && (status === 'error' || cursor) &&
        <button className="account-secondary" onClick={() => setStatus('loading')}>
          {status === 'error' ? 'Повторить' : 'Показать еще'}
        </button>}
    </section>
  )
}

export function Postcards({ navigate }: { navigate: Navigate }) {
  return (
    <div className="account-stack">
      <Collection period="current" navigate={navigate} />
      <Collection period="past" navigate={navigate} />
    </div>
  )
}
