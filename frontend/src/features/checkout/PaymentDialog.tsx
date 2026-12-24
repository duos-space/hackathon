import type { ReactElement, ReactNode } from 'react'
import { CreditCard, X } from 'lucide-react'
import { Dialog } from 'radix-ui'
import { Button } from '@/components/ui/button'
import { price } from './rules'

type Props = {
  trigger: ReactElement
  description: string
  children: ReactNode
  amount?: number
  disabled: boolean
  onConfirm: () => void
  confirmLabel: string
}

export function PaymentDialog({ trigger, description, children, amount, disabled, onConfirm, confirmLabel }: Props) {
  return (
    <Dialog.Root>
      <Dialog.Trigger asChild>{trigger}</Dialog.Trigger>
      <Dialog.Portal>
        <Dialog.Overlay className="fixed inset-0 z-40 bg-slate-950/70" />
        <Dialog.Content className="fixed inset-0 z-50 m-auto grid h-fit max-h-[92dvh] w-[min(28rem,92vw)] gap-4 overflow-auto rounded-3xl bg-white p-5 text-foreground sm:p-7">
          <Dialog.Title className="pr-8 text-2xl font-bold">Тестовая оплата</Dialog.Title>
          <Dialog.Description className="text-sm leading-relaxed text-slate-600">{description}</Dialog.Description>
          <div className="grid gap-2 rounded-2xl bg-blue-50 p-4">
            {children}
            {amount !== undefined && <div className="flex flex-wrap items-center justify-between gap-2 border-t border-blue-200 pt-3">
              <span>Итого за всех</span><strong className="text-xl">{price(amount)}</strong>
            </div>}
          </div>
          <Dialog.Close asChild>
            <Button disabled={disabled} onClick={onConfirm} className="px-4 text-base">
              <CreditCard size={20} aria-hidden />{confirmLabel}
            </Button>
          </Dialog.Close>
          <Dialog.Close asChild><Button size="sm" variant="ghost">Отмена</Button></Dialog.Close>
          <Dialog.Close asChild>
            <Button aria-label="Закрыть" size="icon" variant="ghost" className="absolute top-3 right-3"><X aria-hidden /></Button>
          </Dialog.Close>
        </Dialog.Content>
      </Dialog.Portal>
    </Dialog.Root>
  )
}
