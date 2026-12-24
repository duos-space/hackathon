import { createPortal } from 'react-dom'
import { useRef, useState, type ReactNode, type RefObject } from 'react'
import { CircleHelp, TrainFront, X } from 'lucide-react'
import { Dialog } from 'radix-ui'
import { Button } from '@/components/ui/button'
import { WinterBackground } from './WinterBackground'

function AboutGame({ main, onOpenChange, children }: {
  children?: ReactNode
  main: RefObject<HTMLElement | null>
  onOpenChange?: (open: boolean) => void
}) {
  const initialHeading = useRef<HTMLHeadingElement | null>(null)
  const pageHeading = () => main.current?.querySelector<HTMLHeadingElement>('h1[tabindex="-1"]') ?? null

  return (
    <Dialog.Root onOpenChange={onOpenChange}>
      <Dialog.Trigger asChild>
        <Button variant="outline" size="sm" className="shrink-0 gap-2 bg-[#142451] px-3 sm:px-5">
          <CircleHelp size={19} aria-hidden="true" />
          <span className="max-sm:sr-only">Об игре</span>
        </Button>
      </Dialog.Trigger>
      <Dialog.Portal>
        <Dialog.Overlay className="fixed inset-0 bg-slate-950/65" />
        <Dialog.Content
          onOpenAutoFocus={() => { initialHeading.current = pageHeading() }}
          onCloseAutoFocus={event => {
            const heading = pageHeading()
            const previous = initialHeading.current
            initialHeading.current = null
            if (heading && heading !== previous) {
              event.preventDefault()
              heading.focus()
            }
          }}
          className="fixed inset-0 m-auto h-fit max-h-[90dvh] w-[min(28rem,90vw)] overflow-auto rounded-3xl bg-white p-6 text-foreground sm:p-8">
          <Dialog.Title className="pr-10 text-3xl font-bold">Как играть</Dialog.Title>
          <Dialog.Description className="mt-4 leading-relaxed">
            Выберите даты и бюджет. Настроение можно указать по желанию. Откройте один из конвертов,
            чтобы узнать, куда отправится ваш поезд.
          </Dialog.Description>
          <p className="mt-3 leading-relaxed">
            На остановках читайте истории и выполняйте задания. За каждый верный
            ответ вы получите открытку в паспорт путешественника.
          </p>
          <p className="mt-4 text-sm text-slate-600">
            Поездка виртуальная. Цены, расписание и движение поезда смоделированы.
          </p>
          {children}
          <Dialog.Close asChild>
            <Button variant="ghost" size="icon" className="absolute top-4 right-4" aria-label="Закрыть">
              <X aria-hidden="true" />
            </Button>
          </Dialog.Close>
        </Dialog.Content>
      </Dialog.Portal>
    </Dialog.Root>
  )
}

type Props = { children: ReactNode; account: ReactNode; showBackground: boolean; onAboutChange?: (open: boolean) => void }

export function AppShell({ children, account, showBackground, onAboutChange }: Props) {
  const main = useRef<HTMLElement>(null)
  const [controls, setControls] = useState<HTMLDivElement | null>(null)
  return (
    <div className="flex min-h-svh flex-col">
      <header className="flex items-center justify-between gap-2 px-4 py-4 max-[24rem]:px-2 sm:px-[5vw] sm:py-[clamp(1rem,3svh,1.375rem)]">
        <a href="/" aria-label="Туту Приключение, на главную" className="flex items-center gap-2.5 rounded-xl text-base leading-tight font-bold tracking-tight max-[24rem]:gap-1.5 max-[24rem]:text-sm sm:gap-3 sm:text-2xl">
          <span className="grid size-9 shrink-0 place-items-center rounded-xl bg-primary text-primary-foreground sm:size-11">
            <TrainFront className="size-6 sm:size-7" strokeWidth={2.3} aria-hidden="true" />
          </span>
          Туту Приключение
        </a>
        <div className="flex shrink-0 items-center gap-2">
          <AboutGame main={main} onOpenChange={onAboutChange}>
            <div ref={setControls} />
          </AboutGame>
          {showBackground && <WinterBackground>{button => controls && createPortal(button, controls)}</WinterBackground>}
          {account}
        </div>
      </header>
      <main ref={main} className="flex flex-1 flex-col">
        {children}
      </main>
    </div>
  )
}
