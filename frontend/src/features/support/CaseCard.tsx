import { useEffect, useState } from 'react'
import { Button } from '@/components/ui/button'
import { CaseDetails } from '../staff/CaseDetails'
import type { Access } from './access'
import { allowed, attempts, caseStatus, type Card, type Command } from './cases'
import { formatTime } from './time'

export type Selection = { command: Command; fields?: Record<string, string> }

const labels = {
  check: 'Сверить статус выписки',
  clarify: 'Уточнить сведения', call: 'Тестовый звонок', issue: 'Оформить вручную',
  refund: 'Повторить сверку возврата', close: 'Закрыть обращение',
}

const callStatus = {
  created: 'в очереди', accepted: 'принято', delivered: 'доставлено', failed: 'не доставлено', unknown: 'уточняется',
}

type Props = {
  card: Card
  session: Access['session']
  selection?: Selection
  select: (command?: Command) => void
  back: () => void
  refresh: () => void
  submit: (command: Command) => void
}

export function CaseCard({ card, session, back, refresh, submit, selection, select }: Props) {
  const { ticket, service } = card
  const can = (action: Command['action']) => allowed(card, session, action)
  const issuance = 'serviceId' in ticket && ticket.attempts.length > 0
  const deadline = issuance ? Date.parse(ticket.deadline) : 0
  const [now, setNow] = useState(Date.now)
  useEffect(() => {
    if (deadline <= now) return
    const timer = window.setTimeout(() => setNow(Date.now()), Math.min(deadline - Date.now(), 2147483647))
    return () => window.clearTimeout(timer)
  }, [deadline, now])
  const showClose = issuance && ticket.status !== 'closed' &&
    (session.role === 'supervisor' || session.permissions.includes('edit'))
  return <section>
    <div className="support-row">
      <button className="support-link" onClick={back}>К очереди</button>
      <Button size="sm" onClick={refresh}>Обновить</Button>
    </div>
    <h2>Обращение {ticket.caseId}</h2>
    <p>{caseStatus[ticket.status]}{'deadline' in ticket && ' · До ' + formatTime(ticket.deadline)}</p>
    <div className={issuance ? 'support-grid' : undefined}>
      {issuance && <div>
        <h3>История попыток</h3>
        <ol className="support-attempts">
          {ticket.attempts.toSorted((a, b) => b.number - a.number).map(attempt =>
            <li key={attempt.number}>
              <time dateTime={attempt.occurredAt}>{formatTime(attempt.occurredAt)}</time>
              <strong>{attempt.number ? 'Повтор ' + attempt.number : 'Первая попытка'} · {attempts[attempt.result]}</strong>
              <p>{attempt.providerReply}</p>
            </li>)}
        </ol>
      </div>}
      <div className="support-service">
        <p>Заказ {ticket.orderId}{'serviceId' in ticket && ' · Услуга ' + ticket.serviceId}</p>
        {service && <>
          {!issuance && <h3>Проверка посадки</h3>}
          <h3>{service.name}</h3>
          <p>{service.status}</p>
          {!issuance && <>
            <strong>{service.verification === 'invalid' ? 'Билет недействителен' :
              service.verification === 'unknown' ? 'Статус билета неизвестен' :
              service.verification === 'valid' ? 'Билет действителен' : 'Проверка не завершена'}</strong>
            {service.checkedAt && <p>Последняя проверка <time dateTime={service.checkedAt}>{formatTime(service.checkedAt)}</time> МСК</p>}
          </>}
          {issuance && ticket.callStatus && <p>Тестовый звонок · {callStatus[ticket.callStatus]}</p>}
          {issuance && <strong>{service.pending ? 'Возврат в обработке' :
            service.cancelledFree ? 'Отмена подтверждена, возврат не требуется' :
            service.refunded ? 'Возврат подтвержден' : service.verified ? 'Услуга проверена' :
            service.confirmed ? 'Использование подтверждено' : 'Результат не подтвержден'}</strong>}
        </>}
        {!('serviceId' in ticket) && <CaseDetails item={ticket} />}
        {can('check') && <p>Срок истек. Доступна только сверка статуса у поставщика.</p>}
        <div className="support-actions">
          {(['clarify', 'call', 'issue', 'check'] as const).filter(can).map(action =>
            <Button size="sm" key={action} onClick={() => submit({ action })}>{labels[action]}</Button>)}
          {can('refund') && <Button size="sm" onClick={() => select({ action: 'refund' })}>{labels.refund}</Button>}
        </div>
        {selection?.fields && <div role="alert">
          <strong>Проверьте действие «{labels[selection.command.action]}»</strong>
          {Object.entries(selection.fields).map(([field, message]) => <p key={field}>{message}</p>)}
        </div>}
        {selection?.command.action === 'refund' && can('refund') && <div className="support-option">
          <p>Запросить статус существующего возврата у провайдера? Новая выплата не создается.</p>
          <Button size="sm" onClick={() => submit(selection.command)}>Подтвердить</Button>
          <button className="support-link" onClick={() => select()}>Назад</button>
        </div>}
        {showClose && <div className="support-option">
          {!can('close') && <p>Для закрытия нужно подтвердить результат по этой услуге.</p>}
          <Button size="sm" disabled={!can('close')} onClick={() => submit({ action: 'close' })}>{labels.close}</Button>
        </div>}
      </div>
    </div>
  </section>
}
