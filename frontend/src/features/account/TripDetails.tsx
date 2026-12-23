import { useEffect, useState, type ReactNode } from 'react'
import { readOriginal } from '@/api/original'
import { isText } from '@/api/adventure'
import { accountRequest, segment } from './client'

export const orderStatus = {
  draft: 'Черновик заказа', reserved: 'Забронировано', paying: 'Ожидается оплата',
  issuing: 'Оформляем', partial: 'Оформлено частично', complete: 'Заказ оформлен',
  cancelling: 'Отмена в процессе', cancelled: 'Заказ отменен',
}
const serviceStatus = {
  ...orderStatus, draft: 'Черновик', waiting: 'В ожидании', issued: 'Выписано',
  booked: 'Бронь подтверждена', cancelled: 'Отменено', used: 'Использовано',
}
const refundStatus = {
  pending: 'Ожидается возврат', checking: 'Проверяем возврат',
  failed: 'Возврат не прошел', confirmed: 'Возврат подтвержден',
}
const serviceHistory = { ...serviceStatus, partially_used: 'Билет использован частично' }
const orderHistory = {
  ...orderStatus,
  payment_confirmed: 'Оплата подтверждена', payment_failed: 'Оплата отклонена',
  refund_refund_pending: 'Возврат в обработке', refund_confirmed: refundStatus.confirmed,
  support_payment_unconfirmed: 'Поддержка проверяет оплату',
  support_refund_unconfirmed: 'Поддержка проверяет возврат',
  support_unknown_operation: 'Поддержка проверяет операцию',
  support_release_unknown: 'Поддержка проверяет снятие брони',
  cancellation_reservation_changed: 'Оформление отменено. Срок брони истек или условия изменились',
}
const titles = { receipt: 'Квитанция', coupon: 'Купон', voucher: 'Ваучер', admission: 'Допуск' }
type FileInfo = { documentId: string; version: number; kind: keyof typeof titles; passengerId: string; serviceId: string }
const accessModes = ['boarding', 'early', 'immediate', 'voucher'] as const
type Order = {
  orderId: string
  tripId: string
  status: keyof typeof orderStatus
  quote: { totalKopecks: number; lines: { serviceId: string; totalKopecks: number }[] }
  paidKopecks: number
  refundedKopecks: number
  passengers: { passengerId: string; displayName: string }[]
  services: {
    serviceId: string
    details: { passengerId: string } | { property: string }
    status: keyof typeof serviceStatus
    access: typeof accessModes[number]
    caseId?: string
    nextRetryAt?: string
  }[]
  refunds: { refundId: string; serviceIds: string[]; amountKopecks: number; status: keyof typeof refundStatus }[]
  history: { occurredAt: string; status: string; serviceId?: string }[]
  documents: FileInfo[]
}

const rubles = new Intl.NumberFormat('ru-RU', { style: 'currency', currency: 'RUB' })
const amount = (kopecks: number) => rubles.formatToParts(BigInt(kopecks) / 100n)
  .map(part => part.type === 'fraction' ? String(kopecks % 100).padStart(2, '0') : part.value).join('')
const money = (value: number) => Number.isSafeInteger(value) && value >= 0

function validOrder(data: Order) {
  return Object.hasOwn(orderStatus, data.status) &&
    [data.paidKopecks, data.refundedKopecks, data.quote.totalKopecks].every(money) && data.quote.totalKopecks > 0 &&
    data.quote.lines.every(line => isText(line.serviceId) && money(line.totalKopecks)) &&
    data.passengers.every(p => isText(p.passengerId) && isText(p.displayName)) &&
    data.services.every(s => isText(s.serviceId) && Object.hasOwn(serviceStatus, s.status) &&
      accessModes.includes(s.access) && (s.caseId === undefined || isText(s.caseId)) &&
      (s.nextRetryAt === undefined || (isText(s.nextRetryAt) && Number.isFinite(Date.parse(s.nextRetryAt)))) &&
      ('property' in s.details ? isText(s.details.property) : isText(s.details.passengerId))) &&
    data.refunds.every(r => isText(r.refundId) && r.serviceIds.every(isText) &&
      money(r.amountKopecks) && Object.hasOwn(refundStatus, r.status)) &&
    data.history.every(h => isText(h.occurredAt) && isText(h.status)) &&
    data.documents.every(d => segment(d.documentId) && Object.hasOwn(titles, d.kind) &&
      data.services.some(s => s.serviceId === d.serviceId) &&
      isText(d.passengerId) && Number.isSafeInteger(d.version) && d.version > 0)
}

type Props = { tripId: string; orderId: string; earlyDisclosure: boolean; children: ReactNode }

