import { useEffect, useRef, useState, type ReactElement } from 'react'
import { AlertDialog } from 'radix-ui'
import type { Errors } from '@/api/search'
import { Button } from '@/components/ui/button'

type Props = {
  children: ReactElement
  disabled: boolean
  onOpenChange?: (open: boolean) => void
  onRestart: () => Promise<Errors | undefined>
}

export function RestartDialog({ children, disabled, onOpenChange, onRestart }: Props) {
  const errorMessage = useRef<HTMLParagraphElement>(null)
  const [error, setError] = useState('')
  useEffect(() => { errorMessage.current?.focus() }, [error])

  async function restart() {
    setError('')
    const errors = await onRestart()
    if (errors) setError(Object.values(errors).join(' '))
  }

  return (
    <>
      {error && <p className="trip-recovery" role="alert" ref={errorMessage} tabIndex={-1}>{error}</p>}
      <AlertDialog.Root onOpenChange={onOpenChange}>
        <AlertDialog.Trigger asChild>{children}</AlertDialog.Trigger>
        <AlertDialog.Portal>
          <AlertDialog.Overlay className="fixed inset-0 bg-slate-950/70" />
          <AlertDialog.Content className="passport-dialog max-w-md">
            <AlertDialog.Title className="text-2xl font-bold">Начать новую поездку?</AlertDialog.Title>
            <AlertDialog.Description className="mt-3 leading-relaxed">
              Откроется пустая анкета. Несохраненный прогресс будет потерян.
              Если поездка сохранена в аккаунте, вы сможете восстановить ее прогресс.
              {import.meta.env.MODE !== 'game-demo' && (
                <> Перезапуск игры не отменит заказ и оплаченные услуги. Обработка заказа продолжится.</>
              )}
            </AlertDialog.Description>
            <div className="mt-6 flex flex-wrap justify-end gap-3">
              <AlertDialog.Cancel asChild>
                <Button variant="ghost" size="sm">Отмена</Button>
              </AlertDialog.Cancel>
              <AlertDialog.Action asChild>
                <Button size="sm" disabled={disabled} onClick={restart}>Начать заново</Button>
              </AlertDialog.Action>
            </div>
          </AlertDialog.Content>
        </AlertDialog.Portal>
      </AlertDialog.Root>
    </>
  )
}
