import { useEffect, useState } from 'react'
import { isText } from '@/api/adventure'
import { order as orderSchema } from '@/api/order'
import { copyRevision, ownerKey } from '@/features/offline/storage'
import { revokeUnavailableFiles } from '@/features/offline/sync'
import { Button } from '@/components/ui/button'
import { pathId, type Access } from './access'
import { formatTime, validTime } from './time'

const documentOrder = orderSchema.pick({ orderId: true, tripId: true, services: true, documents: true, status: true })
const deliveryStatus = {
  created: 'в очереди', accepted: 'принято', delivered: 'доставлено', failed: 'не доставлено', unknown: 'уточняется',
}
type Notice = {
  eventId: string
  kind?: string
  serviceId?: string
  occurredAt: string
  status: string
  action: string
  urgent: boolean
  deadline?: string
  deliveries: { channel: 'sms' | 'call'; status: keyof typeof deliveryStatus }[]
}

function valid(event: Notice) {
  return isText(event?.eventId) && validTime(event.occurredAt) && isText(event.status) && isText(event.action) &&
    (event.kind !== 'waiting' || isText(event.serviceId)) &&
    typeof event.urgent === 'boolean' && (event.deadline === undefined || validTime(event.deadline)) &&
    Array.isArray(event.deliveries) && event.deliveries.every(d =>
      (d?.channel === 'sms' || d?.channel === 'call') && Object.hasOwn(deliveryStatus, d.status))
}

export function NotificationHistory({ events }: { events: Notice[] }) {
  return <ol className="support-events">
    {events.map(event => <li key={event.eventId}>
      <time dateTime={event.occurredAt}>{formatTime(event.occurredAt)}</time>
      <div>
        {event.urgent && <strong className="support-urgent">Срочно</strong>}
        <h3>{event.status}</h3>
        {event.kind === 'waiting' && <p>Услуга {event.serviceId}</p>}
        <p>{event.action}</p>
        {event.deadline && <strong>До {formatTime(event.deadline)}</strong>}
        {event.deliveries.map(d => <p className="support-muted" key={d.channel}>
          {d.channel === 'sms' ? 'SMS' : 'Тестовый звонок'} · {deliveryStatus[d.status]}
        </p>)}
      </div>
    </li>)}
  </ol>
}

export function OrderHistory({ access, orderId }: { access: Access; orderId: string }) {
  const [events, setEvents] = useState<Notice[]>()
  const [refresh, setRefresh] = useState(0)
  const [warning, setWarning] = useState('')
  const [busy, setBusy] = useState(true)

  useEffect(() => {
    let current = true
    async function read(rechecking = false): Promise<Notice[]> {
      const revision = copyRevision()
      const order = await access.request('/orders/' + pathId(orderId)) as { orderId: string; notifications: Notice[] }
      access.signal.throwIfAborted()
      if (order?.orderId !== orderId) throw new Error()
      if (copyRevision()?.startsWith(ownerKey(access.session))) {
        const result = await revokeUnavailableFiles(access.session, documentOrder.parse(order), { revision })
        if (result === 'recheck') {
          if (rechecking || !current || access.signal.aborted) throw new Error()
          return read(true)
        }
      }
      if (!Array.isArray(order.notifications) || !order.notifications.every(valid)) throw new Error()
      return order.notifications
    }
    async function load() {
      try {
        if (refresh) await access.activity()
        const notifications = await read()
        if (!current || access.signal.aborted) return
        // Заказ содержит всю историю, включая пропущенные при разрыве события.
        const byId = new Map(notifications.map(event => [event.eventId, event]))
        setEvents([...byId.values()].sort((a, b) => Date.parse(b.occurredAt) - Date.parse(a.occurredAt)))
      } catch {
        if (current) setWarning('Не удалось прочитать историю. Проверьте доступ к заказу и обновите данные.')
      } finally {
        if (current) setBusy(false)
      }
    }
    void load()
    return () => { current = false }
  }, [access, orderId, refresh])

  return <section>
    <div className="support-row">
      <h2>{events ? 'Заказ № ' + orderId : 'Уведомления заказа'}</h2>
      <Button size="sm" disabled={busy} onClick={() => {
        setBusy(true)
        setWarning('')
        setRefresh(refresh + 1)
      }}>{busy ? 'Загружаем…' : 'Обновить'}</Button>
    </div>
    {warning && <p role="alert">{warning}</p>}
    {events?.length === 0 && <p>В этом заказе пока нет уведомлений.</p>}
    {events && <NotificationHistory events={events} />}
  </section>
}
