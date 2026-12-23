import { useEffect, useRef, useState, useSyncExternalStore } from 'react'
import { LoaderCircle, RotateCcw } from 'lucide-react'
import { createAdventureClient } from '@/api/client'
import type { Journey } from '@/api/adventure'
import { AppShell } from '@/components/AppShell'
import { Button } from '@/components/ui/button'
import { SearchScreen } from '@/features/search/SearchScreen'
import { RestartDialog } from './RestartDialog'

const stageTitles = {
  revealed: 'Направление открыто',
  travelling: 'Поездка идет',
  finished: 'Поездка завершена',
}

function JourneyStatus({ page, paused }: { page: Journey; paused: boolean }) {
  const title = useRef<HTMLHeadingElement>(null)
  useEffect(() => { title.current?.focus() }, [page.stage])
  const { stage, position, route, passport } = page
  const cards = passport.length === 1 ? 'открытка' : passport.length > 1 && passport.length < 5 ? 'открытки' : 'открыток'
  return (
    <section className="mx-auto mt-[5vh] max-w-xl rounded-3xl border border-white/20 bg-[#0a2053]/90 p-6 text-center shadow-xl sm:p-9">
      <h1 ref={title} tabIndex={-1} className="text-balance font-bold text-primary">
        {stageTitles[stage]}
      </h1>
      <p className="mt-5 text-3xl font-bold">{route.destination}</p>
      {stage === 'travelling' && position > 0 && (
        <p className="mt-2 text-lg">{route.points[position - 1]?.name}</p>
      )}
      <p className="mt-5 text-blue-100">Пройдено {position} из {route.points.length} остановок</p>
      <p className="mt-1 text-blue-100">В паспорте {passport.length} {cards}</p>
      {stage === 'travelling' && paused && (
        <p role="status" className="mt-4">
          {position === route.points.length ? 'Поезд прибыл' : 'Движение приостановлено'}
        </p>
      )}
    </section>
  )
}

export function AdventurePage() {
  const [client] = useState(createAdventureClient)
  const { adventure: page, pending, paused, warning, sessionLost } = useSyncExternalStore(
    client.subscribe, client.getSnapshot,
  )
  const [restartError, setRestartError] = useState('')
  const alert = useRef<HTMLDivElement>(null)
  const message = warning || restartError
  const blocked = !!pending || !!warning

  useEffect(() => {
    // StrictMode повторно подключает эффект. Первый GET может создать сессию.
    let mounted = true
    queueMicrotask(() => { if (mounted) void client.load() })
    return () => {
      mounted = false
      client.dispose()
    }
  }, [client])

  useEffect(() => {
    if (message && !pending) alert.current?.focus()
  }, [message, pending])

  async function restart() {
    if (!page) return
    setRestartError('')
    const errors = await client.send(page, { action: 'restart' })
    if (errors) setRestartError(Object.values(errors).join(' '))
  }

  return (
    <AppShell actions={page && !sessionLost && <RestartDialog disabled={blocked} onConfirm={restart} />}>
      <div className="trip-screen">
        {message && (
          <div className="trip-recovery" role="alert" tabIndex={-1} ref={alert}>
            {message}
            {warning && (
              <Button size="sm" disabled={!!pending} onClick={() => void client.load()}>
                <RotateCcw size={16} aria-hidden="true" />
                {pending === 'read' ? 'Загружаем данные' : 'Обновить данные'}
              </Button>
            )}
          </div>
        )}
        {(!page && !message || pending === 'restart') && (
          <p role="status" className="flex items-center justify-center gap-2">
            <LoaderCircle className="animate-spin" aria-hidden="true" />
            {pending === 'restart' ? 'Начинаем заново…' : 'Загружаем поездку…'}
          </p>
        )}
        {page && !sessionLost && (
          page.stage === 'form' || page.stage === 'offers' ? (
            <SearchScreen page={page} busy={pending === 'search'} blocked={blocked}
              onSearch={data => {
                setRestartError('')
                return client.send(page, { action: 'search', data })
              }} />
          ) : (
            <JourneyStatus page={page} paused={paused} />
          )
        )}
      </div>
    </AppShell>
  )
}
