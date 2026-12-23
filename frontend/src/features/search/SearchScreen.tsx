import { useEffect, useRef, useState } from 'react'
import { Mail, RotateCcw } from 'lucide-react'
import { Button } from '@/components/ui/button'
import { SearchForm } from './SearchForm'
import { searchErrors, validCities, type Choice, type Dictionaries, type Errors, type Search } from './search'
import './search.css'

const endpoint = '/api/v1/adventure'

type SearchPage = {
  revision: number
  dictionaries: Dictionaries
} & (
  | { stage: 'form' }
  | { stage: 'offers'; offers: unknown[]; search: Search }
)

function isText(value: unknown): value is string {
  return typeof value === 'string' && value.trim().length > 0
}

function validCatalog(data: Dictionaries) {
  const choices = (list: Choice[]) => Array.isArray(list) && list.length > 0 &&
    list.every(item => isText(item?.id) && isText(item?.label)) &&
    new Set(list.map(item => item.id)).size === list.length
  return isText(data?.catalogVersion) && [data.cities, data.moods, data.transports].every(choices) &&
    validCities(data.originCityIds, data.cities) && data.originCityIds.length > 0
}

async function getPage(response: Response): Promise<SearchPage> {
  if (response.status !== 200) throw new Error('Сервис временно недоступен.')
  const page = await response.json()
  if (page?.stage !== 'form' && page?.stage !== 'offers') {
    throw new Error('Анкета недоступна на этом этапе поездки.')
  }
  if (!Number.isSafeInteger(page.revision) || page.revision < 0 || !validCatalog(page.dictionaries) ||
      (page.stage === 'offers' && (!Array.isArray(page.offers) || page.offers.length > 3 ||
        !page.search || Object.keys(searchErrors(page.search, page.dictionaries)).length > 0))) {
    throw new Error('Не удалось прочитать параметры поездки.')
  }
  return page
}

function resultTitle(count: number) {
  if (count === 0) return 'Подходящих направлений пока нет'
  return count === 1 ? 'Найдено 1 направление' : 'Найдено ' + count + ' направления'
}

export function SearchScreen() {
  const [page, setPage] = useState<SearchPage>()
  const [editingRevision, setEditingRevision] = useState<number>()
  const [busy, setBusy] = useState(false)
  const [warning, setWarning] = useState('')
  const [attempt, setAttempt] = useState(0)
  const request = useRef<AbortController | null>(null)
  const screen = useRef<HTMLDivElement>(null)

  useEffect(() => {
    const controller = new AbortController()
    request.current = controller
    async function read() {
      try {
        const response = await fetch(endpoint, {
          cache: 'no-store',
          credentials: 'same-origin',
          signal: AbortSignal.any([controller.signal, AbortSignal.timeout(8_000)]),
        })
        const next = await getPage(response)
        if (!controller.signal.aborted) {
          setPage(next)
          setWarning('')
        }
      } catch {
        if (!controller.signal.aborted) setWarning('Не удалось загрузить условия поездки.')
      } finally {
        if (!controller.signal.aborted) {
          request.current = null
          setBusy(false)
        }
      }
    }
    void read()
    return () => request.current?.abort()
  }, [attempt])

  const showOffers = page?.stage === 'offers' && page.revision !== editingRevision
  useEffect(() => {
    if (page || warning) {
      screen.current?.querySelector<HTMLElement>(warning ? '[role="alert"]' : 'h1')?.focus()
    }
  }, [page, showOffers, warning])

  async function submit(search: Search): Promise<Errors | undefined> {
    if (!page || request.current || warning) return
    const controller = new AbortController()
    request.current = controller
    setBusy(true)
    try {
      const response = await fetch(endpoint + '/search', {
        method: 'PUT',
        credentials: 'same-origin',
        headers: { 'Content-Type': 'application/json' },
        signal: AbortSignal.any([controller.signal, AbortSignal.timeout(8_000)]),
        body: JSON.stringify({ ...search, revision: page.revision }),
      })
      if (controller.signal.aborted) return
      if (response.status === 422) {
        const error = await response.json()
        const fields = error?.fields
        if (fields && typeof fields === 'object' && !Array.isArray(fields) &&
            Object.keys(fields).length && Object.values(fields).every(isText)) return fields
        return { body: 'Проверьте условия поездки.' }
      }
      if (response.status === 401 || response.status === 409) {
        setWarning(response.status === 401 ? 'Сессия завершилась.' : 'Условия поездки изменились.')
        return
      }
      const next = await getPage(response)
      if (next.stage !== 'offers' || next.revision !== page.revision + 1) throw new Error('Нет подтверждения')
      if (!controller.signal.aborted) {
        setPage(next)
      }
    } catch {
      if (!controller.signal.aborted) {
        setWarning('Не удалось подтвердить поиск. Обновите данные, чтобы проверить результат.')
      }
    } finally {
      if (!controller.signal.aborted) {
        request.current = null
        setBusy(false)
      }
    }
  }

  return (
    <div className="trip-screen" ref={screen}>
      {warning && (
        <div className="trip-recovery" role="alert" tabIndex={-1}>
          {warning}
          <Button type="button" size="sm" disabled={busy}
            onClick={() => { setBusy(true); setAttempt(value => value + 1) }}>
            <RotateCcw size={16} aria-hidden="true" /> Обновить данные
          </Button>
        </div>
      )}
      {!page && !warning && <p role="status">Загружаем условия поездки…</p>}
      {page && (showOffers ? (
        <div className="trip-result">
          <Mail size={48} aria-hidden="true" />
          <h1 tabIndex={-1}>{resultTitle(page.offers.length)}</h1>
          {page.offers.length < 3 && (
            <p>Попробуйте изменить даты, бюджет или время в пути и повторить поиск.</p>
          )}
          <Button onClick={() => setEditingRevision(page.revision)}>Изменить условия</Button>
        </div>
      ) : (
        <SearchForm key={page.dictionaries.catalogVersion + ':' + page.revision} data={page.dictionaries}
          initial={page.stage === 'offers' ? page.search : undefined}
          busy={busy && !warning} blocked={!!warning} onSearch={submit} />
      ))}
    </div>
  )
}
