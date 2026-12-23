import { BedDouble, ChevronDown, LockKeyhole, Mail, MapPin, TrainFront } from 'lucide-react'
import type { Journey } from '@/api/adventure'
import type { Snapshot } from './snapshot'
import winter from '../trip/winter-map.svg'

const statuses: Record<string, string> = {
  draft: 'Черновик', reserved: 'Забронировано', paying: 'Оплата', issuing: 'Оформление',
  partial: 'Частично оформлено', complete: 'Оформлено', cancelling: 'Идет отмена', cancelled: 'Отменено',
  waiting: 'В ожидании', issued: 'Билет выписан', booked: 'Отель подтвержден', used: 'Использовано',
}
function status(value: string) {
  return Object.hasOwn(statuses, value) ? statuses[value] : 'Статус неизвестен'
}
const results = { correct: 'Верно', incorrect: 'Неверно', unanswered: 'Нет ответа' }
const rubles = new Intl.NumberFormat('ru-RU')
function price(kopecks: number) {
  const rest = kopecks % 100
  return rubles.format((kopecks - rest) / 100) + ',' + String(rest).padStart(2, '0') + ' ₽'
}

// Расписание в местном времени станции, независимо от часового пояса устройства.
function date(value: string) {
  const day = value.slice(0, 10).split('-').reverse().join('.')
  return value.length === 10 ? day : day + ' в ' + value.slice(11, 16)
}

function SnapshotMap({ map, position }: { map: Snapshot['map']; position: number }) {
  const coordinates = [...map.line, ...map.points]
  const limits = (key: 'lat' | 'lon') => {
    const values = coordinates.map(point => point[key])
    const min = Math.min(...values)
    const max = Math.max(...values)
    return { center: (min + max) / 2, span: max - min }
  }
  const lat = limits('lat')
  const lon = limits('lon')
  const ratio = Math.cos(lat.center * Math.PI / 180)
  const scale = Math.min(310 / Math.max(.001, lon.span * ratio), 210 / Math.max(.001, lat.span))
  function project(point: { lat: number; lon: number }) {
    return { x: 180 + (point.lon - lon.center) * scale * ratio, y: 130 + (lat.center - point.lat) * scale }
  }
  const line = map.line.map(project).map(({ x, y }) => x + ',' + y).join(' ')
  return (
    <figure className="self-start overflow-hidden rounded-2xl bg-blue-50">
      <svg viewBox="0 0 360 260" role="img" aria-label="Карта маршрута">
        <image href={winter} width="360" height="260" preserveAspectRatio="xMidYMid slice" />
        <polyline points={line} stroke="white" fill="none" strokeWidth="10" />
        <polyline points={line} stroke="#425b80" fill="none" strokeWidth="5" strokeDasharray="6 2" />
        {map.points.map((point, i) => {
          const { x, y } = project(point)
          const current = position === i + 1
          return (
            <g key={point.pointId} transform={'translate(' + x + ' ' + y + ')'}>
              <circle r="14" stroke="#10214b" strokeWidth="2"
                fill={current ? '#ffd36b' : i < position ? '#087862' : 'white'} />
              <text y="5" textAnchor="middle" fontSize="15" fontWeight="700"
                fill={i < position && !current ? 'white' : '#10214b'}>{i + 1}</text>
            </g>
          )
        })}
      </svg>
      <figcaption className="p-2 text-center text-xs text-slate-700">
        Схема · © OpenStreetMap contributors
      </figcaption>
    </figure>
  )
}

function Stops({ page }: { page: Journey }) {
  return (
    <ol className="divide-y divide-blue-100" aria-label="Остановки маршрута">
      {page.route.points.map(({ pointId, name, story, task }, i) => {
        const current = page.position === i + 1
        const card = page.passport.find(item => item.pointId === pointId)
        const title = <span className="flex-1 font-semibold">{i + 1}. {name}</span>
        return (
          <li key={pointId} aria-current={current ? 'step' : undefined}>
            {i < page.position && task ? (
              <details className="group">
                <summary className="flex cursor-pointer items-center gap-2 py-3">
                  {title}
                  {current && <span className="rounded-lg bg-primary px-2 text-sm">Здесь</span>}
                  {card && <Mail size={18} aria-label="Открытка получена" className="shrink-0 text-emerald-800" />}
                  <ChevronDown className="shrink-0 group-open:rotate-180" size={18} aria-hidden="true" />
                </summary>
                <div className="space-y-2 rounded-xl bg-blue-50 p-4 text-sm">
                  <p>{story}</p>
                  <p className="font-semibold">{task.question}</p>
                  <ul className="list-disc pl-5">{task.options.map(o => <li key={o.id}>{o.text}</li>)}</ul>
                  <p>{results[task.result]} · Попыток {task.attempts}</p>
                  {card?.imagePath.startsWith('data:image/svg+xml;base64,') &&
                    <img src={card.imagePath} alt={card.title || name} className="w-full rounded-xl" />}
                </div>
              </details>
            ) : (
              <div className="flex items-center gap-2 py-3 text-slate-600">
                {title}<LockKeyhole size={16} aria-label="История закрыта" />
              </div>
            )}
          </li>
        )
      })}
    </ol>
  )
}

