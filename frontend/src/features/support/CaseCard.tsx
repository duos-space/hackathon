import { useEffect, useState } from 'react'
import { Button } from '@/components/ui/button'
import type { Access } from './access'
import { attempts, caseStatus, type Card, type Command } from './cases'
import { formatTime } from './time'

export type Selection = { command: Command; fields?: Record<string, string> }

const labels = {
  clarify: 'Уточнить сведения', call: 'Тестовый звонок', issue: 'Оформить вручную',
  reissue: 'Переоформить', replace: 'Оформить замену', cancel: 'Отменить услугу',
  refund: 'Оформить возврат', close: 'Закрыть обращение',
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

function Replacement({ item, submit }: {
  item: Card['ticket']['replacements'][number]
  submit: Props['submit']
}) {
  const [expired, setExpired] = useState(() => Date.parse(item.validUntil) <= Date.now())
  useEffect(() => {
    const remaining = Math.max(0, Date.parse(item.validUntil) - Date.now())
    const timer = window.setTimeout(() => setExpired(true), remaining)
    return () => window.clearTimeout(timer)
  }, [item.validUntil])

  return <div className="support-option">
    <h3>Согласованная замена</h3>
    <p>{item.description}</p>
    <p>До {formatTime(item.validUntil)}</p>
    <Button size="sm" disabled={expired} onClick={() => submit({ action: 'replace', replacementId: item.replacementId })}>
      {expired ? 'Срок замены истек' : labels.replace}
    </Button>
  </div>
}

export function CaseCard({ card: { ticket, service }, session, back, refresh, submit, selection, select }: Props) {
  const can = (right: string) => session.role === 'supervisor' || session.permissions.includes(right)
  const confirmed = service.refunded || service.verified || service.cancelledFree
  const unresolved = !confirmed && !service.pending
  const selected = selection?.command
  const open = ticket.status !== 'closed'
  return <section>
    <div className="support-row">
      <button className="support-link" onClick={back}>К очереди</button>
      <Button size="sm" onClick={refresh}>Обновить</Button>
    </div>
    <h2>Обращение {ticket.caseId}</h2>
    <p>{caseStatus[ticket.status]} · До {formatTime(ticket.deadline)}</p>
    <div className="support-grid">
      <div>
        <h3>История попыток</h3>
        {ticket.attempts.length === 0 && <p>Попыток пока нет.</p>}
        <ol className="support-attempts">
          {ticket.attempts.toSorted((a, b) => b.number - a.number).map(attempt =>
            <li key={attempt.number}>
              <time dateTime={attempt.occurredAt}>{formatTime(attempt.occurredAt)}</time>
              <strong>{attempt.number ? 'Повтор ' + attempt.number : 'Первая попытка'} · {attempts[attempt.result]}</strong>
              <p>{attempt.providerReply}</p>
            </li>)}
        </ol>
      </div>
      <div className="support-service">
        <p>Заказ {ticket.orderId} · Услуга {ticket.serviceId}</p>
        <h3>{service.name}</h3>
        <p>{service.status}</p>
        <strong>{service.cancelledFree ? 'Отмена подтверждена, возврат не требуется' :
          service.refunded ? 'Возврат подтвержден' : service.pending ? 'Возврат в обработке' : service.verified
          ? 'Услуга проверена' : 'Результат не подтвержден'}</strong>
        {open && <>
          <div className="support-actions">
            {can('edit') && <>
              <Button size="sm" onClick={() => submit({ action: 'clarify' })}>{labels.clarify}</Button>
              <Button size="sm" onClick={() => submit({ action: 'call' })}>{labels.call}</Button>
            </>}
            {service.waiting && unresolved && can('issue') &&
              <Button size="sm" onClick={() => submit({ action: 'issue' })}>{labels.issue}</Button>}
            {service.canReissue && unresolved && can('reissue') &&
              <Button size="sm" onClick={() => submit({ action: 'reissue' })}>{labels.reissue}</Button>}
            {service.cancellable && can('cancel') &&
              <button className="support-link" onClick={() => select({ action: 'cancel' })}>{labels.cancel}</button>}
            {service.refundable && can('refund') &&
              <button className="support-link" onClick={() => select({ action: 'refund' })}>{labels.refund}</button>}
          </div>
          {selection?.fields && selected && <div role="alert">
            <strong>Проверьте действие «{labels[selected.action]}»</strong>
            {selected.action === 'replace' &&
              <p>{ticket.replacements.find(item => item.replacementId === selected.replacementId)?.description}</p>}
            {Object.entries(selection.fields).map(([field, message]) => <p key={field}>{message}</p>)}
          </div>}
          {(selected?.action === 'cancel' || selected?.action === 'refund') && <div className="support-option">
            <p>{selected.action === 'cancel' ? 'Отменить эту услугу?' : 'Возврат согласован с пассажиром?'}</p>
            <Button size="sm" onClick={() => submit(selected)}>Подтвердить</Button>
            <button className="support-link" onClick={() => select()}>Назад</button>
          </div>}
          {unresolved && service.canReissue && can('reissue') && ticket.replacements.map(item =>
            <Replacement key={item.replacementId} item={item} submit={submit} />)}
          {can('edit') && <div className="support-option">
            {!confirmed && <p>Закрыть обращение можно после проверки услуги или подтверждения возврата.</p>}
            <Button size="sm" disabled={!confirmed} onClick={() => submit({ action: 'close' })}>{labels.close}</Button>
          </div>}
        </>}
      </div>
    </div>
  </section>
}
