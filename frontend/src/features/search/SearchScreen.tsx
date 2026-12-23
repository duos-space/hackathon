import { useEffect, useRef, useState, useSyncExternalStore } from 'react'
import { Mail, RotateCcw } from 'lucide-react'
import type { Journey, SearchPage } from '@/api/adventure'
import { createAdventureClient } from '@/api/client'
import type { Errors, Search } from '@/api/search'
import { Button } from '@/components/ui/button'
import { CheckoutScreen } from '@/features/checkout/CheckoutScreen'
import { FinishedScreen } from '@/features/trip/FinishedScreen'
import { TripScreen } from '@/features/trip/TripScreen'
import { SearchForm } from './SearchForm'
import './search.css'

function resultTitle(count: number) {
  if (count === 0) return 'Подходящих направлений пока нет'
  return count === 1 ? 'Найдено 1 направление' : 'Найдено ' + count + ' направления'
}

type Props = {
  page: SearchPage
  busy: boolean
  blocked: boolean
  onSearch: (search: Search) => Promise<Errors | undefined>
}

function SearchStep({ page, busy, blocked, onSearch }: Props) {
  const [editing, setEditing] = useState(false)
  const showOffers = page.stage === 'offers' && !editing
  const container = useRef<HTMLDivElement>(null)

  useEffect(() => {
    container.current?.querySelector('h1')?.focus()
  }, [page, showOffers])

  return (
    <div ref={container}>
      {showOffers ? (
        <div className="trip-result">
          <Mail size={48} aria-hidden="true" />
          <h1 tabIndex={-1}>{resultTitle(page.offers.length)}</h1>
          {page.offers.length < 3 && (
            <p>Попробуйте изменить даты, бюджет или время в пути и повторить поиск.</p>
          )}
          <Button disabled={blocked} onClick={() => setEditing(true)}>
            Изменить условия
          </Button>
        </div>
      ) : (
        <SearchForm data={page.dictionaries}
          initial={page.stage === 'offers' ? page.search : undefined}
          busy={busy} blocked={blocked} onSearch={onSearch} />
      )}
    </div>
  )
}

function tripKey(page: Extract<Journey, { stage: 'travelling' }>, sessionVersion: number) {
  // В travelling только шаг и принятая попытка увеличивают ревизию.
  const attempts = page.route.points.reduce((sum, point) => sum + (point.task?.attempts ?? 0), 0)
  const startRevision = page.revision - page.position - attempts
  return JSON.stringify([sessionVersion, startRevision, page.route.destination, ...page.route.points.map(p => p.pointId)])
}

export function SearchScreen({ aboutOpen = false }: { aboutOpen?: boolean }) {
  const [client] = useState(createAdventureClient)
  const { adventure: page, generation, pending, paused, warning, sessionVersion, readVersion } = useSyncExternalStore(
    client.subscribe, client.getSnapshot,
  )
  const alert = useRef<HTMLDivElement>(null)

  useEffect(() => {
    let mounted = true
    queueMicrotask(() => { if (mounted) void client.load() })
    window.addEventListener('offline', client.disconnect)
    return () => {
      mounted = false
      window.removeEventListener('offline', client.disconnect)
      client.dispose()
    }
  }, [client])

  useEffect(() => {
    if (warning && !pending) alert.current?.focus()
  }, [warning, pending])

  const recovery = warning && (
    <div className="trip-recovery" role="alert" tabIndex={-1} ref={alert}>
      {warning}
      <Button size="sm" disabled={!!pending} onClick={() => void client.load()}>
        <RotateCcw size={16} aria-hidden="true" />
        {pending === 'read' ? 'Загружаем данные' : 'Обновить данные'}
      </Button>
    </div>
  )

  return (
    <div className="trip-screen">
      {page?.stage !== 'travelling' && recovery}
      {!page && !warning && <p role="status">Загружаем условия поездки…</p>}
      {page && (
        page.stage === 'form' || page.stage === 'offers' ? (
          <SearchStep key={[sessionVersion, page.dictionaries.catalogVersion, page.revision].join(':')}
            page={page} busy={pending === 'search'} blocked={!!pending || !!warning}
            onSearch={data => client.send(page, { action: 'search', data })} />
        ) : page.stage === 'travelling' ? (
          <TripScreen
            key={tripKey(page, sessionVersion)} readVersion={readVersion}
            page={page} paused={paused || aboutOpen}
            pending={pending} recovery={recovery}
            onFinish={() => client.send(page, { action: 'finish' })}
            onAnswer={(pointId, answerIds) => client.send(page, { action: 'answer', data: { pointId, answerIds } })}
            onAdvance={() => client.send(page, { action: 'advance' })} />
        ) : page.stage === 'finished' ? (
          <FinishedScreen page={page} blocked={!!pending || !!warning} restarting={pending === 'restart'}
            onRestart={() => client.send(page, { action: 'restart' })} />
        ) : (
          generation && <CheckoutScreen key={[sessionVersion, readVersion, page.revision].join(':')}
            selection={{ generation, revision: page.revision, destination: page.route.destination }}
            blocked={!!pending || !!warning} onReload={() => void client.load()}
            onStart={() => void client.send(page, { action: 'start' })}
            onRestart={() => void client.send(page, { action: 'restart' })} />
        )
      )}
    </div>
  )
}
