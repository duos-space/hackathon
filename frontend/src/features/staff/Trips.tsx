import { useEffect, useRef, useState } from 'react'
import { ChevronLeft, FileText, Hotel, Ticket } from 'lucide-react'
import { readOriginal } from '@/api/original'
import { cancellationUnavailable, price } from '@/features/checkout/rules'
import type { Actions } from './StaffScreen'
import { pathId, request, type Page } from './staffApi'
import {
  cases, findCase, orders, readCard, readCases, search, stages, statuses,
  type Card, type Original, type QueueItem, type Service, type Summary, type SupportCase,
} from './tripData'

function DocumentPreview({ file, close }: { file: Blob | string; close: () => void }) {
  const frame = useRef<HTMLIFrameElement>(null)
  useEffect(() => {
    if (typeof file === 'string') return
    const url = URL.createObjectURL(file)
    if (frame.current) frame.current.src = url
    return () => URL.revokeObjectURL(url)
  }, [file])
  return <section>
    <button className="staff-button" onClick={close}>Закрыть документ</button>
    {typeof file === 'string'
      ? <pre className="staff-panel whitespace-pre-wrap" title="Оригинал документа">{file}</pre>
      : <iframe ref={frame} title="Оригинал документа" />}
  </section>
}

function CardView({ card, actions, replace }: { card: Card; actions: Actions; replace: (card: Card) => void }) {
  const { trip, order } = card
  const { access, run, can } = actions
  const { adventure, tripId } = trip
  const [selected, setSelected] = useState(() => order?.services.map(service => service.serviceId) ?? [])
  const [ticket, setTicket] = useState<SupportCase>()
  const [original, setOriginal] = useState<Blob | string>()
  const editable = order && can('edit') && adventure.stage === 'revealed' &&
    ['draft', 'reserved'].includes(order.status) && !order.paymentStarted && order.paidKopecks === 0 &&
    order.services.every(service => ['draft', 'reserved'].includes(service.status))
  const showPrivate = can('protected')

  function save() {
    if (!editable || !selected.length || selected.length === order.services.length) return
    run(async () => {
      const serviceIds = order.services.map(item => item.serviceId).filter(id => selected.includes(id))
      const body = { serviceIds, revision: adventure.revision, quoteVersion: order.quote.version }
      const response = await request(access, '/staff/trips/' + pathId(tripId), { method: 'PATCH', body })
      const next = await readCard(access, tripId, response)
      if (next.order?.orderId !== order.orderId || next.order.quote.version <= body.quoteVersion ||
          next.order.services.length !== serviceIds.length ||
          next.order.services.some(service => !serviceIds.includes(service.serviceId))) throw new Error()
      replace(next)
      return 'Состав обновлен. До оплаты нужны обновление броней и новое согласование.'
    }, async () => replace(await readCard(access, tripId)))
  }

  function openCase(service: Service) {
    if (!order) return
    run(async () => {
      const result = await findCase(access, order.orderId, service)
      setTicket(result)
      if (!result) return 'Обращение больше не доступно в очереди.'
    })
  }

  function openDocument(doc: Original) {
    if (!order || !showPrivate) return
    run(async () => {
      const path = '/orders/' + pathId(order.orderId) + '/documents/' + pathId(doc.documentId) + '/versions/' + doc.version
      const { file, pdf } = await readOriginal(await request(access, path))
      const original = pdf ? file : await file.text()
      access.signal.throwIfAborted()
      setOriginal(original)
    })
  }

  if (original) return <DocumentPreview file={original} close={() => setOriginal(undefined)} />
  if (ticket) return <section className="staff-panel">
    <h2>Обращение {ticket.caseId}</h2>
    <p>Заказ {ticket.orderId} · Услуга {ticket.serviceId}</p>
    <p>{cases[ticket.status]} · До {new Date(ticket.deadline).toLocaleString('ru-RU')} по местному времени</p>
    <p>Попыток оформления: {ticket.attempts.length}</p>
    <button className="staff-button" onClick={() => setTicket(undefined)}>Вернуться в заказ</button>
  </section>

  return <section className="staff-panel">
    <h2>{adventure.route.destination}</h2>
    <p>Поездка {tripId} · {stages[adventure.stage]}</p>
    {!order ? <p>Заказ пока не создан.</p> : <>
      <h3>Заказ {order.orderId} · {orders[order.status]}</h3>
      <p>Расчет №{order.quote.version} · {(order.quote.totalKopecks / 100).toLocaleString('ru-RU')} ₽</p>
      {order.canCancel === false && <p>{cancellationUnavailable}</p>}
      {showPrivate && order.documents.length > 0 &&
        <p id="document-warning">Оригинал может раскрыть направление поездки. Открывайте его только для проверки.</p>}
      {editable && <p>Оставьте нужные услуги. Билет игрового маршрута обязателен.</p>}
      {order.services.map(service => {
        const { serviceId, details } = service
        const hotel = 'property' in details
        const title = hotel ? details.property : details.carrier + ' · ' +
          details.segments.map(segment => segment.from + ' - ' + segment.to).join(', ')
        const number = hotel ? details.bookingNumber : details.ticketNumber
        const Icon = hotel ? Hotel : Ticket
        return <article key={serviceId} className="staff-service">
          <div>
            <label>
              <Icon aria-hidden="true" size={20} />
              {editable && <input type="checkbox" disabled={serviceId === order.gameServiceId}
                checked={selected.includes(serviceId)} onChange={event => setSelected(event.target.checked
                  ? [...selected, serviceId] : selected.filter(id => id !== serviceId))} />}
              <strong>{!hotel && <span className="block">{order.labels.get(details.passengerId)}</span>}
                {title} · {serviceId}</strong>
            </label>
            <p>{statuses[service.status]} · {service.tariff}{order.canCancel !== false && ' · ' + service.cancellationTerms}</p>
            {showPrivate && number && <p>{hotel ? 'Бронь' : 'Билет'} №{number}</p>}
          </div>
          <div>
            {service.caseId && <button className="staff-button" onClick={() => openCase(service)}>
              Обращение {service.caseId}
            </button>}
            {showPrivate && order.documents.filter(doc => doc.serviceId === serviceId).map(doc =>
              <button key={doc.documentId} className="staff-button staff-document" aria-describedby="document-warning" onClick={() => openDocument(doc)}>
                <FileText aria-hidden="true" size={18} /> Открыть документ {doc.documentId}
              </button>)}
          </div>
        </article>
      })}
      {editable && <button className="staff-button" disabled={!selected.length || selected.length === order.services.length}
        onClick={save}>Сохранить состав</button>}
    </>}
  </section>
}

