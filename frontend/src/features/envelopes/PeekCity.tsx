import { useEffect, useRef, useState } from 'react'
import { Eye, MapPin, X } from 'lucide-react'
import { Dialog } from 'radix-ui'
import { z } from 'zod'
import { Button } from '@/components/ui/button'

type Props = {
  number: number
  offerId: string
  revision: number
  generation: string
  blocked: boolean
  onReload: () => void
}

const city = z.strictObject({ destination: z.string().trim().min(1) })
type Preview = 'loading' | 'retry' | 'stale' | z.infer<typeof city>

export function PeekCity({ number, offerId, revision, generation, blocked, onReload }: Props) {
  const [preview, setPreview] = useState<Preview>()
  const active = useRef<AbortController | null>(null)
  useEffect(() => () => active.current?.abort(), [])

  function close() {
    active.current?.abort()
    active.current = null
    setPreview(undefined)
  }

  async function peek() {
    if (blocked || !generation || active.current) return
    const controller = new AbortController()
    active.current = controller
    setPreview('loading')
    const signal = AbortSignal.any([controller.signal, AbortSignal.timeout(8000)])
    try {
      const query = new URLSearchParams({ revision: String(revision), offerId })
      const response = await fetch('/api/v1/adventure/peek?' + query, {
        credentials: 'same-origin', cache: 'no-store', redirect: 'error',
        headers: { 'X-Adventure-Generation': generation }, signal,
      })
      const result = response.status === 200 ? city.parse(await response.json()) :
        [401, 409, 422].includes(response.status) ? 'stale' : 'retry'
      signal.throwIfAborted()
      setPreview(result)
    } catch {
      if (!controller.signal.aborted) setPreview('retry')
    } finally {
      if (active.current === controller) active.current = null
    }
  }

  return (
    <Dialog.Root open={!!preview} onOpenChange={open => open ? void peek() : close()}>
      <Dialog.Trigger asChild>
        <Button variant="ghost" size="sm" disabled={blocked || !generation} className="envelope-peek"
          aria-label={'Подсмотреть город в конверте ' + number}>
          <Eye aria-hidden="true" size={18} />Подсмотреть город
        </Button>
      </Dialog.Trigger>
      <Dialog.Portal>
        <Dialog.Overlay className="fixed inset-0 bg-slate-950/70" />
        <Dialog.Content className="fixed inset-0 m-auto h-fit max-h-[90dvh] w-[min(92vw,25rem)] overflow-auto rounded-3xl bg-white p-6 text-center text-foreground">
          <Dialog.Title className="px-8 font-semibold text-slate-600">Конверт № {number}</Dialog.Title>
          <div role="status" className="my-4">
            {preview === 'loading' && 'Узнаем город…'}
            {typeof preview === 'object' && (
              <p className="flex items-center justify-center gap-2 text-3xl font-bold [overflow-wrap:anywhere]">
                <MapPin className="shrink-0" aria-hidden="true" />{preview.destination}
              </p>
            )}
          </div>
          {(preview === 'retry' || preview === 'stale') && (
            <p role="alert" className="mb-3 font-semibold">
              {preview === 'retry' ? 'Не удалось узнать город. Попробуйте еще раз.' : 'Обновите данные поездки, чтобы проверить конверт.'}
            </p>
          )}
          <Dialog.Description className="text-sm text-slate-600">
            Выбор за вами. Можно открыть любой конверт.
          </Dialog.Description>
          <div className="mt-5 grid gap-2">
            {preview === 'retry' && <Button size="sm" onClick={() => void peek()}>Попробовать еще раз</Button>}
            {preview === 'stale' && (
              <Dialog.Close asChild>
                <Button size="sm" onClick={onReload}>Обновить данные</Button>
              </Dialog.Close>
            )}
            <Dialog.Close asChild>
              <Button size="sm" variant={preview === 'retry' || preview === 'stale' ? 'ghost' : 'default'}>К конвертам</Button>
            </Dialog.Close>
          </div>
          <Dialog.Close asChild>
            <Button className="absolute top-3 right-3" size="icon" variant="ghost" aria-label="Закрыть">
              <X aria-hidden="true" />
            </Button>
          </Dialog.Close>
        </Dialog.Content>
      </Dialog.Portal>
    </Dialog.Root>
  )
}
