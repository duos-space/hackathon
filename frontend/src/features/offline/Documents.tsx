import { useEffect, useRef, useState, type FormEvent } from 'react'
import { FileLock2 } from 'lucide-react'
import { Button } from '@/components/ui/button'
import { originalText } from './original'
import { kinds, type Original } from './snapshot'
import { valid, type Copy } from './storage'
import { context } from './sync'
import { identity, unlock } from './vault'

type Props = {
  copy: Copy; available: Original[]; opened?: ArrayBuffer
  onAdd: (doc: Original, password: string) => void; onClose: () => void
}

function PdfViewer({ data }: { data: ArrayBuffer }) {
  const frame = useRef<HTMLIFrameElement>(null)
  useEffect(() => {
    const url = URL.createObjectURL(new Blob([data], { type: 'application/pdf' }))
    frame.current!.src = url
    return () => URL.revokeObjectURL(url)
  }, [data])
  return <iframe ref={frame} title="Тестовый документ" className="h-[65vh] w-full" />
}

export function Documents({ copy, available, opened, onAdd, onClose }: Props) {
  const [unlocked, setUnlocked] = useState<ArrayBuffer>()
  const data = opened ?? unlocked
  const text = data && originalText(data)
  const [error, setError] = useState(false)
  const attempt = useRef<AbortController | null>(null)
  const docs = [...copy.files.map(f => f.doc), ...available.filter(doc =>
    !copy.files.some(f => identity(f.doc) === identity(doc)))]

  useEffect(() => {
    function cancel() { attempt.current?.abort() }
    function close() {
      cancel()
      setUnlocked(undefined)
      onClose()
    }
    document.addEventListener('visibilitychange', close)
    return () => {
      cancel()
      document.removeEventListener('visibilitychange', close)
    }
  }, [onClose])

  async function handleOpen(event: FormEvent<HTMLFormElement>) {
    event.preventDefault()
    const form = event.currentTarget
    const doc = docs[Number(form.dataset.index)]!
    const password = String(new FormData(form).get('password'))
    form.reset()
    const file = copy.files.find(f => identity(f.doc) === identity(doc))
    if (!valid(copy)) return
    if (!file) return onAdd(doc, password)
    attempt.current?.abort()
    const current = new AbortController()
    attempt.current = current
    setError(false)
    try {
      const data = await unlock(file, password, context(copy.owner, copy.trip.tripId, copy.trip.order!.orderId))
      if (!current.signal.aborted && valid(copy)) setUnlocked(data)
    } catch {
      setError(true)
    }
  }

  return (
    <section className="grid gap-3 rounded-3xl bg-white p-5 text-foreground">
      <h2 className="flex items-center gap-2 text-xl font-bold"><FileLock2 />Документы · сохранено {copy.files.length}</h2>
      <p>Первое открытие требует связи. Для каждого файла задайте отдельный локальный пароль от 10 символов.
        Не используйте пароль аккаунта. Восстановить пароль нельзя.</p>
      {!!copy.held?.length && <p>Для части документов нужна повторная проверка. Обновите копию с подключением к интернету.</p>}
      {data ? <>
        <Button size="sm" className="justify-self-start" onClick={() => { setUnlocked(undefined); onClose() }}>Закрыть документ</Button>
        {text === undefined ? <PdfViewer data={data} /> : (
          <pre className="max-h-[65vh] overflow-auto whitespace-pre-wrap [overflow-wrap:anywhere]">{text}</pre>
        )}
      </> : docs.map((doc, i) => {
        const saved = i < copy.files.length
        return (
          <form key={identity(doc)} className="flex flex-wrap items-end gap-3 border-t border-blue-100 pt-3"
            data-index={i} onSubmit={handleOpen}>
            <label className="grid min-w-0 flex-1 basis-60 gap-1">
              <strong>{kinds[doc.kind]} · Услуга {doc.serviceId} · Версия {doc.version}</strong>
              {saved ? 'Локальный пароль' : 'Задайте пароль для файла'}
              <input className="min-h-11 min-w-0 rounded-xl border border-slate-400 px-3"
                type="password" name="password" autoComplete="off" required minLength={10} />
            </label>
            <Button size="sm">{saved ? 'Разблокировать' : 'Открыть и сохранить'}</Button>
          </form>
        )
      })}
      {error && <p role="alert">Проверьте пароль. Если файл поврежден, сохраните копию заново.</p>}
    </section>
  )
}
