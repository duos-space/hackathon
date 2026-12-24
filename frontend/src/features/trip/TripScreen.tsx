import { useEffect, useEffectEvent, useLayoutEffect, useRef, useState, type ReactNode, type RefObject } from 'react'
import { BookOpen, ChevronRight, FastForward, LockKeyhole, MailCheck, MapPin, Pause,
  Play, SkipForward } from 'lucide-react'
import { Dialog } from 'radix-ui'
import type { Journey } from '@/api/adventure'
import type { Geometry } from '@/api/tripEvents'
import type { Pending } from '@/api/client'
import type { Errors } from '@/api/search'
import { Button } from '@/components/ui/button'
import { RouteMap } from './RouteMap'
import { PointTask } from './PointTask'
import { StorySteps } from './Story'
import { PassportDialog } from './Passport'
import './trip.css'

type Props = {
  geometry?: Geometry
  positionTime?: string
  page: Extract<Journey, { stage: 'travelling' }>
  readVersion: number
  paused: boolean
  pending: Pending
  recovery: ReactNode
  onAnswer: (pointId: string, answerIds: string[]) => Promise<Errors | undefined>
  recoveryRef: RefObject<HTMLElement | null>
  onAdvance: () => Promise<Errors | undefined>
  onFinish: () => Promise<Errors | undefined>
}

const speeds = [
  { label: 'Обычная скорость', value: 1 },
  { label: 'Ускоренная скорость', value: 3 },
]
const intervalSeconds = 15
const doubleClickMs = 400

