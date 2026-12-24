import { useEffect, useState } from 'react'
import type { Adventure } from '@/api/adventure'
import { AppShell } from '@/components/AppShell'
import { ConnectionStatus, type ConnectionState } from '@/components/ConnectionStatus'
import { SearchScreen } from '@/features/search/SearchScreen'
import { SupportScreen } from '@/features/support/SupportScreen'
import { createAdventureClient } from '@/api/client'
import { AccountMenu, LogoutStatus } from '@/features/account/AccountMenu'
import { useAccount } from '@/features/account/useAccount'
import { OfflineBoundary } from '@/features/offline/OfflineBoundary'
import { StaffScreen } from '@/features/staff/StaffScreen'

export function App() {
  const query = new URLSearchParams(window.location.search)
  if (query.has('staff')) return <StaffScreen />
  if (query.has('support') || query.has('notifications')) {
    const staff = query.has('support')
    const screen = <SupportScreen staff={staff} orderId={query.get('notifications')} />
    return <AppShell showBackground={false} account={<a href="/#/account">Аккаунт</a>}>
      {staff ? screen : <OfflineBoundary offline={false}>{screen}</OfflineBoundary>}
    </AppShell>
  }
  const offline = query.has('offline')
  return <AdventureApp search={query.has('search') && !offline} startInCopy={offline || !navigator.onLine} />
}

function AdventureApp({ search, startInCopy }: { search: boolean; startInCopy: boolean }) {
  const [aboutOpen, setAboutOpen] = useState(false)
  const [stage, setStage] = useState<Adventure['stage']>()
  const showBackground = !search || stage === 'form' || stage === 'offers'
  const [client] = useState(createAdventureClient)
  const [offline, setOffline] = useState(startInCopy)
  const account = useAccount(client, search, offline ? () => setOffline(false) : undefined)
  return (
    <AppShell onAboutChange={setAboutOpen} showBackground={showBackground} account={<AccountMenu account={account} />}>
      {account.logoutState !== 'idle' ? (
        !account.path && <div className="trip-recovery mx-auto max-w-lg">
          <LogoutStatus account={account} />
        </div>
      ) : (
        <OfflineBoundary offline={offline} showLink={search} mapOpen={stage === 'travelling'}>
          {search ? (
            <SearchScreen client={client} session={account.session} checkingAccount={account.busy} onStageChange={setStage}
              aboutOpen={aboutOpen || !!account.path} />
          ) : <HealthCheck />}
        </OfflineBoundary>
      )}
    </AppShell>
  )
}

function HealthCheck() {
  const [state, setState] = useState<ConnectionState>({ status: 'loading' })

  useEffect(() => {
    if (state.status !== 'loading') return

    const controller = new AbortController()
    const timeout = window.setTimeout(() => controller.abort(), 8_000)
    let active = true

    async function checkHealth() {
      try {
        const response = await fetch('/health', { signal: controller.signal, cache: 'no-store' })
        const ready = response.status === 200 && (await response.json())?.status === 'ok'
        if (active) setState(ready ? { status: 'ready' } : { status: 'error', reason: 'service' })
      } catch (error) {
        if (!active) return
        const reason = error instanceof SyntaxError ? 'service' : 'network'
        setState({ status: 'error', reason })
      } finally {
        window.clearTimeout(timeout)
      }
    }

    void checkHealth()
    return () => {
      active = false
      window.clearTimeout(timeout)
      controller.abort()
    }
  }, [state.status])

  return <ConnectionStatus state={state} onRetry={() => setState({ status: 'loading' })} />
}
