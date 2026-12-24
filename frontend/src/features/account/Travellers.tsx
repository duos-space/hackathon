import { useEffect, useRef, useState, type Dispatch, type SetStateAction } from 'react'
import { isText } from '@/api/adventure'
import { accountRequest, segment } from './client'

type Profile = { demoProfileId: string; displayName: string; category: 'adult' | 'child' }
type Traveller = Profile & { travellerId: string }
type Page = { items: Traveller[]; nextCursor?: string }
type Action = { kind: 'add' } | { kind: 'edit' | 'delete'; person: Traveller }

function validProfile(person: Profile) {
  return isText(person?.displayName) && isText(person.demoProfileId) &&
    ['adult', 'child'].includes(person.category)
}

function label(person: Profile) {
  return person.displayName + ' · ' + (person.category === 'adult' ? 'взрослый' : 'ребенок')
}

async function loadPage(cursor?: string, signal?: AbortSignal) {
  const query = cursor ? '?cursor=' + encodeURIComponent(cursor) : ''
  const page = await accountRequest<Page>('/travellers' + query, { signal })
  if (!Array.isArray(page.items) || !page.items.every(item => validProfile(item) && isText(item.travellerId)) ||
      (page.nextCursor !== undefined && (!isText(page.nextCursor) || page.nextCursor === cursor))) {
    throw new Error('Не удалось прочитать список путешественников.')
  }
  return page
}

export function Travellers({ selected, onSelect, disabled, onLateSave }: {
  selected: string[]
  onSelect: Dispatch<SetStateAction<string[]>>
  onLateSave: () => void
  disabled: boolean
}) {
  const [page, setPage] = useState<Page>({ items: [] })
  const [profiles, setProfiles] = useState<Profile[]>([])
  const [action, setAction] = useState<Action>()
  const [busy, setBusy] = useState(true)
  const [error, setError] = useState('')
  const [refresh, setRefresh] = useState(0)
  const mounted = useRef(false)

  useEffect(() => {
    mounted.current = true
    const controller = new AbortController()
    const signal = controller.signal
    loadPage(undefined, signal).then(result => {
      if (!signal.aborted) setPage(result)
    }).catch(e => {
      if (!signal.aborted) setError(e.message)
    }).finally(() => { if (!signal.aborted) setBusy(false) })
    return () => {
      mounted.current = false
      controller.abort()
    }
  }, [refresh])

  async function run(work: () => Promise<void>) {
    if (disabled || busy) return
    setBusy(true)
    try {
      await work()
    } catch (e) {
      setAction(undefined)
      setError((e as Error).message)
    } finally {
      setBusy(false)
    }
  }

  function open(next: Action) {
    return run(async () => {
      if (next.kind !== 'delete') {
        const data = await accountRequest<{ profiles: Profile[] }>('/checkout')
        if (!Array.isArray(data.profiles) || !data.profiles.length || !data.profiles.every(validProfile)) {
          throw new Error('Каталог вымышленных профилей недоступен.')
        }
        setProfiles(data.profiles)
      }
      setAction(next)
    })
  }

  function save(change: Action, demoProfileId: string) {
    return run(async () => {
      const id = change.kind === 'add' ? undefined : change.person.travellerId
      const path = id ? '/travellers/' + segment(id) : '/travellers'
      if (change.kind === 'delete') {
        await accountRequest(path, { method: 'DELETE' })
        setPage({ ...page, items: page.items.filter(item => item.travellerId !== id) })
      } else {
        const person = await accountRequest<Traveller>(path, {
          method: id ? 'PUT' : 'POST', body: JSON.stringify({ demoProfileId }),
        })
        if (!validProfile(person) || !isText(person.travellerId) || person.demoProfileId !== demoProfileId ||
            (id && person.travellerId !== id)) throw new Error('Проверьте результат изменения в списке.')
        setPage({ ...page, items: id ? page.items.map(item => item.travellerId === id ? person : item)
          : [person, ...page.items.filter(item => item.travellerId !== person.travellerId)] })
      }
      if (id) onSelect(current => current.filter(value => value !== id))
      // В новом разделе список мог загрузиться до завершения старой записи.
      if (!mounted.current) onLateSave()
      setAction(undefined)
    })
  }

  if (error) return <div className="account-stack">
    <p role="alert">{error}</p>
    <button className="account-secondary" disabled={disabled} onClick={() => {
      setBusy(true)
      setError('')
      onSelect([])
      setRefresh(refresh + 1)
    }}>Обновить список</button>
  </div>

  return <fieldset disabled={disabled || busy} className="account-stack min-w-0">
    <p>Выбирайте только вымышленные профили. Изменения не затронут выписанные билеты.</p>
    {busy && <p role="status">Загружаем данные…</p>}
    {action ? <form className="account-stack" onSubmit={event => {
      event.preventDefault()
      void save(action, String(new FormData(event.currentTarget).get('profile')))
    }}>
      {action.kind === 'delete' ? <p>Удалить из профиля запись «{action.person.displayName}»?</p> :
        <label>Вымышленный профиль
          <select name="profile" required defaultValue={action.kind === 'edit' ? action.person.demoProfileId : ''}>
            <option value="" disabled>Выберите из каталога</option>
            {profiles.map(item => <option value={item.demoProfileId} key={item.demoProfileId}>{label(item)}</option>)}
          </select>
        </label>}
      <button className="account-primary">{action.kind === 'delete' ? 'Подтвердить удаление' : 'Сохранить'}</button>
      <button type="button" className="account-secondary" onClick={() => setAction(undefined)}>Отмена</button>
    </form> : <>
      <button className="account-primary" onClick={() => open({ kind: 'add' })}>Добавить путешественника</button>
      {!busy && !page.items.length ? <p>В списке пока никого нет.</p> :
        <p aria-live="polite">Выбрано путешественников - {selected.length}</p>}
      {page.items.map(person => <div className="account-card account-stack" key={person.travellerId}>
        <label className="flex items-center gap-3">
          <input type="checkbox" className="size-5 shrink-0" checked={selected.includes(person.travellerId)}
            onChange={event => onSelect(event.target.checked ? [...selected, person.travellerId] :
              selected.filter(id => id !== person.travellerId))} />
          {label(person)}
        </label>
        <div className="flex flex-wrap gap-2">
          <button className="account-secondary" onClick={() => open({ kind: 'edit', person })}>Изменить</button>
          <button className="account-secondary" onClick={() => open({ kind: 'delete', person })}>Удалить</button>
        </div>
      </div>)}
      {page.nextCursor && <button className="account-secondary" onClick={() => run(async () => {
        const next = await loadPage(page.nextCursor)
        const ids = new Set(page.items.map(item => item.travellerId))
        setPage({ ...next, items: [...page.items, ...next.items.filter(item => !ids.has(item.travellerId))] })
      })}>Показать еще</button>}
    </>}
  </fieldset>
}
