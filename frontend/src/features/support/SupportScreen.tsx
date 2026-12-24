import { watchBinding } from '@/api/accountBinding'
import { useEffect, useState } from 'react'
import { Bell, Headphones } from 'lucide-react'
import { Button } from '@/components/ui/button'
import { connect, type Access } from './access'
import { CaseQueue } from './CaseQueue'
import { OrderHistory } from './OrderHistory'
import './support.css'

type Props = { staff: boolean; orderId: string | null }

export function SupportScreen({ staff, orderId }: Props) {
  const [retry, setRetry] = useState(0)
  const [access, setAccess] = useState<Access>()
  const [notice, setNotice] = useState('Проверяем доступ…')

  useEffect(() => {
    let stop: (() => void) | undefined
    let last: Access['session'] | undefined
    const channel = typeof BroadcastChannel === 'function' ? new BroadcastChannel('tutu:account') : null
    function restart(event?: Event, autoRetry = true) {
      stop?.()
      setAccess(undefined)
      if (event?.type === 'offline' || event?.type === 'pagehide' || document.hidden || !navigator.onLine) {
        setNotice('После восстановления связи и возврата на страницу проверим доступ заново.')
        return
      }
      setNotice('Проверяем доступ…')
      function failed() {
        setAccess(undefined)
        setNotice('Не удалось подтвердить доступ. Проверьте соединение и вход в аккаунт.')
      }
      stop = connect(staff, access => {
        last = access.session
        setAccess(access)
      }, failed, () => autoRetry ? restart(undefined, false) : failed(),
      () => channel?.postMessage('invalidated'), last)
    }
    function accountChanged() {
      stop?.()
      setAccess(undefined)
      setNotice('Сессия изменилась. Проверьте доступ заново.')
    }
    function restore(event: PageTransitionEvent) {
      if (event.persisted) restart()
    }
    const unwatch = watchBinding(value => {
      if (!value || (last && last.offlineBinding !== value)) accountChanged()
    })
    if (channel) channel.onmessage = accountChanged
    window.addEventListener('account-expired', accountChanged)
    restart()
    window.addEventListener('pagehide', restart)
    window.addEventListener('pageshow', restore)
    window.addEventListener('online', restart)
    window.addEventListener('offline', restart)
    document.addEventListener('visibilitychange', restart)
    return () => {
      stop?.()
      unwatch()
      channel?.close()
      window.removeEventListener('account-expired', accountChanged)
      window.removeEventListener('pagehide', restart)
      window.removeEventListener('pageshow', restore)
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
    </section> : staff ? <CaseQueue access={access} /> :
      <OrderHistory access={access} orderId={orderId ?? ''} />}
  </div>
}