export function TripSnapshot({ trip }: { trip: Snapshot }) {
  const { adventure, itinerary, order, map } = trip
  const { route, passport, position } = adventure
  return (
    <div className="grid gap-4 text-foreground [overflow-wrap:anywhere] md:grid-cols-2">
      <section className="overflow-hidden rounded-3xl bg-white md:col-span-2">
        <div className="flex flex-wrap items-center justify-between gap-2 bg-primary p-4 sm:px-6">
          <h2 className="flex items-center gap-2 text-2xl font-bold">
            <MapPin className="shrink-0" aria-hidden="true" />{route.destination}
          </h2>
          <span className="font-semibold">{adventure.stage === 'finished' ? 'Поездка завершена' :
            position ? 'Пройдено остановок ' + position + ' из 5' : 'До первой остановки'}</span>
        </div>
        <div className="grid items-start gap-4 p-4 sm:p-6 md:grid-cols-2 md:gap-6">
          <SnapshotMap map={map} position={position} />
          <div>
            <h3 className="text-lg font-bold">Истории и задания</h3>
            <p className="text-sm text-slate-600">
              Выполнено заданий {adventure.stage === 'finished' ? adventure.summary.completedCount : passport.length}
              {' · '}Открыток {passport.length}
            </p>
            <Stops page={adventure} />
          </div>
        </div>
      </section>
      <section className="rounded-3xl bg-white p-4 sm:p-6">
        <h2 className="text-xl font-bold">Расписание</h2>
        <p className="text-sm text-slate-600">Время местное. Все данные тестовые.</p>
        {itinerary.legs.map((leg, i) => (
          <div className="mt-4" key={i}>
            <h3 className="flex items-center gap-2 font-semibold">
              <TrainFront size={18} aria-hidden="true" />{leg.number}
            </h3>
            <p>{leg.from} · {date(leg.departure)}</p>
            <p>{leg.to} · {date(leg.arrival)}</p>
          </div>
        ))}
        <h3 className="mt-4 flex items-center gap-2 font-semibold">
          <BedDouble size={18} aria-hidden="true" />{itinerary.hotel}
        </h3>
        <p>С {date(itinerary.checkIn)} по {date(itinerary.checkOut)}</p>
        <p className="mt-4 text-sm text-slate-600">{itinerary.cancellationTerms}</p>
      </section>
      <section className="rounded-3xl bg-white p-4 sm:p-6">
        <h2 className="text-xl font-bold">{order ? 'Заказ · ' + status(order.status) : 'Стоимость поездки'}</h2>
        {order && <ul className="divide-y divide-blue-100">
          {order.services.map(item => (
            <li key={item.serviceId} className="py-3">
              <div className="flex flex-wrap justify-between gap-1 font-semibold">
                <span>{item.label}</span><span>{price(item.totalKopecks)}</span>
              </div>
              <p className="text-sm text-slate-600">{item.tariff} · {status(item.status)}</p>
            </li>
          ))}
        </ul>}
        <div className="mt-3 rounded-xl bg-blue-50 p-3">
          <p className="font-bold">Итого за группу {price(order?.totalKopecks ?? itinerary.totalKopecks)}</p>
          {order && <div className="mt-1 text-sm">
            <p>Оплачено {price(order.paidKopecks)}</p>
            <p>Возвращено {price(order.refundedKopecks)}</p>
            <p>Остаток после возвратов {price(order.balanceKopecks)}</p>
          </div>}
        </div>
      </section>
    </div>
  )
}