const refundStatuses = { pending: 'В обработке', checking: 'Проверяем', failed: 'Ошибка возврата', confirmed: 'Возвращен' }
const paymentReasons = {
  release_unknown: 'Снятие брони не подтверждено',
  unknown_operation: 'Срок повтора истек без идентификатора платежа у провайдера',
  payment_unconfirmed: 'Провайдер не подтвердил оплату',
}

function CaseDetails({ item }: { item: QueueItem }) {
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

export function Trips(actions: Actions) {
  const { run, access } = actions
  const [result, setResult] = useState<Page<Summary> & { filters: URLSearchParams }>()
  const [card, setCard] = useState<Card>()
  const [queue, setQueue] = useState<Page<QueueItem>>()
  const [snapshot, setSnapshot] = useState(0)

  function replace(next: Card) {
    setCard(next)
    setSnapshot(value => value + 1)
  }

  function load(query: URLSearchParams) {
    run(async () => {
      setResult(undefined)
      setResult({ ...await search(access, query), filters: query })
    })
  }

  function loadCases(cursor?: string) {
    run(async () => setQueue(await readCases(access, cursor)))
  }

  if (queue) return <section className="staff-panel">
    <div className="staff-row">
      <h2>Очередь обращений</h2>
      <button className="staff-button" onClick={() => setQueue(undefined)}>К поиску поездок</button>
    </div>
    {!queue.items.length && <p>Обращений нет.</p>}
    {queue.items.map(item => <article key={item.caseId}>
      <h3>Обращение {item.caseId} · {cases[item.status]}</h3>
      <p>Заказ {item.orderId}</p>
      <CaseDetails item={item} />
    </article>)}
    <div className="staff-row">
      <button className="staff-button" onClick={() => loadCases()}>Обновить с начала</button>
      {queue.nextCursor && <button className="staff-button" onClick={() => loadCases(queue.nextCursor)}>
        Следующая страница обращений
      </button>}
    </div>
  </section>

  return <>
    {!card && <button className="staff-button" onClick={() => loadCases()}>Открыть очередь обращений</button>}
    <form hidden={!!card} className="staff-panel staff-row" onChange={() => setResult(undefined)} onSubmit={event => {
      event.preventDefault()
      const form = new FormData(event.currentTarget)
      const query = new URLSearchParams({ period: String(form.get('period')) })
      const orderId = String(form.get('orderId')).trim()
      if (orderId) query.set('orderId', orderId)
      load(query)
    }}>
      <label>Период<select name="period">
        <option value="current">Текущие и предстоящие</option>
        <option value="past">Прошедшие</option>
      </select></label>
      <label>Номер заказа<input name="orderId" placeholder="Все заказы" /></label>
      <button className="staff-button">Найти поездки</button>
    </form>
    {card ? <>
      <button className="staff-back" onClick={() => setCard(undefined)}>
        <ChevronLeft aria-hidden="true" size={18} /> К результатам
      </button>
      <CardView key={snapshot} card={card} actions={actions} replace={replace} />
    </> : result && <section className="staff-panel">
      {!result.items.length && <p>Поездок не найдено. Измените параметры поиска.</p>}
      {result.items.map(item => <article key={item.tripId} className="staff-row">
        <div><h2>{item.destination}</h2><p>{stages[item.stage]} · {item.orderId ? 'Заказ ' + item.orderId : 'Без заказа'}</p></div>
        <button className="staff-button" onClick={() => run(async () =>
          replace(await readCard(access, item.tripId)))}>Открыть {item.tripId}</button>
      </article>)}
      {result.nextCursor && <button className="staff-button" onClick={() => {
        const query = new URLSearchParams(result.filters)
        query.set('cursor', result.nextCursor!)
        load(query)
      }}>Следующая страница</button>}
    </section>}
  </>
}
