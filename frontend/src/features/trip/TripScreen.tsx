import { useEffect, useEffectEvent, useLayoutEffect, useRef, useState, type ReactNode } from 'react'
import { BookOpen, Check, ChevronRight, FastForward, LockKeyhole, MapPin, Pause,
  Play, SkipForward, X } from 'lucide-react'
import { Dialog } from 'radix-ui'
import type { Journey } from '@/api/adventure'
import type { Pending } from '@/api/client'
import type { Errors } from '@/api/search'
import { Button } from '@/components/ui/button'
import { RouteMap } from './RouteMap'
import { PointTask } from './PointTask'
import { PassportDialog } from './Passport'
import './trip.css'

type Props = {
  page: Extract<Journey, { stage: 'travelling' }>
  paused: boolean
  pending: Pending
  recovery: ReactNode
  onAnswer: (pointId: string, answerIds: string[]) => Promise<Errors | undefined>
  onAdvance: () => Promise<Errors | undefined>
  onFinish: () => Promise<Errors | undefined>
}

const speeds = [
  { label: 'Обычная скорость', value: 1 },
  { label: 'Ускоренная скорость', value: 3 },
]
const intervalSeconds = 15
const doubleClickMs = 400

export function TripScreen({ page, paused, pending, recovery, onAnswer, onAdvance, onFinish }: Props) {
  const { route, position, passport } = page
  const { points } = route
  const arrived = position === points.length
  const finishing = pending === 'finish'
  const heading = useRef<HTMLHeadingElement>(null)
  const opener = useRef<HTMLElement | null>(null)
  const lastStep = useRef(-Infinity)
  const [previousPosition, setPreviousPosition] = useState(position)
  const [speed, setSpeed] = useState(1)
  const [running, setRunning] = useState(false)
  const [passportOpen, setPassportOpen] = useState(false)
  const [error, setError] = useState('')
  const [selectedId, setSelectedId] = useState<string>()
  const selected = points.find((point, i) => i < position && point.pointId === selectedId)
  const blocked = paused || !!selected || passportOpen || arrived
  const playing = running && !blocked

  if (position !== previousPosition) {
    setPreviousPosition(position)
    if (arrived || position < previousPosition) setRunning(false)
    // GET может вернуть начало другой поездки с теми же точками.
    if (position < previousPosition) {
      setSelectedId(undefined)
      setError('')
    }
  }

  useEffect(() => { heading.current?.focus({ preventScroll: true }) }, [])

  useLayoutEffect(() => {
    // Защита от повторного нажатия начинается при появлении кнопки финиша.
    if (arrived && lastStep.current !== -Infinity) lastStep.current = performance.now()
  }, [arrived])

  async function advance() {
    // Клиент блокирует параллельные команды. Здесь защищаем и от двух
    // последовательных событий, если первый ответ пришел почти мгновенно.
    const now = performance.now()
    if (blocked || document.hidden || now - lastStep.current < doubleClickMs) return
    lastStep.current = now
    setError('')
    const errors = await onAdvance()
    if (errors) {
      setError(Object.values(errors).join(' '))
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
    setError('')
    opener.current = trigger
    setSelectedId(pointId)
  }

  async function finish() {
    setError('')
    const errors = await onFinish()
    if (errors) setError(Object.values(errors).join(' '))
  }

  const status = pending === 'advance' ? 'Едем дальше…' :
    paused || selected || passportOpen ? 'Движение приостановлено' : running ? 'В пути' :
    position ? 'На паузе' : 'На старте'

  return (
    <section className="journey" aria-labelledby="journey-heading">
      {!selected && recovery}
      <div className="journey-title">
        <h1 tabIndex={-1} ref={heading} id="journey-heading">{arrived ? 'Поезд прибыл' : 'Поездка идет'}</h1>
        <div className="journey-city"><MapPin aria-hidden="true" />{route.destination}</div>
        <PassportDialog page={page} onOpenChange={setPassportOpen} />
      </div>
      {error && <p className="trip-recovery" role="alert">{error}</p>}
      <div className="journey-layout">
        <div className="journey-board">
          <RouteMap points={points} position={position} disabled={finishing} onSelect={openStory} />
          {arrived ? (
            <div className="journey-arrival">
              <p role="status" className="w-full text-sm font-normal text-blue-100">
                {passport.length === points.length ? 'Все открытки собраны.' :
                  'Можно вернуться к заданиям. После завершения изменить результат нельзя.'}
              </p>
              <Button size="sm" variant="outline" disabled={finishing}
                onClick={event => openStory(points[position - 1]!.pointId, event.currentTarget)}>
                <BookOpen size={19} aria-hidden="true" />Последняя история
              </Button>
              <Button size="sm" disabled={!!pending || !!recovery} onClick={event => {
                // Второй клик по «Дальше» может попасть на новую кнопку. Клавиатура дает detail=0.
                if (event.detail === 0 || (event.detail === 1 && performance.now() - lastStep.current >= doubleClickMs)) {
                  void finish()
                }
              }}>
                {finishing ? 'Завершаем поездку…' : 'Завершить поездку'}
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
                <Button variant="outline" disabled={blocked}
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
                  <button className="journey-stop" disabled={closed || finishing} aria-current={current ? 'step' : undefined}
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
            opener.current?.focus()
          }}>
            <Dialog.Title className="pr-10 text-2xl font-bold">{selected?.name}</Dialog.Title>
            <Dialog.Description className="mt-3 leading-relaxed">{selected?.story}</Dialog.Description>
            {selected?.task && (
              <PointTask
                key={JSON.stringify([selected.pointId, selected.task.type, selected.task.question, selected.task.options])}
                task={selected.task}
                card={passport.find(card => card.pointId === selected.pointId)}
                pending={pending} recovery={recovery}
                onAnswer={ids => onAnswer(selected.pointId, ids)} />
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
