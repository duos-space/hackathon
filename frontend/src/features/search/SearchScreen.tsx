import { useEffect, useRef, useState, useSyncExternalStore } from 'react'
import { RotateCcw } from 'lucide-react'
import type { Adventure, SearchPage } from '@/api/adventure'
import type { createAdventureClient } from '@/api/client'
import { RestartDialog } from '@/components/RestartDialog'
import type { Errors, Search } from '@/api/search'
import { Button } from '@/components/ui/button'
import { Envelopes, type EnvelopeSelection } from '@/features/envelopes/Envelopes'
import { RoutePreview } from '@/features/envelopes/RoutePreview'
import type { Session } from '@/features/account/client'
import { CheckoutScreen } from '@/features/checkout/CheckoutScreen'
import { FinishedScreen } from '@/features/trip/FinishedScreen'
import { TripScreen } from '@/features/trip/TripScreen'
import { DemoRoute } from './DemoRoute'
import { SearchForm } from './SearchForm'
import './search.css'

type Props = EnvelopeSelection & {
  page: SearchPage
  busy: boolean
  onSearch: (search: Search) => Promise<Errors | undefined>
}

function SearchStep({ page, busy, onSearch, ...selection }: Props) {
  const [editing, setEditing] = useState(false)
  const showOffers = page.stage === 'offers' && !editing
  const container = useRef<HTMLDivElement>(null)

  useEffect(() => {
    container.current?.querySelector('h1')?.focus()
  }, [page, showOffers])

  return (
    <div ref={container}>
      {showOffers ? (
        <Envelopes revision={page.revision} offers={page.offers} {...selection} onEdit={() => setEditing(true)} />
      ) : (
        <SearchForm data={page.dictionaries}
          initial={page.stage === 'offers' ? page.search : undefined}
          busy={busy} blocked={selection.blocked} onSearch={onSearch} />
      )}
    </div>
  )
}

export function SearchScreen({ client, session, checkingAccount, aboutOpen, onStageChange }: {
  client: ReturnType<typeof createAdventureClient>
  session?: Session
  checkingAccount?: boolean
  aboutOpen: boolean
  onStageChange?: (stage?: Adventure['stage']) => void
}) {
  const {
    adventure: page, generation, envelopeNumber, pending, paused, warning,
    sessionVersion, tripVersion, readVersion, tracking, positionTime,
  } = useSyncExternalStore(client.subscribe, client.getSnapshot)
  const alert = useRef<HTMLDivElement>(null)
  const restartKey = sessionVersion + ':' + page?.revision
  const [restartSession, setRestartSession] = useState<string>()
  const blocked = !!pending || !!warning
  const demo = import.meta.env.MODE === 'game-demo'
  const searching = page?.stage === 'form' || page?.stage === 'offers'

  useEffect(() => { onStageChange?.(page?.stage) }, [onStageChange, page?.stage])

  useEffect(() => {
    let mounted = true
    queueMicrotask(() => { if (mounted) void client.load() })
    window.addEventListener('offline', client.disconnect)
    window.addEventListener('online', client.reconnect)
    return () => {
      mounted = false
      window.removeEventListener('offline', client.disconnect)
      window.removeEventListener('online', client.reconnect)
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
        searching ? (
          <SearchStep generation={generation ?? ''} onReload={() => void client.load()} key={[sessionVersion, page.dictionaries.catalogVersion, page.revision].join(':')}
            page={page} busy={pending === 'search'} blocked={blocked}
            opening={pending === 'reveal' ? envelopeNumber : undefined}
            onReveal={offerId => client.send(page, { action: 'reveal', data: { offerId } })}
            onSearch={data => client.send(page, { action: 'search', data })} />
        ) : page.stage === 'travelling' ? (
          <TripScreen
            key={JSON.stringify([sessionVersion, tripVersion, page.route.destination, ...page.route.points.map(p => p.pointId)])} readVersion={readVersion}
            page={page} paused={paused || aboutOpen || restartSession === restartKey}
            geometry={tracking?.map} positionTime={positionTime}
            pending={pending} recovery={recovery} recoveryRef={alert}
            onFinish={() => client.send(page, { action: 'finish' })}
            onAnswer={(pointId, answerIds) => client.send(page, { action: 'answer', data: { pointId, answerIds } })}
            onAdvance={() => client.send(page, { action: 'advance' })} />
        ) : page.stage === 'finished' ? (
          <FinishedScreen page={page} blocked={blocked} restarting={pending === 'restart'}
            onRestart={() => client.send(page, { action: 'restart' })} />
        ) : demo ? (
          generation && <DemoRoute key={[sessionVersion, generation, page.revision, session?.offlineBinding].join(':')}
            selection={{ generation, revision: page.revision, destination: page.route.destination }}
            signedIn={session?.role === 'user'} blocked={blocked || !!checkingAccount} starting={pending === 'start'}
            onBack={() => void client.send(page, { action: 'back' })}
            onStart={() => void client.send(page, { action: 'start', demo: true,
              owner: session?.role === 'user' ? session : undefined })}>
            <RoutePreview route={page.route} envelopeNumber={envelopeNumber} demo />
          </DemoRoute>
        ) : (
          generation && <CheckoutScreen key={[sessionVersion, readVersion, page.revision].join(':')}
            checkoutDraft={client.checkoutDraft} page={page} session={session} generation={generation} envelopeNumber={envelopeNumber}
            blocked={blocked} onReload={() => void client.load()}
            onStart={checkout => void client.send(page, { action: 'start', checkout })}
            onBack={() => void client.send(page, { action: 'back' })}
            onRestart={() => client.send(page, { action: 'restart' })} />
        )
      )}
      {page && page.stage !== 'finished' && (page.stage !== 'revealed' || demo) && (
        <div className="mt-4 flex flex-wrap justify-end gap-3">
          <RestartDialog key={restartKey} disabled={blocked}
            onOpenChange={open => setRestartSession(open ? restartKey : undefined)}
            onRestart={() => client.send(page, { action: 'restart' })}>
            <Button size="sm" variant="outline" className="bg-[#142451]/95 hover:bg-[#233c77]" disabled={blocked}>
              <RotateCcw size={16} aria-hidden="true" />
              {pending === 'restart' ? 'Начинаем заново…' :
                page.stage === 'revealed' ? 'Вернуться к подбору' : 'Начать заново'}
            </Button>
          </RestartDialog>
        </div>
      )}
    </div>
  )
}
