import { useEffect, useState } from 'react'
import { Bell, Headphones } from 'lucide-react'
import { Button } from '@/components/ui/button'
import { connect, type Access } from './access'
import { CaseQueue } from './CaseQueue'
import { OrderHistory } from './OrderHistory'
import './support.css'

type Props = { caseId: string | null; orderId: string | null }

export function SupportScreen({ caseId, orderId }: Props) {
  const staff = caseId !== null
  const [retry, setRetry] = useState(0)
  const [access, setAccess] = useState<Access>()
  const [notice, setNotice] = useState('Проверяем доступ…')

  useEffect(() => {
    let stop: (() => void) | undefined
    function restart(event?: Event) {
      stop?.()
      setAccess(undefined)
      if (event?.type === 'offline' || document.hidden || !navigator.onLine) {
        setNotice('После восстановления связи и возврата на страницу проверим доступ заново.')
        return
      }
      setNotice('Проверяем доступ…')
      stop = connect(staff, setAccess, () => {
        setAccess(undefined)
        setNotice('Не удалось подтвердить доступ. Проверьте соединение и вход в аккаунт.')
      })
    }
    function accountChanged() {
      stop?.()
      setAccess(undefined)
      setNotice('Сессия изменилась. Проверьте доступ заново.')
    }
    const channel = typeof BroadcastChannel === 'function' ? new BroadcastChannel('tutu:account') : null
    if (channel) channel.onmessage = accountChanged
    window.addEventListener('account-expired', accountChanged)
    restart()
    window.addEventListener('online', restart)
    window.addEventListener('offline', restart)
    document.addEventListener('visibilitychange', restart)
    return () => {
      stop?.()
      channel?.close()
      window.removeEventListener('account-expired', accountChanged)
      window.removeEventListener('online', restart)
      window.removeEventListener('offline', restart)
      document.removeEventListener('visibilitychange', restart)
    }
  }, [staff, retry])

  return <div className="support">
    <header>
      <a href="/">К игре</a>
      <h1>{staff ? <Headphones aria-hidden /> : <Bell aria-hidden />}
        {staff ? 'Обращения' : 'История уведомлений'}</h1>
      <p>Демонстрационный режим · Время московское</p>
    </header>
    {!access ? <section>
      <p role="status">{notice}</p>
      <Button size="sm" onClick={() => setRetry(retry + 1)}>Проверить доступ</Button>
    </section> : staff ? <CaseQueue access={access} initialId={caseId} /> :
      <OrderHistory access={access} orderId={orderId ?? ''} />}
  </div>
}
