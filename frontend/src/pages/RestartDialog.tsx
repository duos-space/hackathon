import { RotateCcw } from 'lucide-react'
import { AlertDialog } from 'radix-ui'
import { Button } from '@/components/ui/button'

type Props = {
  disabled: boolean
  onConfirm: () => void
}

export function RestartDialog({ disabled, onConfirm }: Props) {
  return (
    <AlertDialog.Root>
      <AlertDialog.Trigger asChild>
        <Button variant="outline" size="sm" className="gap-2 px-3 sm:px-5" disabled={disabled}>
          <RotateCcw size={18} aria-hidden="true" />
          <span className="max-[42rem]:sr-only">Начать заново</span>
        </Button>
      </AlertDialog.Trigger>
      <AlertDialog.Portal>
        <AlertDialog.Overlay className="fixed inset-0 bg-slate-950/70" />
        <AlertDialog.Content className="fixed inset-0 m-auto h-fit max-h-[90dvh] w-[min(28rem,90vw)] overflow-auto rounded-3xl bg-white p-6 text-foreground sm:p-8">
          <AlertDialog.Title className="text-2xl font-bold tracking-tight">
            Начать поездку заново?
          </AlertDialog.Title>
          <AlertDialog.Description className="mt-3 leading-relaxed">
            Условия поиска, маршрут и собранные открытки будут удалены. Вернуть эту поездку не получится.
            Перезапуск игры не отменит заказ и оплаченные услуги. Обработка заказа продолжится.
          </AlertDialog.Description>
          <div className="mt-6 flex flex-wrap justify-end gap-3">
            <AlertDialog.Cancel asChild>
              <Button variant="ghost" size="sm" className="focus-visible:outline-blue-800">Отмена</Button>
            </AlertDialog.Cancel>
            <AlertDialog.Action asChild>
              <Button size="sm" onClick={onConfirm} disabled={disabled}>Начать заново</Button>
            </AlertDialog.Action>
          </div>
        </AlertDialog.Content>
      </AlertDialog.Portal>
    </AlertDialog.Root>
  )
}
