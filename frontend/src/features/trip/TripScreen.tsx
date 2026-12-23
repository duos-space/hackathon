import { useEffect, useEffectEvent, useRef, useState, type ReactNode, type RefObject } from 'react'
import { BookOpen, Check, ChevronRight, FastForward, LockKeyhole, Mail, MapPin, Pause,
  Play, SkipForward, X } from 'lucide-react'
import { Dialog } from 'radix-ui'
import type { Journey } from '@/api/adventure'
import type { Pending } from '@/api/client'
import type { Errors } from '@/api/search'
import { Button } from '@/components/ui/button'
import { RouteMap } from './RouteMap'
import { PointTask } from './PointTask'
import './trip.css'

type Props = {
  page: Extract<Journey, { stage: 'travelling' }>
  readVersion: number
  paused: boolean
  pending: Pending
  recovery: ReactNode
  onAnswer: (pointId: string, answerIds: string[]) => Promise<Errors | undefined>
  recoveryRef: RefObject<HTMLElement | null>
  onAdvance: () => Promise<Errors | undefined>
}

const speeds = [
  { label: 'Обычная скорость', value: 1 },
  { label: 'Ускоренная скорость', value: 3 },
]
const intervalSeconds = 15

export function TripScreen({ page, readVersion, paused, pending, recovery, recoveryRef, onAnswer, onAdvance }: Props) {
  const { route, position, passport } = page
  const { points } = route
  const arrived = position === points.length
  const heading = useRef<HTMLHeadingElement>(null)
  const stepFocused = useRef(false)
  const lastStory = useRef<HTMLButtonElement>(null)
  const opener = useRef<HTMLElement | null>(null)
  const lastStep = useRef(-Infinity)
  const [speed, setSpeed] = useState(1)
  const [running, setRunning] = useState(false)
  const [stepError, setStepError] = useState<{ revision: number; message: string }>()
  const [selectedId, setSelectedId] = useState<string>()
  const selected = points.find((point, i) => i < position && point.pointId === selectedId)
  const [answeringId, setAnsweringId] = useState<string>()
  const [errors, setErrors] = useState(() => ({ readVersion, messages: new Map<string, string>() }))
  const messages = errors.readVersion === readVersion ? errors.messages : undefined
  const blocked = paused || !!selected || arrived
  const playing = running && !blocked

  useEffect(() => { heading.current?.focus({ preventScroll: true }) }, [])
  useEffect(() => {
    if (arrived && stepFocused.current) lastStory.current?.focus()
  }, [arrived])

  async function advance() {
    // Клиент блокирует параллельные команды. Здесь защищаем и от двух
    // последовательных событий, если первый ответ пришел почти мгновенно.
    const now = performance.now()
    if (blocked || document.hidden || now - lastStep.current < 400) return
    lastStep.current = now
    setStepError(undefined)
    const errors = await onAdvance()
    if (errors) {
      setStepError({ revision: page.revision, message: Object.values(errors).join(' ') })
      setRunning(false)
    }
  }

  const autoStep = useEffectEvent(() => { if (playing) void advance() })
  useEffect(() => {
    if (!playing) return
    let timer: number | undefined
    function schedule() {
      window.clearTimeout(timer)
      if (!document.hidden) timer = window.setTimeout(() => autoStep(), intervalSeconds * 1000 / speed)
    }
    schedule()
    document.addEventListener('visibilitychange', schedule)
    return () => {
      window.clearTimeout(timer)
      document.removeEventListener('visibilitychange', schedule)
    }
  }, [playing, speed, page.revision])

  function openStory(pointId: string, trigger: HTMLElement) {
    opener.current = trigger
    setSelectedId(pointId)
  }

  function setPointError(pointId: string, message?: string) {
    setErrors(previous => {
      const next = new Map(previous.readVersion === readVersion ? previous.messages : undefined)
      if (message) next.set(pointId, message)
      else next.delete(pointId)
      return { readVersion, messages: next }
    })
  }

  async function submitAnswer(pointId: string, ids: string[]) {
    setAnsweringId(pointId)
    const rejected = await onAnswer(pointId, ids)
    setAnsweringId(undefined)
    setPointError(pointId, rejected && Object.values(rejected).join(' '))
  }

  const status = pending === 'advance' ? 'Едем дальше…' :
    paused || selected ? 'Движение приостановлено' : running ? 'В пути' :
    position ? 'На паузе' : 'На старте'
  const count = passport.length
  const cards = count === 1 ? 'открытка' : count > 1 && count < 5 ? 'открытки' : 'открыток'

  return (
    <section className="journey" aria-labelledby="journey-heading">
      {!selected && recovery}
      {!selected && !recovery && points.map(({ pointId, name }) => messages?.has(pointId) && (
        <p key={pointId} className="trip-recovery" role="alert">
          {name}. Ошибка формата. {messages.get(pointId)}
        </p>
      ))}
      <div className="journey-title">
        <h1 tabIndex={-1} ref={heading} id="journey-heading">{arrived ? 'Поезд прибыл' : 'Поездка идет'}</h1>
        <div className="journey-city"><MapPin aria-hidden="true" />{route.destination}</div>
        <div className="journey-cards">
          <Mail aria-hidden="true" />
          <span className="sr-only">В паспорте</span>
          <span>{count} {cards}</span>
        </div>
      </div>
      {!recovery && stepError?.revision === page.revision && <p className="trip-recovery" role="alert">{stepError.message}</p>}
      <div className="journey-layout">
        <div className="journey-board">
          <RouteMap points={points} position={position} onSelect={openStory} />
          {arrived ? (
            <div className="journey-arrival">
              <span role="status">Все истории открыты</span>
              <Button ref={lastStory} onClick={event => openStory(points[position - 1]!.pointId, event.currentTarget)}>
                <BookOpen size={19} aria-hidden="true" />Последняя история
              </Button>
            </div>
          ) : (
            <>
              <div className="journey-controls">
                <div className="journey-speeds" role="group" aria-label="Скорость поезда">
                  {speeds.map(({ label, value }) => (
                    <button type="button" key={value} aria-label={label} aria-pressed={value === speed}
                      onClick={() => setSpeed(value)}>
                      {value > 1 && <FastForward size={17} aria-hidden="true" />}{value}×
                    </button>
                  ))}
                </div>
                <Button disabled={blocked} onClick={() => setRunning(!running)}>
                  {running ? <Pause size={19} aria-hidden="true" /> : <Play size={19} aria-hidden="true" />}
                  {running ? 'Пауза' : position ? 'Продолжить' : 'Поехали'}
                </Button>
                <Button variant="outline" disabled={blocked && pending !== 'advance'} aria-disabled={blocked}
                  onFocus={() => { stepFocused.current = true }}
                  onBlur={() => { stepFocused.current = false }}
                  onClick={event => { if (event.detail < 2) void advance() }}>
                  <SkipForward size={19} aria-hidden="true" />Дальше
                </Button>
              </div>
              <div className="journey-status" role="status">
                <span>{status}</span>
                <span>Шаг каждые {intervalSeconds / speed} секунд</span>
              </div>
            </>
          )}
        </div>
        <section className="journey-itinerary" aria-label="Путь поезда">
          <div className="journey-progress">
            <h2>Остановки</h2>
            <span aria-live="polite">{position} из {points.length}</span>
          </div>
          <ol aria-label="Остановки маршрута">
            {points.map(({ pointId, name }, i) => {
              const closed = i >= position
              const current = i === position - 1
              return (
                <li key={pointId}>
                  <button className="journey-stop" disabled={closed} aria-current={current ? 'step' : undefined}
                    onClick={event => openStory(pointId, event.currentTarget)}>
                    <span className="stop-number" aria-hidden="true">
                      {closed || current ? i + 1 : <Check size={17} strokeWidth={3} />}
                    </span>
                    <span>
                      <strong>{name}</strong>
                      <small>{closed ? 'Закрыта' : current ? 'Текущая остановка' : 'Пройдена'}</small>
                    </span>
                    {closed ? <LockKeyhole size={17} aria-hidden="true" /> : <ChevronRight size={19} aria-hidden="true" />}
                  </button>
                </li>
              )
            })}
          </ol>
          <p className="journey-tip">
            <BookOpen size={19} aria-hidden="true" />
            {position ? 'Откройте историю и выполните задание, чтобы получить открытку.' : 'На каждой остановке откроется новая история.'}
          </p>
        </section>
      </div>
      <Dialog.Root open={!!selected} onOpenChange={open => { if (!open) setSelectedId(undefined) }}>
        <Dialog.Portal>
          <Dialog.Overlay className="fixed inset-0 bg-slate-950/70" />
          <Dialog.Content className="journey-story" onCloseAutoFocus={event => {
            event.preventDefault()
            const recovery = recoveryRef.current
            if (recovery) {
              recovery.focus({ preventScroll: true })
              recovery.scrollIntoView?.({ block: 'nearest' })
            } else {
              opener.current?.focus()
            }
          }}>
            <Dialog.Title className="pr-10 text-2xl font-bold">{selected?.name}</Dialog.Title>
            <Dialog.Description className="mt-3 leading-relaxed">{selected?.story}</Dialog.Description>
            {selected?.task && (
              <PointTask
                key={JSON.stringify([selected.pointId, selected.task.type, selected.task.question, selected.task.options])}
                task={selected.task}
                card={passport.find(card => card.pointId === selected.pointId)}
                blocked={!!pending || !!recovery} recovery={recovery}
                answering={answeringId === selected.pointId && pending === 'answer'}
                error={messages?.get(selected.pointId)} onEdit={() => setPointError(selected.pointId)}
                onAnswer={ids => void submitAnswer(selected.pointId, ids)} />
            )}
            <Dialog.Close asChild>
              <Button className="absolute top-4 right-4" size="icon" variant="ghost" aria-label="Закрыть">
                <X aria-hidden="true" />
              </Button>
            </Dialog.Close>
          </Dialog.Content>
        </Dialog.Portal>
      </Dialog.Root>
    </section>
  )
}
