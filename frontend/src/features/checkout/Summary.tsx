import { useEffect, useState } from 'react'
import { editableOrder, type Itinerary, type Order } from '@/api/order'
import { PaymentDialog } from './PaymentDialog'
import { Button } from '@/components/ui/button'
import { canPay, canStart, date, deadline, price, resumePaymentUrl } from './rules'

const statuses = {
  draft: 'Выберите пассажиров', reserved: 'Проверьте расчет', paying: 'Оплата', issuing: 'Оформляем услуги',
  partial: 'Часть услуг готова', complete: 'Заказ оформлен', cancelling: 'Отменяем услуги', cancelled: 'Оформление отменено',
}
const payments = {
  pending: 'Ожидаем оплату', checking: 'Проверяем оплату', failed: 'Оплата отклонена',
  confirmed: 'Оплата подтверждена', refund_pending: 'Возврат в обработке',
  partially_refunded: 'Частичный возврат', refunded: 'Оплата возвращена',
}
const refunds = { pending: 'В обработке', checking: 'Проверяем', failed: 'Ошибка возврата', confirmed: 'Возвращен' }
const reasons = {
  boarding_closed: 'Посадка еще не открыта', game_ticket_invalid: 'Нужен действующий билет на игровой поезд',
  service_pending: 'Ожидаем подтверждения услуг', verification_failed: 'Проверка документов не пройдена',
  already_started: 'Поездка уже началась',
}

type Props = { disabled: boolean; order: Order; route: Itinerary; onPay: () => void; onResume: () => void; onStart: () => void; onDiscard?: () => void }

export function Summary({ disabled, order, route, onPay, onResume, onStart, onDiscard }: Props) {
  const { quote, payment, readiness } = order
  const [accepted, setAccepted] = useState(false)
  const [now, setNow] = useState(Date.now)
  const until = deadline(order)
  const editable = editableOrder(order)
  const needsRefresh = payment && (order.status === 'draft' || quote.version <= payment.quoteVersion)
  useEffect(() => {
    if (!(until > now)) return
    const timer = window.setTimeout(() => setNow(Date.now()), Math.min(until - Date.now(), 2147483647))
    return () => window.clearTimeout(timer)
  }, [until, now])
  return (
    <section className="order-panel" aria-live="polite">
      <p>Заказ № {order.orderId}</p>
      <h2>{order.status === 'paying' && payment?.status === 'confirmed'
        ? 'Проверяем брони перед выпиской' : statuses[order.status]}</h2>
      {editable && needsRefresh && (
        <p className="order-note"><strong>{payments.failed}</strong>. Для повторной оплаты обновите все брони и подтвердите новый расчет.</p>
      )}
      {editable && !needsRefresh && order.status === 'reserved' && <>
        {quote.changes.map((change, i) => <p className="order-note" key={i}>{change}</p>)}
        {route.totalKopecks !== quote.totalKopecks && <p>При выборе {price(route.totalKopecks)}</p>}
        {quote.validUntil && <p>Расчет действует до {date(quote.validUntil)}</p>}
        {onDiscard ? <>
          <p className="order-note">Вы изменили данные пассажиров. Для оплаты обновите все брони или сбросьте правки.</p>
          <Button size="sm" variant="outline" onClick={onDiscard}>Сбросить правки</Button>
        </> : canPay(order, route, now) ? <>
          <label><input type="checkbox" checked={accepted} onChange={event => setAccepted(event.target.checked)} />
            Подтверждаю условия и сумму {price(quote.totalKopecks)} по расчету № {quote.version}</label>
          <PaymentDialog trigger={<Button disabled={disabled || !accepted}>Перейти к тестовой оплате</Button>}
            disabled={disabled || !accepted} amount={quote.totalKopecks} onConfirm={onPay}
            description="Форма откроется на сайте провайдера. Используйте только тестовую карту."
            confirmLabel="Продолжить у провайдера">
            <strong className="break-all">Заказ № {order.orderId}</strong>
            <p>Расчет № {quote.version}</p>
          </PaymentDialog>
        </> : <p className="order-note">Бронь истекла или состав и сумма не подтверждены. Обновите все брони.</p>}
      </>}
      {payment && !editable && <>
        <strong>{payments[payment.status]}</strong>
        {payment.status === 'pending' && (resumePaymentUrl(order, route, now)
          ? <Button onClick={onResume}>Продолжить тестовую оплату</Button>
          : <p className="order-note">Не удалось подтвердить условия оплаты. Обновите заказ.</p>)}
        <dl className="order-pairs">
          <dt>Оплачено</dt><dd>{price(order.paidKopecks)}</dd>
          <dt>Возвращено</dt><dd>{price(order.refundedKopecks)}</dd>
          <dt>Остаток</dt><dd>{price(order.balanceKopecks)}</dd>
        </dl>
        {order.refunds.map(item => <p key={item.refundId}>Возврат {price(item.amountKopecks)} · {refunds[item.status]}</p>)}
        {readiness.reasons.map(reason => <p key={reason}>{reasons[reason]}</p>)}
        <Button disabled={!canStart(order)} onClick={onStart}>Начать поездку</Button>
      </>}
      {order.notifications.length > 0 && <details>
        <summary>История уведомлений</summary>
        {!disabled && <a className="underline" href={'/?notifications=' + encodeURIComponent(order.orderId)}>Открыть историю со статусами доставки</a>}
        {order.notifications.map(event =>
          <p key={event.eventId}>{date(event.occurredAt)} · {event.status}. {event.action}</p>)}
      </details>}
    </section>
  )
}
