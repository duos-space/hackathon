import { useEffect, useRef, useState } from 'react'
import { Mail } from 'lucide-react'
import type { SearchPage } from '@/api/adventure'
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

export function SearchScreen({ page, busy, blocked, onSearch }: Props) {
  const [editingRevision, setEditingRevision] = useState<number>()
  const showOffers = page.stage === 'offers' && page.revision !== editingRevision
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
          <Button disabled={blocked} onClick={() => setEditingRevision(page.revision)}>
            Изменить условия
          </Button>
        </div>
      ) : (
        <SearchForm key={page.dictionaries.catalogVersion + ':' + page.revision} data={page.dictionaries}
          initial={page.stage === 'offers' ? page.search : undefined}
          busy={busy} blocked={blocked} onSearch={onSearch} />
      )}
    </div>
  )
}