export function OrderDetails({ tripId, orderId, earlyDisclosure, children }: Props) {
  const [order, setOrder] = useState<Order>()
  const [failed, setFailed] = useState(false)
  const [selected, setSelected] = useState<FileInfo>()
  const path = '/orders/' + segment(orderId)
  useEffect(() => {
    if (failed) return
    const controller = new AbortController()
    const { signal } = controller
    accountRequest<Order>(path, { signal }).then(data => {
      if (data.tripId !== tripId || data.orderId !== orderId || !validOrder(data)) throw new Error()
      if (!signal.aborted) setOrder(data)
    }).catch(() => { if (!signal.aborted) setFailed(true) })
    return () => controller.abort()
  }, [failed, path, tripId, orderId])

  if (failed) return (
    <>
      <p role="alert">Заказ и документы недоступны.</p>
      <button className="account-secondary" onClick={() => setFailed(false)}>Загрузить заказ еще раз</button>
    </>
  )
  if (!order) return <p role="status">Загружаем заказ…</p>
  const passenger = (id: string) => order.passengers.find(p => p.passengerId === id)?.displayName
  const names = new Map(order.services.map(({ serviceId, details }) =>
    [serviceId, 'property' in details ? details.property : 'Билет · ' + (passenger(details.passengerId) ?? serviceId)]))
  return (
    <>
      <section className="account-card space-y-3">
        <h3 className="text-xl font-bold">Заказ {orderId} · {orderStatus[order.status]}</h3>
        <p>Стоимость {amount(order.quote.totalKopecks)} · Оплачено {amount(order.paidKopecks)}</p>
        {order.services.map(({ serviceId, status, caseId, nextRetryAt }) => {
          const line = order.quote.lines.find(l => l.serviceId === serviceId)
          return (
            <p key={serviceId}>
              <strong>{names.get(serviceId)}</strong> · {serviceStatus[status]}
              {line && ' · ' + amount(line.totalKopecks)}
              {status === 'waiting' && (caseId
                ? <span className="block">Обращение к менеджеру № {caseId}</span>
                : nextRetryAt && <span className="block">
                  Следующая попытка <time dateTime={nextRetryAt}>{nextRetryAt.replace('T', ' ')}</time>
                </span>)}
            </p>
          )
        })}
        {order.refunds.map(refund => (
          <p key={refund.refundId}>
            {refundStatus[refund.status]} · {amount(refund.amountKopecks)} · {refund.serviceIds.map(id => names.get(id)).join(', ')}
          </p>
        ))}
        <p className="font-semibold">Возвращено {amount(order.refundedKopecks)}</p>
        <details>
          <summary className="cursor-pointer">История заказа</summary>
          {order.history.map(({ occurredAt, status, serviceId }, index) => {
            const labels = serviceId ? serviceHistory : orderHistory
            return (
              <p key={index} className="mt-2">
                {occurredAt.slice(0, 16).replace('T', ' ')} · {serviceId && names.get(serviceId) + ' · '}
                {Object.hasOwn(labels, status) ? labels[status as keyof typeof labels] : status}
              </p>
            )
          })}
        </details>
      </section>
      <section className="account-stack">
        <h3 className="text-xl font-bold">Документы</h3>
        {!order.documents.length && <p>Доступных документов пока нет.</p>}
        {order.documents.map(file => {
          const access = order.services.find(service => service.serviceId === file.serviceId)?.access
          const warningId = earlyDisclosure && (access === 'early' || access === 'immediate')
            ? 'disclosure-' + segment(file.documentId) : undefined
          return (
            <div key={file.documentId} className="grid gap-2">
              {warningId && <p id={warningId} className="text-sm text-amber-900">
                Оригинал может раскрыть направление поездки.
              </p>}
              <button className="account-secondary" aria-expanded={file === selected} aria-describedby={warningId}
                onClick={() => setSelected(file === selected ? undefined : file)}>
                {file === selected ? 'Закрыть' : 'Открыть'} оригинал · {titles[file.kind]} · {passenger(file.passengerId) ?? file.passengerId}
              </button>
              {file === selected && <Original path={path + '/documents/' + segment(file.documentId) + '/versions/' + file.version} />}
            </div>
          )
        })}
      </section>
      {order.status !== 'cancelled' && order.status !== 'cancelling' && children}
    </>
  )
}

function Original({ path }: { path: string }) {
  const [document, setDocument] = useState<{ url: string; pdf: boolean; filename: string } | null>()
  useEffect(() => {
    const controller = new AbortController()
    const { signal } = controller
    let objectUrl: string | undefined
    accountRequest(path, {
      signal, headers: { Accept: 'text/plain, application/pdf' },
    }, readOriginal).then(({ file, pdf, filename }) => {
      if (signal.aborted) return
      objectUrl = URL.createObjectURL(file)
      setDocument({ url: objectUrl, pdf, filename })
    }).catch(() => { if (!signal.aborted) setDocument(null) })
    return () => {
      controller.abort()
      if (objectUrl) URL.revokeObjectURL(objectUrl)
    }
  }, [path])
  if (document === undefined) return <p role="status">Проверяем доступ…</p>
  if (!document) return <p role="alert">Документ недоступен. Откройте поездку заново.</p>
  const { url, pdf, filename } = document
  if (!pdf) return <a className="underline" href={url} download={filename}>Скачать оригинал</a>
  return (
    <object data={url} aria-label="Оригинал документа" type="application/pdf" className="h-[55dvh] w-full">
      <a className="underline" href={url} download={filename}>Скачать PDF</a>
    </object>
  )
}
