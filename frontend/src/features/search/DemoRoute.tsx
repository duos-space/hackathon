import { useLayoutEffect, useRef, useState, type ReactNode } from 'react'
import { Button } from '@/components/ui/button'

type Props = {
  children: ReactNode
  blocked: boolean
  starting: boolean
  onStart: () => void
}

export function DemoRoute({ children, blocked, starting, onStart }: Props) {
  const preview = useRef<HTMLDivElement>(null)
  const [ready, setReady] = useState(false)

  useLayoutEffect(() => {
    let mounted = true
    // Учитываем и задержку CSS. При восстановлении и reduced motion анимации нет.
    const animations = preview.current?.getAnimations?.({ subtree: true }) ?? []
    const reveal = animations.filter(a => 'animationName' in a && a.animationName === 'show-ticket')
    // Смена настройки движения отменяет анимацию и сразу показывает маршрут.
    void Promise.allSettled(reveal.map(a => a.finished)).then(() => {
      if (mounted) setReady(true)
    })
    return () => { mounted = false }
  }, [])

  return (
    <>
      <div ref={preview}>{children}</div>
      <div className="mx-auto mt-5 max-w-xl rounded-3xl bg-[#0a2053]/95 p-5 text-center text-white">
        <p id="demo-start-info" className="mb-3 text-sm text-blue-100">
          Это демо игры. Истории и задания откроются в пути. Билеты и посадка не нужны.
        </p>
        <Button type="button" disabled={!ready || blocked || starting} aria-describedby="demo-start-info"
          onClick={onStart}>
          {starting ? 'Начинаем путешествие…' : 'Начать путешествие'}
        </Button>
      </div>
    </>
  )
}
