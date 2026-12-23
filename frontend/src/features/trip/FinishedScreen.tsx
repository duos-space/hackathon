import { useEffect, useRef } from 'react'
import { MapPin, RotateCcw, TicketCheck } from 'lucide-react'
import { RestartDialog } from '@/components/RestartDialog'
import type { Journey } from '@/api/adventure'
import type { Errors } from '@/api/search'
import { Button } from '@/components/ui/button'
import { Passport } from './Passport'

type Props = {
  page: Extract<Journey, { stage: 'finished' }>
  blocked: boolean
  restarting: boolean
  onRestart: () => Promise<Errors | undefined>
}

export function FinishedScreen({ page, blocked, restarting, onRestart }: Props) {
  const heading = useRef<HTMLHeadingElement>(null)
  useEffect(() => { heading.current?.focus() }, [])
  const { route, summary } = page
  return (
    <section className="journey trip-finish" aria-labelledby="finish-heading">
      <div className="journey-title">
        <h1 tabIndex={-1} ref={heading} id="finish-heading">Поездка завершена</h1>
      </div>
      <div className="finish-ticket">
        <div className="finish-destination">
          <h2><MapPin aria-hidden="true" />{route.destination}</h2>
          <p><TicketCheck aria-hidden="true" />Выполнено заданий {summary.completedCount} из {route.points.length}</p>
        </div>
        <ol className="finish-stops" aria-label="Посещенные места">
          {summary.visitedPointIds.map(id => (
            <li key={id}>{route.points.find(point => point.pointId === id)!.name}</li>
          ))}
        </ol>
        <div className="finish-collection">
          <h2 className="text-2xl font-bold">Ваши открытки</h2>
          <Passport page={page} />
        </div>
      </div>
      <RestartDialog disabled={blocked} onRestart={onRestart}>
        <Button disabled={blocked}>
          <RotateCcw size={20} aria-hidden="true" />{restarting ? 'Начинаем заново…' : 'Новая поездка'}
        </Button>
      </RestartDialog>
    </section>
  )
}
