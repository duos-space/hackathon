import { useLayoutEffect, useRef, useState, type KeyboardEvent, type ReactNode } from 'react'
import { ArrowDown, ArrowUp, RotateCcw } from 'lucide-react'
import { Dialog } from 'radix-ui'
import type { Postcard, Task } from '@/api/adventure'
import { Button } from '@/components/ui/button'
import { PostcardImage } from './Passport'

type Props = {
  task: Task
  card?: Postcard
  blocked: boolean
  answering: boolean
  error?: string
  onEdit: () => void
  recovery: ReactNode
  onAnswer: (ids: string[]) => void
}

const instructions = {
  single: 'Выберите один ответ',
  multiple: 'Отметьте все верные ответы',
  order: 'Расставьте по порядку с помощью стрелок',
}

// Фокус может перейти с отправки на стрелку до отпускания клавиши.
function preventRepeatedActivation(event: KeyboardEvent<HTMLButtonElement>) {
  if (event.repeat && (event.key === 'Enter' || event.key === ' ')) event.preventDefault()
}

function OrderOptions({ options, onChange }: {
  options: Task['options']
  onChange: (options: Task['options']) => void
}) {
  const moved = useRef<HTMLButtonElement | null>(null)
  useLayoutEffect(() => {
    moved.current?.focus()
    moved.current = null
  }, [options])

  function move(index: number, offset: number, button: HTMLButtonElement) {
    const target = index + offset
    if (target < 0 || target >= options.length) return
    const ordered = [...options]
    ordered.splice(target, 0, ...ordered.splice(index, 1))
    moved.current = button
    onChange(ordered)
  }

  return (
    <ol className="grid gap-2" aria-live="polite">
      {options.map(({ id, text }, index) => (
        <li key={id} className="task-option">
          <span className="task-number" aria-hidden="true">{index + 1}</span>
          <span className="flex-1">{text}</span>
          <div className="flex">
            <Button size="icon" variant="ghost" aria-label={text + ', переместить вверх'}
              onKeyDown={preventRepeatedActivation}
              aria-disabled={index === 0} onClick={e => move(index, -1, e.currentTarget)}>
              <ArrowUp size={19} aria-hidden="true" />
            </Button>
            <Button size="icon" variant="ghost" aria-label={text + ', переместить вниз'}
              onKeyDown={preventRepeatedActivation}
              aria-disabled={index === options.length - 1} onClick={e => move(index, 1, e.currentTarget)}>
              <ArrowDown size={19} aria-hidden="true" />
            </Button>
          </div>
        </li>
      ))}
    </ol>
  )
}

export function PointTask({ task, card, blocked, answering, error, onEdit, recovery, onAnswer }: Props) {
  const { type, question, options, attempts, result } = task
  const [selection, setSelection] = useState(() => type === 'order' ? options : [])
  const lastSubmit = useRef(-Infinity)
  const controls = useRef<HTMLFieldSetElement>(null)
  const submitted = useRef<{ button: HTMLButtonElement; attempts: number } | null>(null)

  useLayoutEffect(() => {
    const request = submitted.current
    if (!request || answering) return
    if (recovery || card) {
      submitted.current = null
      return
    }
    if (!error && attempts === request.attempts) return
    submitted.current = null
    const active = document.activeElement
    if (active !== document.body && active !== request.button && active !== controls.current?.closest('[role="dialog"]')) return
    controls.current?.querySelector<HTMLElement>('input:checked, button[aria-disabled="false"]')?.focus()
  }, [answering, attempts, card, error, recovery])

  function change(next: Task['options']) {
    lastSubmit.current = -Infinity
    if (error) onEdit()
    setSelection(next)
  }

  function submit(button: HTMLButtonElement) {
    if (blocked || !selection.length) return
    // Клавиатура и сенсорный ввод могут прислать два click с detail = 0.
    const now = performance.now()
    if (now - lastSubmit.current < 400) return
    lastSubmit.current = now
    submitted.current = { button, attempts }
    onAnswer(selection.map(option => option.id))
  }

  return (
    <div className="mt-5 border-t border-slate-200 pt-4">
      <div className="mb-2 flex flex-wrap items-center justify-between gap-2 text-sm font-semibold">
        <span className="text-blue-800">Задание</span>
        <span className="text-slate-600">Попыток: {attempts}</span>
      </div>
      <fieldset ref={controls} disabled={blocked} className="min-w-0">
        <legend className="text-lg leading-tight font-bold">{question}</legend>
        {!card && (
          <>
            <p className="mt-1 mb-3 text-sm text-slate-600">{instructions[type]}</p>
            {type === 'order' ? (
              <OrderOptions options={selection} onChange={change} />
            ) : (
              <div className="grid gap-2">
                {options.map(option => (
                  <label key={option.id} className="task-option">
                    <input type={type === 'single' ? 'radio' : 'checkbox'} name="answer" value={option.id}
                      checked={selection.some(item => item.id === option.id)}
                      onChange={event => change(type === 'single' ? [option] :
                        event.target.checked ? [...selection, option] : selection.filter(item => item.id !== option.id))} />
                    {option.text}
                  </label>
                ))}
              </div>
            )}
          </>
        )}
      </fieldset>
      <div role="status">
        {card ? (
          <div className="mt-4 flex items-center gap-3 rounded-2xl bg-emerald-50 p-3 text-emerald-900 sm:gap-4">
            <div className="w-2/5 shrink-0 overflow-hidden rounded-lg shadow-sm">
              <PostcardImage key={card.imagePath} path={card.imagePath} />
            </div>
            <div>
              <strong className="block leading-tight">Верно! Открытка в паспорте</strong>
              <p className="mt-1 text-sm">{card.title}</p>
            </div>
          </div>
        ) : result === 'incorrect' && !error && !recovery && !answering && (
          <p className="mt-3 flex items-center gap-2 text-sm font-medium text-amber-900">
            <RotateCcw size={16} className="shrink-0" aria-hidden="true" />
            Пока неверно. Попробуйте еще раз.
          </p>
        )}
      </div>
      {error && !recovery && <p role="alert" className="mt-3 text-sm text-red-800">Ошибка формата. {error}</p>}
      {recovery}
      <div className="mt-5 flex flex-wrap gap-2">
        {!card && (
          <Button size="sm" disabled={blocked || !selection.length} className="grow"
            onKeyDown={preventRepeatedActivation}
            onClick={event => { if (event.detail < 2) submit(event.currentTarget) }}>
            {answering ? 'Проверяем ответ…' : 'Проверить ответ'}
          </Button>
        )}
        <Dialog.Close asChild>
          <Button size="sm" variant={card ? 'default' : 'ghost'} className="grow">К маршруту</Button>
        </Dialog.Close>
      </div>
    </div>
  )
}
