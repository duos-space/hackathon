import { useEffect, useRef } from 'react'
import { LockKeyhole, MapPin, TrainFront } from 'lucide-react'
import type { Journey } from '@/api/adventure'
import { EnvelopeFlap } from './EnvelopeFlap'
import './envelopes.css'

type Props = { route: Journey['route']; envelopeNumber?: number; demo?: boolean }

export function RoutePreview({ route, envelopeNumber, demo }: Props) {
  const title = useRef<HTMLHeadingElement>(null)
  const animate = envelopeNumber !== undefined && !window.matchMedia?.('(prefers-reduced-motion: reduce)').matches
  useEffect(() => {
    // Если открыта справка, оболочка переведет фокус при ее закрытии.
    const heading = title.current
    if (heading && !heading.closest('[aria-hidden="true"]')) heading.focus()
  }, [])

  return (
    <section className="route-preview" aria-label="Маршрут" data-envelope={animate ? envelopeNumber : undefined}>
      {animate && (
        <div className="opening-envelope" aria-hidden="true">
          <EnvelopeFlap number={envelopeNumber} />
        </div>
      )}
      <div className="route-ticket">
        <div className="route-heading">
          <p><TrainFront size={21} aria-hidden="true" />Направление открыто</p>
          <h1 tabIndex={-1} ref={title}>{route.destination}</h1>
        </div>
        <div className="route-stops">
          <div className="flex flex-wrap items-center justify-between gap-2">
            <h2 className="text-xl font-bold">Маршрут поездки</h2>
            <span className="inline-flex items-center gap-1.5 text-sm font-semibold">
              <LockKeyhole size={16} aria-hidden="true" />Пройдено 0 из {route.points.length}
            </span>
          </div>
          <ol aria-label="Остановки по порядку">
            {route.points.map((point, i) => (
              <li key={point.pointId}>
                <span aria-hidden="true">{i === route.points.length - 1 ? <MapPin size={20} /> : null}</span>
                {point.name}
              </li>
            ))}
          </ol>
          {!demo && <p>Истории и задания откроются в пути. Начать поездку можно после оформления и начала посадки.</p>}
        </div>
      </div>
    </section>
  )
}
