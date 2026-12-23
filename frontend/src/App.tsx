import { useEffect, useState } from 'react'
import { AppShell } from '@/components/AppShell'
import { ConnectionStatus, type ConnectionState } from '@/components/ConnectionStatus'
import { SearchScreen } from '@/features/search/SearchScreen'
import { SupportScreen } from '@/features/support/SupportScreen'
import { StaffScreen } from '@/features/staff/StaffScreen'

export function App() {
  const query = new URLSearchParams(window.location.search)
  const [aboutOpen, setAboutOpen] = useState(false)
  const search = query.has('search')
  const [showBackground, setShowBackground] = useState(!search)
  if (query.has('staff')) return <StaffScreen />
  if (query.has('support') || query.has('notifications')) {
    return <AppShell showBackground={false}>
      <SupportScreen caseId={query.get('support')} orderId={query.get('notifications')} />
    </AppShell>
  }
  return (
    <AppShell onAboutChange={setAboutOpen} showBackground={showBackground}>
      {search ? <SearchScreen aboutOpen={aboutOpen} onSearchActive={setShowBackground} /> : <HealthCheck />}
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
