import { useEffect, useRef, useState } from 'react'
import { Button } from '@/components/ui/button'
import { Conflict, InvalidCommand, type Access } from './access'
import {
  caseStatus, execute, findTicket, readPage, readCard, sameTicket, subject,
  type Card, type Command, type Page, type Ticket,
} from './cases'
import { CaseCard, type Selection } from './CaseCard'
import { formatTime } from './time'

type View = { page: Page } | { card: Card; selection?: Selection } | { error: string; retry?: Ticket }
const unavailable = { error: 'Обращение больше не доступно в очереди.' }

async function openCard(access: Access, ticket: Ticket): Promise<View> {
  const card = await readCard(access, ticket)
  return card ? { card } : unavailable
}

async function reload(access: Access, id: string, previous?: Ticket): Promise<View> {
  const ticket = await findTicket(access, id)
  if (!ticket) return unavailable
  if (previous && !sameTicket(previous, ticket)) throw new Error()
  return openCard(access, ticket)
}

export function CaseQueue({ access }: { access: Access }) {
  const [view, setView] = useState<View>()
  const [busy, setBusy] = useState(true)
  const [notice, setNotice] = useState('')
  const lock = useRef(false)

  useEffect(() => {
    let current = true
    async function start() {
      try {
        const initialId = new URLSearchParams(location.search).get('support')
        const next = initialId ? await reload(access, initialId) : { page: await readPage(access) }
        if (current) setView(next)
      } catch {
        if (current) setView({ error: 'Не удалось загрузить обращение. Обновите очередь.' })
      } finally {
        if (current) setBusy(false)
      }
    }
    void start()
    return () => { current = false }
  }, [access])

  async function run(load: () => Promise<View>, retry?: Ticket) {
    if (lock.current || access.signal.aborted) return
    lock.current = true
    setBusy(true)
    setNotice('')
    try {
      await access.activity()
      const next = await load()
      if (access.signal.aborted) return
      if (!('error' in next)) {
        const url = new URL(location.href)
        url.searchParams.set('support', 'card' in next ? next.card.ticket.caseId : '')
        if (url.href !== location.href) history.replaceState(history.state, '', url)
      }
      setView(next)
    } catch {
      if (!access.signal.aborted) setView(retry
        ? { error: 'Не удалось проверить обращение ' + retry.caseId + '. Обновите карточку для проверки результата.', retry }
        : { error: 'Не удалось проверить состояние. Обновите очередь перед следующим действием.' })
    } finally {
      lock.current = false
      if (!access.signal.aborted) setBusy(false)
    }
  }

  function showQueue() {
    void run(async () => ({ page: await readPage(access) }))
  }

  function refreshCard(ticket: Ticket) {
    void run(() => reload(access, ticket.caseId, ticket), ticket)
  }

  function send(card: Card, command: Command) {
    const { ticket } = card
    void run(async () => {
      let result: Ticket
      try {
        result = await execute(access, card, command)
      } catch (error) {
        if (access.signal.aborted) throw error
        if (error instanceof InvalidCommand) return { card, selection: { command, fields: error.fields } }
        const conflict = command.action === 'check'
          ? 'Сверка не подтверждена. Проверьте обновленные данные услуги.'
          : 'Состояние изменилось. Сверьте данные перед следующим действием.'
        setNotice(error instanceof Conflict
          ? conflict
          : 'Ответ не подтвержден. Обновите карточку для проверки результата. Команда не повторялась.')
        return reload(access, ticket.caseId, ticket)
      }
      setNotice(command.action === 'refund'
        ? 'Сверка запрошена. Обновите карточку для проверки статуса.'
        : 'Команда принята. Проверьте результат по услуге.')
      if (command.action === 'call' && !('callStatus' in result && result.callStatus)) {
        return reload(access, ticket.caseId, ticket)
      }
      return openCard(access, result)
    }, ticket)
  }

  const retry = view && 'error' in view ? view.retry : undefined
  return <>
    <p role="status" className="support-feedback">{busy ? 'Проверяем данные…' : notice}</p>
    <fieldset disabled={busy} aria-busy={busy}>
      {view && 'error' in view && <section>
        <p role="alert">{view.error}</p>
        {retry && <Button size="sm" onClick={() => refreshCard(retry)}>Обновить карточку</Button>}
        <Button size="sm" onClick={showQueue}>Обновить очередь</Button>
      </section>}
      {view && 'page' in view && <section>
        <div className="support-row">
          <h2>Очередь поддержки</h2>
          <Button size="sm" onClick={showQueue}>Обновить</Button>
        </div>
        {view.page.items.length === 0 && <p>Обращений пока нет.</p>}
        {view.page.items.map(ticket => <button className="support-entry" key={ticket.caseId}
          onClick={() => refreshCard(ticket)}>
          <strong>Обращение {ticket.caseId}</strong>
          <span>Заказ {ticket.orderId} · {subject(ticket)}</span>
          <span>{caseStatus[ticket.status]}{'deadline' in ticket && ' · До ' + formatTime(ticket.deadline)}</span>
        </button>)}
        {view.page.nextCursor && <Button size="sm" onClick={() => void run(async () => {
          const next = await readPage(access, view.page.nextCursor)
          const items = new Map([...view.page.items, ...next.items].map(item => [item.caseId, item]))
          return { page: { items: [...items.values()], nextCursor: next.nextCursor } }
        })}>Показать еще</Button>}
      </section>}
      {view && 'card' in view && <CaseCard key={view.card.ticket.caseId} card={view.card} session={access.session}
        back={showQueue} refresh={() => refreshCard(view.card.ticket)}
        selection={busy ? undefined : view.selection}
        select={command => setView({ card: view.card, selection: command && { command } })}
        submit={command => send(view.card, command)} />}
    </fieldset>
  </>
}
