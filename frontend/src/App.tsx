import { useEffect, useState } from 'react'
import { AppShell } from '@/components/AppShell'
import { ConnectionStatus, type ConnectionState } from '@/components/ConnectionStatus'

export function App() {
  const [state, setState] = useState<ConnectionState>('loading')

  useEffect(() => {
    if (state !== 'loading') return

    const controller = new AbortController()
    const timeout = window.setTimeout(() => controller.abort(), 8_000)
    let active = true

    async function checkHealth() {
      try {
        const response = await fetch('/health', { signal: controller.signal, cache: 'no-store' })
        const ready = response.status === 200 && (await response.json())?.status === 'ok'
        if (active) setState(ready ? 'ready' : 'error')
      } catch {
        if (active) setState('error')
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
  }, [state])

  return (
    <AppShell>
      <ConnectionStatus state={state} onRetry={() => setState('loading')} />
    </AppShell>
  )
}
