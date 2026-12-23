import { useEffect, useRef, useState, useSyncExternalStore } from 'react'
import { Mail, RotateCcw } from 'lucide-react'
import type { Journey, SearchPage } from '@/api/adventure'
import { createAdventureClient } from '@/api/client'
import type { Errors, Search } from '@/api/search'
import { Button } from '@/components/ui/button'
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

export function SearchScreen() {
  const [client] = useState(createAdventureClient)
  const { adventure: page, pending, paused, warning, sessionVersion } = useSyncExternalStore(
    client.subscribe, client.getSnapshot,
  )
  const alert = useRef<HTMLDivElement>(null)

  useEffect(() => {
    let mounted = true
    queueMicrotask(() => { if (mounted) void client.load() })
    return () => {
      mounted = false
      client.dispose()
    }
  }, [client])

  useEffect(() => {
    if (warning && !pending) alert.current?.focus()
  }, [warning, pending])

  return (
    <div className="trip-screen">
      {warning && (
        <div className="trip-recovery" role="alert" tabIndex={-1} ref={alert}>
          {warning}
          <Button size="sm" disabled={!!pending} onClick={() => void client.load()}>
            <RotateCcw size={16} aria-hidden="true" />
            {pending === 'read' ? 'Загружаем данные' : 'Обновить данные'}
          </Button>
        </div>
      )}
      {!page && !warning && <p role="status">Загружаем условия поездки…</p>}
      {page && (
        page.stage === 'form' || page.stage === 'offers' ? (
          <SearchStep key={[sessionVersion, page.dictionaries.catalogVersion, page.revision].join(':')}
            page={page} busy={pending === 'search'} blocked={!!pending || !!warning}
            onSearch={data => client.send(page, { action: 'search', data })} />
        ) : (
          <JourneyStatus page={page} paused={paused} />
        )
      )}
      {page?.stage === 'revealed' && (
        <div className="mx-auto mt-5 max-w-xl rounded-3xl bg-[#0a2053]/95 p-5 text-center text-white">
          <p id="demo-start-info" className="mb-3 text-sm text-blue-100">
            Демо игры по выбранному маршруту. Билеты не оформляются.
          </p>
          <Button type="button" disabled={!!pending || !!warning} aria-describedby="demo-start-info"
            onClick={() => void client.send(page, { action: 'start' })}>
            {pending === 'start' ? 'Начинаем путешествие…' : 'Начать путешествие'}
          </Button>
        </div>
      )}
    </div>
  )
}
