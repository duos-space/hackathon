import { useCallback, useEffect, useEffectEvent, useRef, useState, type ReactNode } from 'react'
import { CloudDownload, RefreshCw, Trash2 } from 'lucide-react'
import { atDeadline } from '@/api/session'
import { Button } from '@/components/ui/button'
import { accessChannel, binding, clearCopy, copyOwner, copyRevision, marker, ownerKey, readCopy, valid } from './storage'
import { synchronize, type Action, type LostAccess, type Model } from './sync'
import { Documents } from './Documents'
import { TripSnapshot } from './TripSnapshot'

const storageError = 'Хранилище недоступно. Разрешите сайту сохранять данные и повторите попытку.'
const expired = 'Доступ закрыт. Для просмотра снова войдите с подключением к интернету.'
const date = (time: number) => new Date(time).toLocaleString('ru-RU')

function notifyGame(detail: LostAccess) {
  window.dispatchEvent(new CustomEvent('offline-access-lost', { detail }))
}

export function OfflineLink() {
  return (
    <a href="?offline" className="flex min-h-11 items-center justify-center gap-2 bg-blue-950 text-sm font-semibold underline-offset-4 hover:underline">
      <CloudDownload size={18} aria-hidden="true" />Поездка без интернета
    </a>
  )
}

