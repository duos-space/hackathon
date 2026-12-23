import { useState } from 'react'
import { CircleUserRound, LogOut, X } from 'lucide-react'
import { Dialog } from 'radix-ui'
import { Button } from '@/components/ui/button'
import type { useAccount } from './useAccount'
import { Travellers } from './Travellers'
import { Trips } from './Trips'
import './account.css'

type Account = ReturnType<typeof useAccount>

function Login({ account }: { account: Account }) {
  const [register, setRegister] = useState(false)
  return (
    <form className="account-stack" onSubmit={event => {
      event.preventDefault()
      const data = new FormData(event.currentTarget)
      void account.login(register, String(data.get('login')).trim(), String(data.get('password')))
    }}>
      <p>Используйте только вымышленные данные для демо.</p>
      <label>Логин
        <input name="login" autoComplete="username" required pattern=".*\S.*" />
      </label>
      <label>Пароль
        <input name="password" type="password" required autoComplete={register ? 'new-password' : 'current-password'} />
      </label>
      <button disabled={account.busy} className="account-primary">
        {register ? 'Зарегистрироваться' : 'Войти'}
      </button>
      <button disabled={account.busy} type="button" className="account-secondary"
        onClick={() => setRegister(!register)}>
        {register ? 'Войти' : 'Зарегистрироваться'}
      </button>
    </form>
  )
}

const sections = [
  ['/profile', 'Профиль'], ['/travellers', 'Путешественники'], ['/trips', 'Мои поездки'],
] as const
const roles = { user: 'Путешественник', manager: 'Менеджер', supervisor: 'Супервайзер' }

function tripFromPath(path: string) {
  const id = path.split('/')[3]
  if (!id) return
  try { return decodeURIComponent(id) } catch { return }
}

function Personal({ account }: { account: Account }) {
  const { session, path, navigate, busy } = account
  const [selected, setSelected] = useState<string[]>([])
  const [lastTrip, setLastTrip] = useState('/trips')
  if (!session) return null
  const section = path.startsWith('/trips') ? '/trips' : path === '/travellers' ? path : '/profile'
  function switchSection(url: string) {
    if (url === section) return
    if (section === '/trips') setLastTrip(path)
    navigate(url === '/trips' ? lastTrip : url)
  }
  return <>
    <nav className="flex flex-wrap gap-2" aria-label="Разделы аккаунта">
      {sections.map(([url, title]) =>
        <button key={url} className="account-secondary" aria-current={section === url ? 'page' : undefined}
          disabled={busy} onClick={() => switchSection(url)}>{title}</button>)}
    </nav>
    {section === '/profile' && <>
      <div className="account-card">
        <p className="text-xl font-bold">{session.displayName}</p>
        <p>{roles[session.role]}</p>
      </div>
      <p>Выбрано путешественников - {selected.length}</p>
      <Dialog.Close className="account-primary">Вернуться в игру</Dialog.Close>
    </>}
    {section === '/travellers' &&
      <Travellers selected={selected} onSelect={setSelected} disabled={busy} />}
    {section === '/trips' &&
      <fieldset className="min-w-0" disabled={busy}>
        <Trips key={path} owner={session} tripId={tripFromPath(path)} navigate={navigate} recovery={account.gameRecovery}
          period={path.startsWith('/trips/past') ? 'past' : 'current'} onResume={account.resume} />
      </fieldset>}
    <button className="account-secondary flex items-center justify-center gap-2" disabled={busy}
      onClick={account.logout}><LogOut size={18} aria-hidden="true" /> Выйти</button>
  </>
}

export function LogoutStatus({ account }: { account: Account }) {
  if (account.logoutState === 'pending') return <p role="status">Завершаем сеанс…</p>
  return <>
    <p role="alert">Не удалось подтвердить выход на сервере. Восстановите связь и повторите выход.</p>
    <Button size="sm" onClick={account.logout}>Повторить выход</Button>
  </>
}

export function AccountMenu({ account }: { account: Account }) {
  const { session, path, navigate, busy, error, logoutState } = account
  const open = !!path
  const title = !session ? 'Аккаунт' : path.startsWith('/trips') ? 'Мои поездки' :
    path === '/travellers' ? 'Путешественники' : 'Профиль'
  return (
    <Dialog.Root open={open} onOpenChange={show => navigate(show ? '/account' : '')}>
      <Dialog.Trigger asChild>
        <Button size="sm" aria-label="Аккаунт" className="gap-2 px-3 sm:px-5">
          <CircleUserRound size={20} aria-hidden="true" /><span className="max-sm:sr-only">Аккаунт</span>
        </Button>
      </Dialog.Trigger>
      <Dialog.Portal>
        <Dialog.Overlay className="fixed inset-0 z-40 bg-slate-950/65" />
        <Dialog.Content className="account-panel account-stack">
          <Dialog.Title className="pr-10 text-2xl font-bold sm:text-3xl">{title}</Dialog.Title>
          <Dialog.Description className="sr-only">Личный кабинет для демонстрационных поездок</Dialog.Description>
          <Dialog.Close aria-label="Закрыть аккаунт" className="absolute top-3 right-3 rounded-full p-2">
            <X aria-hidden="true" />
          </Dialog.Close>
          {busy && <p role="status">Проверяем данные…</p>}
          {error && <div role="alert">{error}
            {!session && <button className="account-secondary mt-2 block" disabled={busy}
              onClick={account.restore}>Проверить вход</button>}
          </div>}
          {logoutState !== 'idle' ? <LogoutStatus account={account} /> :
            session ? <Personal key={JSON.stringify([session.accountId, session.offlineBinding])} account={account} /> :
            <Login account={account} />}
        </Dialog.Content>
      </Dialog.Portal>
    </Dialog.Root>
  )
}
