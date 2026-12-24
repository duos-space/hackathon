import { price } from '@/features/checkout/rules'
import type { QueueItem } from './tripData'

const refundStatuses = { pending: 'В обработке', checking: 'Проверяем', failed: 'Ошибка возврата', confirmed: 'Возвращен' }
const paymentReasons = {
  release_unknown: 'Снятие брони не подтверждено',
  unknown_operation: 'Срок повтора истек без идентификатора платежа у провайдера',
  payment_unconfirmed: 'Провайдер не подтвердил оплату',
}

export function CaseDetails({ item }: { item: QueueItem }) {
  if ('serviceId' in item) return <>
    <p>Услуга {item.serviceId} · До {new Date(item.deadline).toLocaleString('ru-RU')} по местному времени</p>
    <p>Попыток оформления {item.attempts.length}</p>
  </>
  if ('payment' in item) return <>
    <p>Платеж {item.payment.paymentId}</p>
    <p>{paymentReasons[item.payment.reason]}</p>
  </>
  const { refund } = item
  return <>
    <p>Платеж {refund.paymentId} · Возврат {refund.refundId}</p>
    <p>Услуги {refund.serviceIds.join(', ')}</p>
    <strong>{price(refund.amountKopecks)} · {refundStatuses[refund.status]}</strong>
  </>
}
