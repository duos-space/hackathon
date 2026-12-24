import { useState } from 'react'
import { BedDouble, Ticket } from 'lucide-react'
import type { DocumentInfo, Order } from '@/api/order'
import { Button } from '@/components/ui/button'
import { date, price } from './rules'

const statuses = {
  draft: 'Черновик', reserved: 'Забронировано', issuing: 'Оформляем', waiting: 'В ожидании',
  issued: 'Билет выписан', booked: 'Отель подтвержден', cancelling: 'Отменяем', cancelled: 'Отменено', used: 'Использовано',
}
const checks = { pending: 'Проверяем', valid: 'Проверено', invalid: 'Проверка не пройдена', unknown: 'Нет подтверждения' }
const access = {
  early: 'Оригинал понадобится заранее', immediate: 'Оригинал доступен после проверки',
  boarding: 'Квитанция откроется при посадке', voucher: 'Ваучер откроется после подтверждения',
}
const kinds = { receipt: 'Квитанция', coupon: 'Контрольный купон', admission: 'Допуск', voucher: 'Ваучер' }
const adjustments = { tax: 'Налог', fee: 'Сбор', supplier_fee: 'Сбор поставщика', service_fee: 'Сервисный сбор', discount: 'Скидка' }

type Props = {
  order: Order
  onCancel: (ids: string[]) => void
  onDownload: (doc: DocumentInfo) => void
}

export function Services({ order, onCancel, onDownload }: Props) {
  const [cancel, setCancel] = useState<string[]>([])
  const [confirm, setConfirm] = useState(false)
  const { services, quote, passengers, documents } = order
  const name = (id: string) => passengers.find(p => p.passengerId === id)?.displayName
  const canCancel = order.canCancel !== false && order.paidKopecks > 0 &&
    ['issuing', 'partial', 'complete'].includes(order.status)
  const cancellable = services.filter(s => canCancel &&
    ['waiting', 'issued', 'booked', 'issuing'].includes(s.status) &&
    !('segments' in s.details && s.details.segments.some(segment => segment.status === 'used')))
  const amount = quote.lines.reduce((sum, line) => sum + (cancel.includes(line.serviceId) ? line.totalKopecks : 0), 0)
  function choose(ids: string[]) {
    setConfirm(false)
    setCancel(ids)
  }

  return (
    <section className="order-panel">
      <h2>Услуги и документы</h2>
      {services.map((s, i) => {
        const { serviceId, details } = s
        const line = quote.lines.find(item => item.serviceId === serviceId)
        const files = documents.filter(doc => doc.serviceId === serviceId && s.verification === 'valid' &&
          (s.status === 'issued' || s.status === 'booked') && ('segments' in details
            ? details.passengerId === doc.passengerId : details.guestIds.includes(doc.passengerId)))
        const label = 'segments' in details ? 'Билет · ' + (name(details.passengerId) ?? 'Место ' + (i + 1)) : details.property
        return (
          <article key={serviceId}>
            <h3>{'segments' in details ? <Ticket aria-hidden /> : <BedDouble aria-hidden />}{label}</h3>
            <strong className="text-primary">{statuses[s.status]}</strong>
            {s.caseId ? <p>Обращение № {s.caseId}</p> : s.nextRetryAt && <p>Повторная проверка {date(s.nextRetryAt)}</p>}
            {'segments' in details ? <>
              <p>{details.carrier}</p>
              {details.segments.map(seg => (
                <p key={seg.segmentId}>{seg.transport === 'train' ? 'Поезд' : 'Рейс'} {seg.number} · место {seg.seat}<br />
                  {seg.from}, {date(seg.departure)}<br />{seg.to}, {date(seg.arrival)} · {statuses[seg.status]}
                </p>
              ))}
            </> : <>
              <p>{details.guestIds.map(name).filter(Boolean).join(', ')}</p>
              {details.nights.map(n => <p key={n.date + n.room}>{date(n.date)} · номер {n.room} · {price(n.rateKopecks)}</p>)}
            </>}
            <p>Тариф «{s.tariff}» {line && price(line.baseKopecks)}
              {order.canCancel !== false && ' · ' + s.cancellationTerms}</p>
            {line && <b>С учетом сборов и скидок {price(line.totalKopecks)}</b>}
            {s.reservation.status === 'held' && s.reservation.expiresAt && <p>Бронь до {date(s.reservation.expiresAt)}</p>}
            {s.status !== 'cancelled' && s.status !== 'used' && <>
              <p>{checks[s.verification]} {s.checkedAt && date(s.checkedAt)}</p>
              {(!files.length || s.requiredAt) && <p>{access[s.access]} {s.requiredAt && 'к ' + date(s.requiredAt)}</p>}
            </>}
            {files.map(doc => (
              <details key={doc.documentId}>
                <summary>{kinds[doc.kind]} · {name(doc.passengerId)}</summary>
                <p>Оригинал может раскрыть направление. Сохраняйте его только на своем устройстве.</p>
                <Button size="sm" variant="outline" onClick={() => onDownload(doc)}>Скачать оригинал</Button>
              </details>
            ))}
            {cancellable.includes(s) && <label>
              <input type="checkbox" checked={cancel.includes(serviceId)}
                onChange={event => choose(event.target.checked ? [...cancel, serviceId] : cancel.filter(id => id !== serviceId))} />
              Отменить услугу «{label}»
            </label>}
          </article>
        )
      })}
      <h3>Расчет № {quote.version}</h3>
      {quote.adjustments.map(item => (
        <p key={item.id}>{adjustments[item.kind]} · {item.recipient} · {item.kind === 'discount' && '−'}
          {price(item.amountKopecks)} {item.included && '(уже в тарифе)'}</p>
      ))}
      <strong>Итого за группу {price(quote.totalKopecks)}</strong>
      {cancellable.length > 0 && <div className="order-actions">
        <Button variant="outline" size="sm" onClick={() => choose(cancellable.map(s => s.serviceId))}>
          Выбрать все для отмены
        </Button>
        {cancel.length > 0 && <>
          <p>Выбрано услуг {cancel.length}. К возврату без штрафа {price(amount)}.</p>
          {cancel.includes(order.gameServiceId) && <p>Без билета на игровой поезд начать поездку нельзя.</p>}
          <label><input type="checkbox" checked={confirm} onChange={event => setConfirm(event.target.checked)} />
            Подтверждаю отмену выбранных услуг</label>
          <Button disabled={!confirm} onClick={() => onCancel(cancel)}>Отменить без штрафа</Button>
        </>}
      </div>}
    </section>
  )
}
