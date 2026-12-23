import { useEffect, useRef, useState } from 'react'
import { MapPin, RotateCcw, TicketCheck } from 'lucide-react'
import { AlertDialog } from 'radix-ui'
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
  const errorMessage = useRef<HTMLParagraphElement>(null)
  const [error, setError] = useState('')
  useEffect(() => { heading.current?.focus() }, [])
  useEffect(() => { errorMessage.current?.focus() }, [error])
  const { route, summary } = page
  async function restart() {
    setError('')
    const errors = await onRestart()
    if (errors) setError(Object.values(errors).join(' '))
  }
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
      {error && <p className="trip-recovery" role="alert" ref={errorMessage} tabIndex={-1}>{error}</p>}
      <AlertDialog.Root>
        <AlertDialog.Trigger asChild>
          <Button disabled={blocked}>
            <RotateCcw size={20} aria-hidden="true" />{restarting ? 'Начинаем заново…' : 'Новая поездка'}
          </Button>
        </AlertDialog.Trigger>
        <AlertDialog.Portal>
          <AlertDialog.Overlay className="fixed inset-0 bg-slate-950/70" />
          <AlertDialog.Content className="passport-dialog max-w-md">
            <AlertDialog.Title className="text-2xl font-bold">Начать новую поездку?</AlertDialog.Title>
            <AlertDialog.Description className="mt-3 leading-relaxed">
              Игра начнется с пустой анкеты. Гостевой прогресс удалится. Заказ и поездка в аккаунте сохранятся.
            </AlertDialog.Description>
            <div className="mt-6 flex flex-wrap justify-end gap-3">
              <AlertDialog.Cancel asChild>
                <Button variant="ghost" size="sm">Отмена</Button>
              </AlertDialog.Cancel>
              <AlertDialog.Action asChild>
                <Button size="sm" disabled={blocked} onClick={restart}>Начать заново</Button>
              </AlertDialog.Action>
            </div>
          </AlertDialog.Content>
        </AlertDialog.Portal>
      </AlertDialog.Root>
    </section>
  )
}
