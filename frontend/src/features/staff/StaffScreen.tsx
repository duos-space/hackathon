import { useRef, useState } from 'react'
import { TrainFront } from 'lucide-react'
import { StaffAccess, type StaffContext } from './StaffAccess'
import { Managers } from './Managers'
import { PaymentCases, readPaymentCases, type PaymentPage } from './PaymentCases'
import { Trips } from './Trips'
import { Conflict, InvalidInput, type Permission } from './staffApi'
import './staff.css'

export type Actions = {
  access: StaffContext
  can: (permission: Permission) => boolean
  run: (action: () => Promise<void | string>, refresh?: () => Promise<void | string>) => void
}

function Workspace({ access }: { access: StaffContext }) {
  const [team, setTeam] = useState(false)
  const [payments, setPayments] = useState<PaymentPage>()
  const [busy, setBusy] = useState(false)
  const [message, setMessage] = useState('')
  const [blocked, setBlocked] = useState(false)
  const lock = useRef(false)
  const supervisor = access.session.role === 'supervisor'
  const can = (permission: Permission) => supervisor || access.session.permissions.includes(permission)

  const run: Actions['run'] = async (action, refresh) => {
    if (lock.current || blocked || access.signal.aborted) return
    lock.current = true
    setBusy(true)
    setMessage('')
    try {
      await access.activity()
      access.signal.throwIfAborted()
      try {
        const result = await action()
        if (result) setMessage(result)
      } catch (error) {
        if (error instanceof InvalidInput) setMessage(error.message)
        else if (error instanceof Conflict && refresh) {
          const notice = await refresh()
          setMessage(notice || 'Конфликт при сохранении. Данные обновлены. Проверьте их перед изменением.')
        } else throw error
      }
    } catch {
      // При неизвестном результате не оставляем доступной прежнюю форму записи.
      setBlocked(true)
    } finally {
      lock.current = false
      setBusy(false)
    }
  }

  if (blocked) return <section className="staff-panel">
    <p role="alert">Не удалось подтвердить результат. Загрузите данные заново и проверьте их перед повтором.</p>
    <button className="staff-button" onClick={() => location.reload()}>Загрузить заново</button>
  </section>

  const actions = { access, can, run }
  return <>
    <div className="staff-row">
      <h1>{team ? 'Менеджеры' : payments ? 'Платежные обращения' : 'Поездки'}</h1>
      <p>{access.session.displayName} · {supervisor ? 'Супервайзер' : 'Менеджер'}</p>
      {!team && can('view') && <button disabled={busy} className="staff-button"
        onClick={() => run(async () => setPayments(payments ? undefined : await readPaymentCases(access)))}>
        {payments ? 'К поездкам' : 'Платежные обращения'}
      </button>}
      {supervisor && !payments && <button disabled={busy} className="staff-button"
        onClick={() => run(async () => setTeam(!team))}>{team ? 'К поездкам' : 'Управление доступом'}</button>}
    </div>
    <p role="status" className="staff-notice">{busy ? 'Проверяем данные…' : message}</p>
    <fieldset disabled={busy} aria-busy={busy}>
      {team && supervisor ? <Managers {...actions} /> : !can('view') ?
        <p className="staff-panel">Нет права на просмотр поездок. Обратитесь к супервайзеру.</p> :
        payments ? <PaymentCases {...actions} current={payments} replace={setPayments} /> : <Trips {...actions} />}
    </fieldset>
  </>
}

export function StaffScreen() {
  return <main className="staff">
    <header className="staff-row"><TrainFront aria-hidden="true" /> Туту Приключение · Служба поддержки
      <a href="/">К игре</a>
    </header>
    <StaffAccess>{access => <Workspace access={access} />}</StaffAccess>
  </main>
}
