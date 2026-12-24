import { useLayoutEffect, useRef, useState, type ReactElement, type ReactNode } from 'react'
import { ArrowLeft, ArrowRight, X } from 'lucide-react'
import { Dialog } from 'radix-ui'
import type { Task } from '@/api/adventure'
import { Button } from '@/components/ui/button'
import { windowViews } from './windowViews'
import './trip.css'

type StoryProps = {
  name: string
  story: string
  recovery?: ReactNode
  attempts?: number
  children: ReactNode | ((active: boolean) => ReactNode)
}

export function StorySteps({ name, story, children, recovery, attempts }: StoryProps) {
  const [quiz, setQuiz] = useState(false)
  const title = useRef<HTMLHeadingElement>(null)
  useLayoutEffect(() => { title.current?.focus() }, [quiz])
  const view = windowViews.get(name)

  return (
    <>
      <Dialog.Title className="pr-10 text-xl font-bold sm:text-2xl" tabIndex={-1} ref={title}>
        {quiz && 'Задание · '}{name}
      </Dialog.Title>
      {quiz ? (
        <div className="my-2 flex flex-wrap items-center justify-between gap-2">
          <Button variant="ghost" size="sm" className="-ml-3 text-blue-800" onClick={() => setQuiz(false)}>
            <ArrowLeft size={18} aria-hidden="true" />К истории
          </Button>
          {attempts !== undefined && <span className="text-sm font-semibold text-slate-600">Попыток: {attempts}</span>}
        </div>
      ) : (
        <>
          <Dialog.Description className="mt-3 leading-relaxed">{story}</Dialog.Description>
          {view && <p className="mt-4 rounded-2xl bg-blue-50 p-4 text-sm leading-relaxed">
            <strong className="mb-1 block text-blue-800">За окном</strong>{view}
          </p>}
          {recovery}
          <div className="mt-5 flex flex-wrap gap-2">
            <Button size="sm" className="grow" onClick={() => setQuiz(true)}>
              К заданию<ArrowRight size={18} aria-hidden="true" />
            </Button>
            <Dialog.Close asChild>
              <Button size="sm" variant="ghost" className="grow">К маршруту</Button>
            </Dialog.Close>
          </div>
        </>
      )}
      {typeof children === 'function' ? children(quiz) : quiz && children}
      <Dialog.Close asChild>
        <Button className="absolute top-4 right-4" size="icon" variant="ghost" aria-label="Закрыть">
          <X aria-hidden="true" />
        </Button>
      </Dialog.Close>
    </>
  )
}

const results = { correct: 'Верно', incorrect: 'Неверно', unanswered: 'Нет ответа' }

export function SavedStory({ name, story, task, trigger, children }: {
  name: string; story: string; task: Task; trigger: ReactElement; children?: ReactNode
}) {
  const [open, setOpen] = useState(false)
  const panel = useRef<HTMLDivElement>(null)
  useLayoutEffect(() => {
    if (!open) return
    // До регистрации вложенного окна в Radix Escape может закрыть весь кабинет.
    function onEscape(event: KeyboardEvent) {
      if (event.key !== 'Escape' || event.isComposing || event.defaultPrevented ||
          !(event.target instanceof Node) || !panel.current?.contains(event.target)) return
      event.preventDefault()
      setOpen(false)
    }
    window.addEventListener('keydown', onEscape, true)
    return () => window.removeEventListener('keydown', onEscape, true)
  }, [open])

  return (
    <Dialog.Root open={open} onOpenChange={setOpen}>
      <Dialog.Trigger asChild>{trigger}</Dialog.Trigger>
      <Dialog.Portal>
        <Dialog.Overlay className="fixed inset-0 z-50 bg-slate-950/70" />
        <Dialog.Content ref={panel} className="journey-story z-50">
          <StorySteps name={name} story={story}>
            <Dialog.Description className="mt-2 text-lg font-bold">{task.question}</Dialog.Description>
            <ul className="my-3 list-disc pl-5">{task.options.map(o => <li key={o.id}>{o.text}</li>)}</ul>
            <p className="text-sm text-slate-600">{results[task.result]} · Попыток {task.attempts}</p>
            {children}
            <Dialog.Close asChild>
              <Button className="mt-5" size="sm">К маршруту</Button>
            </Dialog.Close>
          </StorySteps>
        </Dialog.Content>
      </Dialog.Portal>
    </Dialog.Root>
  )
}
