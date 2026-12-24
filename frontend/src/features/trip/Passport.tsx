import { useState } from 'react'
import { Mail, MailOpen, X } from 'lucide-react'
import { Dialog } from 'radix-ui'
import type { Journey, Postcard } from '@/api/adventure'
import { Button } from '@/components/ui/button'
import './passport.css'

type Trip = Exclude<Journey, { stage: 'revealed' }>

function isPostcardPath(path: string) {
  // Браузер удаляет крайние пробелы и часть управляющих символов при разборе URL.
  if (path !== path.trimEnd() || /[\\?#%\p{Cc}]/u.test(path)) return false
  const [folder, ...parts] = path.replace(/^\//, '').split('/')
  return folder === 'postcards' && parts.length > 0 &&
    parts.every(part => part !== '' && part !== '.' && part !== '..')
}

export function PostcardImage({ path }: { path: string }) {
  const [failed, setFailed] = useState(false)
  // Изображения поставляются вместе с приложением, без сторонних запросов.
  if (failed || !isPostcardPath(path)) {
    return (
      <div className="postcard-placeholder" aria-hidden="true"><MailOpen size={38} /></div>
    )
  }
  return <img src={path} alt="" width={480} height={320} onError={() => setFailed(true)} />
}

export function PostcardList({ cards, points }: {
  cards: Postcard[]
  points?: Journey['route']['points']
}) {
  return (
    <ol className="postcards" aria-label="Собранные открытки">
      {cards.map(({ pointId, title, imagePath }) => {
        const place = points?.find(point => point.pointId === pointId)?.name
        return (
          <li key={pointId}>
            <PostcardImage key={imagePath} path={imagePath} />
            <strong>{title || place || 'Открытка'}</strong>
            {title && place && title !== place && <span>{place}</span>}
          </li>
        )
      })}
    </ol>
  )
}

export function Passport({ page }: { page: Trip }) {
  const { route, passport } = page
  return (
    <div className="passport">
      <p className="passport-count">Собрано {passport.length} из {route.points.length}</p>
      {passport.length === 0 ? (
        <p className="passport-empty">
          <MailOpen size={36} aria-hidden="true" />
          {page.stage === 'finished'
            ? 'В этой поездке вы не собрали открыток.'
            : 'Выполните задание на остановке, чтобы получить первую открытку.'}
        </p>
      ) : (
        <PostcardList cards={passport} points={route.points} />
      )}
    </div>
  )
}

type DialogProps = {
  page: Extract<Trip, { stage: 'travelling' }>
  onOpenChange: (open: boolean) => void
}

export function PassportDialog({ page, onOpenChange }: DialogProps) {
  const count = page.passport.length
  const cards = count === 1 ? 'открытка' : count > 1 && count < 5 ? 'открытки' : 'открыток'
  return (
    <Dialog.Root onOpenChange={onOpenChange}>
      <Dialog.Trigger className="journey-cards">
        <Mail size={20} aria-hidden="true" />
        <span className="max-sm:sr-only">Паспорт</span>
        <span className="passport-badge"><span>{count} {cards}</span> из {page.route.points.length}</span>
      </Dialog.Trigger>
      <Dialog.Portal>
        <Dialog.Overlay className="fixed inset-0 bg-slate-950/70" />
        <Dialog.Content className="passport-dialog">
          <Dialog.Title className="pr-10 text-2xl font-bold">Паспорт путешественника</Dialog.Title>
          <Dialog.Description className="mt-1 text-slate-600">{page.route.destination}</Dialog.Description>
          <Passport page={page} />
          <Dialog.Close asChild>
            <Button className="mt-6" size="sm">К маршруту</Button>
          </Dialog.Close>
          <Dialog.Close asChild>
            <Button className="absolute top-4 right-4" size="icon" variant="ghost" aria-label="Закрыть">
              <X aria-hidden="true" />
            </Button>
          </Dialog.Close>
        </Dialog.Content>
      </Dialog.Portal>
    </Dialog.Root>
  )
}
