import { useEffect, useLayoutEffect, useRef, useState, type ReactNode } from 'react'
import { CheckoutError, readItinerary, type Selection } from '@/api/checkout'
import type { Itinerary } from '@/api/order'
import { PaymentDialog } from '@/features/checkout/PaymentDialog'
import { Button } from '@/components/ui/button'

type Props = {
  selection: Selection
  signedIn: boolean
  children: ReactNode
  blocked: boolean
  starting: boolean
  onBack: () => void
  onStart: () => void
}

export function DemoRoute({ children, blocked, starting, onBack, onStart, selection, signedIn }: Props) {
  const { revision, generation, destination } = selection
  const [plan, setPlan] = useState<Itinerary | 'legacy' | 'failed'>()
  const [attempt, setAttempt] = useState(0)
  useEffect(() => {
    const controller = new AbortController()
    const { signal } = controller
    void readItinerary({ revision, generation, destination }, signal).then(route => {
      if (!signal.aborted) setPlan(route)
    }).catch(error => {
      if (signal.aborted) return
      setPlan(error instanceof CheckoutError && error.code === 'action_unavailable' ? 'legacy' : 'failed')
    })
    return () => controller.abort()
  }, [generation, revision, destination, attempt])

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

  const disabled = !ready || blocked || starting
  return (
    <>
      <div ref={preview}>{children}</div>
      <div className="mx-auto mt-5 max-w-xl space-y-3 rounded-3xl bg-[#0a2053]/95 p-5 text-center text-white">
        <p className="text-sm text-blue-100">
          {signedIn ? 'Поездка и открытки сохранятся в аккаунте.' : 'Войдите до начала поездки, чтобы сохранить открытки в аккаунте.'}
        </p>
        {plan === 'legacy' ? (
          <Button disabled={disabled} onClick={onStart}>Начать путешествие</Button>
        ) : plan === 'failed' ? (
          <>
            <p role="alert">Не удалось получить стоимость поездки.</p>
            <Button size="sm" disabled={blocked} onClick={() => { setPlan(undefined); setAttempt(n => n + 1) }}>
              Повторить расчет
            </Button>
          </>
        ) : (
          <PaymentDialog
            trigger={<Button disabled={disabled || !plan} className="px-4 text-base">
              {starting ? 'Начинаем путешествие…' : 'Перейти к тестовой оплате'}
            </Button>}
            description="Это демонстрация. Деньги не спишутся, билеты и брони не оформляются."
            amount={plan?.totalKopecks} disabled={disabled || !plan} onConfirm={onStart}
            confirmLabel="Оплатить и начать игру">
            <strong className="text-lg">{plan?.legs[0]?.from} - {destination}</strong>
            <p>Взрослых {plan?.adults} · детей {plan?.children}</p>
            <p>Проживание · {plan?.hotel}</p>
            <p className="text-sm text-blue-900">Тестовая карта · без списания</p>
          </PaymentDialog>
        )}
        {plan !== 'legacy' && <div>
          <Button variant="outline" size="sm" disabled={disabled} onClick={onBack}>
            Назад к конвертам
          </Button>
        </div>}
      </div>
    </>
  )
}
