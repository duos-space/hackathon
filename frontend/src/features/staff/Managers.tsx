import { useState } from 'react'
import { isText } from '@/api/adventure'
import type { Actions } from './StaffScreen'
import { findInPages, isPermissions, page, pathId, permissions, request, type Permission, type Page } from './staffApi'

type Manager = { managerId: string; login: string; permissions: Permission[]; permissionsVersion: number }

function valid(manager: Manager) {
  return isText(manager?.managerId) && isText(manager.login) && isPermissions(manager.permissions) &&
    Number.isSafeInteger(manager.permissionsVersion) && manager.permissionsVersion > 0
}

export function Managers({ access, run }: Actions) {
  const [list, setList] = useState<Page<Manager>>()
  const [removing, setRemoving] = useState<Manager>()
  const [version, setVersion] = useState(0)
  const endpoint = '/staff/managers'

  function show(data?: Page<Manager>) {
    setList(data)
    setRemoving(undefined)
    setVersion(value => value + 1)
  }

  async function load(next = '') {
    const query = next ? '?' + new URLSearchParams({ cursor: next }) : ''
    show(await page(access, endpoint + query, valid))
  }

  async function refresh(manager: Manager) {
    const current = await findInPages(access, endpoint, valid, item => item.managerId === manager.managerId)
    show(current ? { items: [current] } : undefined)
    if (!current) return `Менеджер ${manager.login} не найден. Проверьте список сотрудников.`
  }

  function create(form: HTMLFormElement) {
    const input = new FormData(form)
    const login = String(input.get('login')).trim()
    if (!login) return
    run(async () => {
      const body = { login, password: input.get('password') }
      const created: Manager = await (await request(access, endpoint, { method: 'POST', body })).json()
      if (!valid(created) || created.permissions.length || created.permissionsVersion !== 1) throw new Error()
      form.reset()
      show({ items: [created] })
      return 'Менеджер создан без прав. Выберите разрешения или откройте весь список.'
    }, () => load())
  }

  function save(manager: Manager, form: HTMLFormElement) {
    const selected = new FormData(form).getAll('permission')
    if (!isPermissions(selected)) return
    run(async () => {
      const path = endpoint + '/' + pathId(manager.managerId) + '/permissions'
      const body = { permissions: selected, permissionsVersion: manager.permissionsVersion }
      const updated: Manager = await (await request(access, path, { method: 'PUT', body })).json()
      if (!valid(updated) || updated.managerId !== manager.managerId ||
          updated.permissionsVersion !== manager.permissionsVersion + 1 ||
          updated.permissions.length !== selected.length ||
          !updated.permissions.every(key => selected.includes(key))) throw new Error()
      setList(current => current && ({ ...current, items: current.items.map(item =>
        item.managerId === updated.managerId ? updated : item) }))
      setRemoving(undefined)
      return 'Права сохранены.'
    }, () => refresh(manager))
  }

  function remove(manager: Manager) {
    run(async () => {
      await request(access, endpoint + '/' + pathId(manager.managerId), { method: 'DELETE' })
      await load()
      return 'Менеджер удален.'
    }, () => refresh(manager))
  }

  return <>
    <form className="staff-panel staff-row" autoComplete="off"
      onSubmit={event => { event.preventDefault(); create(event.currentTarget) }}>
      <label>Логин<input name="login" required pattern=".*\S.*" /></label>
      <label>Пароль<input name="password" type="password" required autoComplete="new-password" /></label>
      <button className="staff-button">Создать без прав</button>
    </form>
    <div className="staff-row">
      <button className="staff-button" onClick={() => run(() => load())}>Все менеджеры</button>
      {list?.nextCursor && <button className="staff-button"
        onClick={() => run(() => load(list.nextCursor))}>Следующая страница</button>}
    </div>
    {list?.items.length === 0 && <p className="staff-panel">Менеджеров пока нет.</p>}
    {list?.items.map(manager => <form className="staff-panel" aria-label={manager.login}
      key={JSON.stringify([manager.managerId, manager.permissionsVersion, version])}
      onSubmit={event => { event.preventDefault(); save(manager, event.currentTarget) }}>
      <h2>{manager.login}</h2>
      <p>Версия прав {manager.permissionsVersion}. Для работы с поездками нужен просмотр.</p>
      <div className="staff-grid">
        {Object.entries(permissions).map(([key, title]) => <label key={key}>
          <input type="checkbox" name="permission" value={key}
            defaultChecked={manager.permissions.includes(key as Permission)} />{title}
        </label>)}
      </div>
      <div className="staff-row">
        <button className="staff-button">Сохранить права</button>
        {removing?.managerId === manager.managerId ? <>
          <p>Закрыть все сессии {manager.login} и вернуть обращения в очередь?</p>
          <button type="button" className="staff-danger" onClick={() => remove(manager)}>Подтвердить удаление</button>
          <button type="button" onClick={() => setRemoving(undefined)}>Отмена</button>
        </> : <button type="button" className="staff-danger" onClick={() => setRemoving(manager)}>Удалить</button>}
      </div>
    </form>)}
  </>
}