export function OfflineBoundary({
  children, showLink = true, offline = !navigator.onLine || new URLSearchParams(location.search).has('offline'), mapOpen = false,
}: { children: ReactNode; showLink?: boolean; offline?: boolean; mapOpen?: boolean }) {
  const [automatic, setAutomatic] = useState(() => !offline && !navigator.onLine)
  const open = offline || automatic
  const demo = import.meta.env.MODE === 'game-demo'
  const [model, setModel] = useState<Model>()
  const pending = useRef<AbortController | null>(null)
  const revocations = useRef<BroadcastChannel | null>(null)
  // Обновление срока сессии не должно прерывать разблокировку файла.
  const closeDocument = useCallback(() => {
    setModel(previous => ({ ...previous, opened: undefined }))
  }, [])

  const run = useCallback((action?: Action, local = false) => {
    pending.current?.abort()
    const controller = new AbortController()
    pending.current = controller
    const { signal } = controller
    setModel(undefined)
    // Только первая вкладка под Web Lock прочитает копию до ее удаления.
    const load = local ? readCopy().then(copy => ({ copy })) : synchronize(signal, action, detail => {
      notifyGame(detail)
      revocations.current?.postMessage(detail)
    })
    void load.then(result => {
      if (!signal.aborted) setModel(result)
    }).catch(() => {
      if (!signal.aborted) setModel({ message: storageError })
    })
  }, [])

  const forget = useCallback((message: string) => {
    pending.current?.abort()
    setModel({ message })
    void clearCopy().catch(() => setModel({ message: storageError }))
  }, [])

  // На открытой карте есть подтвержденный шаг, которого еще может не быть в копии.
  const keepMap = useEffectEvent(() => mapOpen)

  const acceptUpdate = useEffectEvent((value: string) => {
    // Другая вкладка могла войти под другим аккаунтом. Не открываем ее копию автоматически.
    const last = model?.session ?? model?.copy?.owner
    if (last && value.startsWith(ownerKey(last))) run(undefined, true)
    else {
      pending.current?.abort()
      setModel({ message: expired })
    }
  })

  useEffect(() => {
    let hadCopy = false
    function refresh() {
      // После временного показа копии экран заново прочитает текущий заказ без повтора команд.
      if (automatic && navigator.onLine) {
        setAutomatic(false)
        return
      }
      try {
        hadCopy = !!localStorage.getItem(marker)
        if (open || hadCopy) run()
      } catch {
        setModel({ message: storageError })
      }
    }
    function disconnect() {
      // Без сохраненной копии игра сама останавливает движение и предлагает восстановление.
      if (open) run()
      else if (!keepMap()) {
        try {
          if (hadCopy || localStorage.getItem(marker)) setAutomatic(true)
        } catch {
          setAutomatic(true)
        }
      }
    }
    function changed(event: StorageEvent) {
      if (event.key !== null && event.key !== marker) return
      if (event.newValue) acceptUpdate(event.newValue)
      else hide()
    }
    function hide() {
      pending.current?.abort()
      setModel({ message: expired })
    }
    function logout() { forget(expired) }
    function accountExpired() {
      // Профиль может получить 401 и отменить синхронизацию до того, как она оповестит соседей.
      const previous = copyOwner(copyRevision())
      if (previous) revocations.current?.postMessage(previous)
      logout()
    }
    function revoked() {
      if (!open) return
      const revision = copyRevision()
      if (revision) acceptUpdate(revision)
      else hide()
    }
    function resume(event: PageTransitionEvent) { if (event.persisted) refresh() }
    const account = typeof BroadcastChannel === 'function' ? new BroadcastChannel('tutu:account') : null
    if (account) {
      account.onmessage = event => {
        window.dispatchEvent(new Event('offline-access-lost'))
        // При адресном отзыве отправитель сам удаляет только прежнюю копию.
        if (event.data === 'invalidated') hide()
        else logout()
      }
      const channel = new BroadcastChannel(accessChannel)
      channel.onmessage = ({ data }: MessageEvent<LostAccess>) => {
        if (data?.accountId && data.offlineBinding) notifyGame(data)
      }
      revocations.current = channel
    }
    window.addEventListener('account-expired', accountExpired)
    window.addEventListener('offline-owner-changed', logout)
    window.addEventListener('offline-files-revoked', revoked)
    window.addEventListener('offline', disconnect)
    window.addEventListener('online', refresh)
    window.addEventListener('storage', changed)
    window.addEventListener('pagehide', hide)
    window.addEventListener('pageshow', resume)
    refresh()
    return () => {
      pending.current?.abort()
      account?.close()
      revocations.current?.close()
      revocations.current = null
      window.removeEventListener('account-expired', accountExpired)
      window.removeEventListener('offline-owner-changed', logout)
      window.removeEventListener('offline-files-revoked', revoked)
      window.removeEventListener('offline', disconnect)
      window.removeEventListener('online', refresh)
      window.removeEventListener('storage', changed)
      window.removeEventListener('pagehide', hide)
      window.removeEventListener('pageshow', resume)
    }
  }, [forget, automatic, open, run])

  const { copy, session, available = [], message, choices, next } = model ?? {}
  const until = copy && session ? Math.min(copy.owner.until, session.until) : copy?.owner.until ?? session?.until
  useEffect(() => {
    if (!until) return
    const deadline = until
    function verify() {
      if (Date.now() < deadline && (!copy || valid(copy))) return
      // Событие storage может прийти после таймера прежнего владельца.
      if (copy && copyRevision()?.startsWith(binding(copy.owner) + ':')) forget(expired)
      else setModel({ message: expired })
    }
    const cancel = atDeadline(deadline, verify)
    document.addEventListener('visibilitychange', verify)
    return () => {
      cancel()
      document.removeEventListener('visibilitychange', verify)
    }
  }, [copy, until, forget])

  if (!open) return (
    <>
      {children}
      {showLink && <OfflineLink />}
    </>
  )

  return (
    <div className="mx-auto grid w-full max-w-5xl gap-5 px-4 pb-12 sm:px-8">
      <div className="flex flex-wrap items-center justify-between gap-3">
        <h1 className="text-3xl font-bold tracking-tight sm:text-4xl">Поездка без интернета</h1>
        {navigator.onLine && <a className="underline" href="/">На главную</a>}
      </div>
      <section className="grid gap-3 rounded-3xl bg-blue-900/60 p-5">
        <p aria-live="polite">{!model ? 'Проверяем доступ…' : message ||
          (copy ? 'Обновлено ' + date(copy.savedAt) : session?.tripId ?
            'Сохраните маршрут, расписание, цены, открытые истории и результаты на этом устройстве.' :
            'Откройте конверт и выберите поездку в аккаунте.')}</p>
        {copy && message && <p>Последняя копия от {date(copy.savedAt)}</p>}
        {until && <p>Доступ до {date(until)} по времени устройства. Затем потребуется вход с интернетом.</p>}
        {!demo && session && !copy && <p>Оригиналы нужно открыть и сохранить отдельно, пока есть связь.</p>}
        {session?.tripId && copy && session.tripId !== copy.trip.tripId &&
          <p>При сохранении текущая поездка заменит предыдущую копию и ее документы.</p>}
        {session && choices && <div className="grid gap-2">
          {copy && <p>Выбранная поездка заменит сохраненную копию вместе с документами.</p>}
          {choices.length === 0 && <p>В этом разделе нет поездок.</p>}
          {choices.map(({ tripId, destination, stage }) =>
            <Button key={tripId} size="sm" onClick={() => run({ session, selected: tripId })}>
              Сохранить · {destination} · {stage === 'finished' ? 'Завершена' : stage === 'revealed' ? 'До старта' : 'В пути'}
            </Button>)}
          {next && <Button size="sm" variant="outline" onClick={() => run({ session, browse: next })}>
            {next.cursor ? 'Следующая страница' : 'История поездок'}
          </Button>}
        </div>}
        <div className="flex flex-wrap gap-3">
          {session && <Button size="sm" variant="outline" onClick={() => run({ session, browse: { period: 'current' } })}>
            Выбрать поездку
          </Button>}
          {session && (session.tripId || copy) && (
            <Button size="sm" onClick={() => run({ session })}>
              <CloudDownload size={19} />{copy && (!session.tripId || session.tripId === copy.trip.tripId)
                ? 'Обновить копию' : 'Сохранить поездку'}
            </Button>
          )}
          {model && !session && <Button size="sm" variant="outline" onClick={() => run()}>
            <RefreshCw size={17} />Проверить связь
          </Button>}
          {copy && <Button size="sm" variant="outline" onClick={() => forget('Копия и документы удалены.')}>
            <Trash2 size={17} />Удалить копию
          </Button>}
        </div>
      </section>
      {copy && <>
        <p className="text-sm text-blue-100">Состояние маршрута на {date(Date.parse(copy.trip.updatedAt))}. Движение поезда смоделировано.</p>
        <TripSnapshot trip={copy.trip} />
        <Documents key={copy.files.length} copy={copy} available={available} opened={model?.opened}
          onClose={closeDocument}
          onAdd={(doc, password) => session && run({ session, add: { doc, password } })} />
      </>}
      <aside className="grid gap-1 text-sm text-blue-100">
        <h2 className="text-base font-semibold text-white">Справка и поддержка</h2>
        {demo ? (
          <>
            <p>Сохраненную поездку можно читать без сети. Для движения поезда и ответов нужна связь.</p>
            {navigator.onLine && <a className="inline-flex min-h-11 items-center underline" href="?search">Вернуться к игре</a>}
          </>
        ) : (
          <>
            <p>Без сети можно только читать. Для заданий, оплаты и изменения заказа подключитесь к интернету.</p>
            <p>Копия не подтверждает действительность билета. Поддержка демо - support@tutu.invalid (тестовый адрес).</p>
          </>
        )}
      </aside>
    </div>
  )
}