export function TripScreen({ page, geometry, positionTime, readVersion, paused, pending, recovery, recoveryRef, onAnswer, onAdvance, onFinish }: Props) {
  const { route, position, passport } = page
  const { points } = route
  const arrived = position === points.length
  const currentStop = points[position - 1]
  const storyIsPrimary = currentStop && !passport.some(card => card.pointId === currentStop.pointId)
  const finishing = pending === 'finish'
  const heading = useRef<HTMLHeadingElement>(null)
  const finishButton = useRef<HTMLButtonElement>(null)
  const stepFocused = useRef(false)
  const lastStory = useRef<HTMLButtonElement>(null)
  const opener = useRef<HTMLElement | null>(null)
  const lastStep = useRef(-Infinity)
  const [passportOpen, setPassportOpen] = useState(false)
  const [speed, setSpeed] = useState(1)
  const [running, setRunning] = useState(false)
  const [stepError, setStepError] = useState<{ revision: number; message: string }>()
  const [finishError, setFinishError] = useState<{ page: Props['page']; message: string }>()
  const error = !recovery && finishError?.page === page ? finishError.message : undefined
  const [selectedId, setSelectedId] = useState<string>()
  const selected = points.find((point, i) => i < position && point.pointId === selectedId)
  const task = selected?.task
  const [answeringId, setAnsweringId] = useState<string>()
  const [errors, setErrors] = useState(() => ({ readVersion, messages: new Map<string, string>() }))
  const messages = errors.readVersion === readVersion ? errors.messages : undefined
  const blocked = paused || !!selected || passportOpen || arrived
  const playing = running && !blocked

  if (arrived && running) setRunning(false)

  useLayoutEffect(() => {
    const title = heading.current
    if (!title || title.closest('[aria-hidden="true"], [inert]')) return
    title.focus({ preventScroll: true })
    if (window.scrollY || window.scrollX) window.scrollTo(0, 0)
  }, [])

  useEffect(() => {
    if (arrived && error) finishButton.current?.focus()
  }, [arrived, error])

  useLayoutEffect(() => {
    // Защита от повторного нажатия начинается при появлении кнопки финиша.
    if (arrived && lastStep.current !== -Infinity) lastStep.current = performance.now()
  }, [arrived])

  useEffect(() => {
    if (arrived && stepFocused.current) lastStory.current?.focus()
  }, [arrived])

  async function advance() {
    // Клиент блокирует параллельные команды. Здесь защищаем и от двух
    // последовательных событий, если первый ответ пришел почти мгновенно.
    const now = performance.now()
    if (blocked || document.hidden || now - lastStep.current < doubleClickMs) return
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
    if (arrived) setFinishError(undefined)
    opener.current = trigger
    setSelectedId(pointId)
  }

  async function finish() {
    setFinishError(undefined)
    const rejected = await onFinish()
    if (rejected) setFinishError({ page, message: Object.values(rejected).join(' ') })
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
    paused || selected || passportOpen ? 'Движение приостановлено' : running ? 'В пути' :
    position ? 'На паузе' : 'На старте'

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
        <PassportDialog page={page} onOpenChange={setPassportOpen} />
      </div>
      {!recovery && stepError?.revision === page.revision && <p className="trip-recovery" role="alert">{stepError.message}</p>}
      <div className="journey-layout">
        <div className="journey-board">
          <RouteMap points={points} geometry={geometry} position={position} disabled={finishing} onSelect={openStory} />
          <div className="journey-current">
            {!arrived && <div aria-live="polite">
              {currentStop ? (
                <Button size="sm" variant={storyIsPrimary ? 'default' : 'outline'} aria-haspopup="dialog"
                  onClick={event => openStory(currentStop.pointId, event.currentTarget)}>
                  <BookOpen size={18} aria-hidden="true" />Открыть историю · {currentStop.name}
                </Button>
              ) : (
                <p className="flex min-h-11 items-center gap-2 text-sm font-semibold sm:text-base">
                  <BookOpen size={18} aria-hidden="true" />Первая история · {points[0]!.name}
                </p>
              )}
            </div>}
            {positionTime && <p className="journey-time">
              {recovery ? 'Последняя позиция' : 'Позиция подтверждена'}{' '}
              <time dateTime={positionTime}>{new Date(positionTime).toLocaleString('ru-RU')}</time>
            </p>}
          </div>
          {arrived ? (
            <div className="journey-arrival">
              <p role="status" className="w-full text-sm font-normal text-blue-100">
                <span>Все истории открыты</span>.{' '}
                {passport.length === points.length ? 'Все открытки собраны.' :
                  'Можно вернуться к заданиям. После завершения изменить результат нельзя.'}
              </p>
              {error && <p id="finish-error" className="w-full text-amber-200" role="alert">{error}</p>}
              <Button ref={lastStory} size="sm" variant="outline" disabled={finishing}
                onClick={event => openStory(points[position - 1]!.pointId, event.currentTarget)}>
                <BookOpen size={19} aria-hidden="true" />Последняя история
              </Button>
              <Button size="sm" ref={finishButton} aria-describedby={error ? 'finish-error' : undefined}
                disabled={!!pending || !!recovery} onClick={event => {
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
                <Button variant={storyIsPrimary ? 'outline' : 'default'} disabled={blocked} onClick={() => setRunning(!running)}>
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
              const earned = passport.some(card => card.pointId === pointId)
              return (
                <li key={pointId}>
                  <button className="journey-stop" disabled={closed || finishing} aria-current={current ? 'step' : undefined}
                    onClick={event => openStory(pointId, event.currentTarget)}>
                    <span className="stop-number" aria-hidden="true">{i + 1}</span>
                    <span>
                      <strong>{name}</strong>
                      <small>
                        {closed ? 'Закрыта' : <>
                          <span className="sr-only">{current ? 'Текущая остановка' : 'Пройдена'}. </span>
                          {earned
                            ? <span className="inline-flex items-center gap-1 font-medium text-emerald-800">
                                <MailCheck size={15} aria-hidden="true" />Открытка получена
                              </span>
                            : 'Открыть историю и задание'}
                        </>}
                      </small>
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
            {task && selected.story && (
              <StorySteps key={selected.pointId} name={selected.name} story={selected.story} recovery={recovery} attempts={task.attempts}>
                {active => <PointTask active={active}
                  key={JSON.stringify([task.type, task.question, task.options])}
                  task={task}
                  card={passport.find(card => card.pointId === selected.pointId)}
                  blocked={!!pending || !!recovery} recovery={recovery}
                  answering={answeringId === selected.pointId && pending === 'answer'}
                  error={messages?.get(selected.pointId)} onEdit={() => setPointError(selected.pointId)}
                  onAnswer={ids => void submitAnswer(selected.pointId, ids)} />}
              </StorySteps>
            )}
          </Dialog.Content>
        </Dialog.Portal>
      </Dialog.Root>
    </section>
  )
}
