import { isText } from '@/api/adventure'
import type { StaffContext } from './StaffAccess'
import type { Actions } from './StaffScreen'
import { page, pathId, request, type Page } from './staffApi'
import { cases } from './tripData'

const endpoint = '/staff/payment-cases'
const reasons = {
  payment_unconfirmed: 'Оплата не подтверждена',
  refund_unconfirmed: 'Возврат не подтвержден',
  release_unknown: 'Снятие брони не подтверждено',
  unknown_operation: 'Результат операции неизвестен',
}

type PaymentCase = {
  caseId: string; orderId: string; reason: keyof typeof reasons; occurredAt: string
  status: keyof typeof cases; resolved: boolean; mine: boolean
}
export type PaymentPage = Page<PaymentCase> & { cursor?: string }

function valid(item: PaymentCase) {
  return isText(item?.caseId) && isText(item.orderId) && isText(item.occurredAt) &&
    Number.isFinite(Date.parse(item.occurredAt)) && isText(item.reason) && Object.hasOwn(reasons, item.reason) &&
    isText(item.status) && Object.hasOwn(cases, item.status) &&
    typeof item.resolved === 'boolean' && typeof item.mine === 'boolean'
}

export async function readPaymentCases(access: StaffContext, cursor?: string): Promise<PaymentPage> {
  const query = cursor ? '?' + new URLSearchParams({ cursor }) : ''
  const result = await page(access, endpoint + query, valid)
  if (result.items.length > 50 || new Set(result.items.map(item => item.caseId)).size !== result.items.length ||
      (cursor && result.nextCursor === cursor)) throw new Error()
  return { ...result, cursor }
}

function available(item: PaymentCase) {
  if (item.status === 'open') return 'claim'
  if (item.status === 'in_progress' && item.mine && item.resolved) return 'close'
}

type Props = Actions & { current: PaymentPage; replace: (next: PaymentPage) => void }

export function PaymentCases({ access, run, can, current, replace }: Props) {
  async function load(cursor?: string) {
    replace(await readPaymentCases(access, cursor))
  }

  function submit(item: PaymentCase) {
    const action = available(item)
    if (!can('edit') || !action) return
    run(async () => {
      const path = endpoint + '/' + pathId(item.caseId) + '/actions'
      const result: PaymentCase = await (await request(access, path, { method: 'POST', body: { action } })).json()
      if (!valid(result) || result.caseId !== item.caseId || result.orderId !== item.orderId ||
          result.reason !== item.reason || (action === 'claim'
            ? result.status !== 'in_progress' || !result.mine
            : result.status !== 'closed' || !result.resolved)) throw new Error()
      replace({ ...current, items: current.items.map(row => row.caseId === item.caseId ? result : row) })
      return action === 'claim' ? 'Обращение принято в работу.' : 'Обращение закрыто.'
    }, () => load(current.cursor))
  }

  return <section className="staff-panel">
    <div className="staff-row">
      <p>Закрыть свое обращение можно после подтверждения результата операции.</p>
      <button className="staff-document" onClick={() => run(() => load(current.cursor))}>Обновить список</button>
    </div>
    {!current.items.length && <p>Обращений нет.</p>}
    {current.items.map(item => {
      const action = available(item)
      const label = action === 'claim' ? 'Взять в работу' : 'Закрыть обращение'
      return <article key={item.caseId} className="staff-service">
        <div>
          <h2>{reasons[item.reason]}</h2>
          <p>Обращение {item.caseId} · Заказ {item.orderId}</p>
          <p>{new Date(item.occurredAt).toLocaleString('ru-RU')} · {cases[item.status]}
            {item.status === 'in_progress' && (item.mine ? ' у вас' : ' у другого сотрудника')}</p>
          <p>{item.resolved ? 'Результат подтвержден' : 'Ожидаем результат сверки'}</p>
        </div>
        {can('edit') && action && <div>
          <button className="staff-button" aria-label={label + ' ' + item.caseId}
            onClick={() => submit(item)}>{label}</button>
        </div>}
      </article>
    })}
    <div className="staff-row">
      {current.cursor && <button className="staff-document" onClick={() => run(() => load())}>Первая страница</button>}
      {current.nextCursor && <button className="staff-button"
        onClick={() => run(() => load(current.nextCursor))}>Следующая страница</button>}
    </div>
  </section>
}
