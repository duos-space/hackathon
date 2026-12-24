import { useEffect, useRef, useState } from 'react'
import { Clock3, LoaderCircle, Mail, MailOpen, SlidersHorizontal, UsersRound } from 'lucide-react'
import type { Offer } from '@/api/adventure'
import type { Errors } from '@/api/search'
import { Button } from '@/components/ui/button'
import { EnvelopeFlap } from './EnvelopeFlap'
import { PeekCity } from './PeekCity'
import './envelopes.css'

export type EnvelopeSelection = {
  blocked: boolean
  generation: string
  onReload: () => void
  opening?: number
  onReveal: (offerId: string) => Promise<Errors | undefined>
}

type Props = EnvelopeSelection & { offers: Offer[]; revision: number; onEdit: () => void }

function groupPrice(value: Offer['priceRub']) {
  if (typeof value === 'string') {
    return BigInt(value.slice(0, -3)).toLocaleString('ru-RU') + ',' + value.slice(-2)
  }
  return value.toLocaleString('ru-RU', { minimumFractionDigits: Number.isInteger(value) ? 0 : 2 })
}

function duration(minutes: number) {
  const hours = Math.floor(minutes / 60)
  const rest = minutes % 60
  return [hours && hours + ' ч', rest && rest + ' мин'].filter(Boolean).join(' ')
}

export function Envelopes({ offers, revision, generation, blocked, opening, onReload, onReveal, onEdit }: Props) {
  const [failed, setFailed] = useState(false)
  const error = useRef<HTMLParagraphElement>(null)
  const count = offers.length

  useEffect(() => { if (failed) error.current?.focus() }, [failed])

  async function select(offer: Offer) {
    setFailed(false)
    const errors = await onReveal(offer.offerId)
    if (errors) setFailed(true)
  }

  return (
    <section className="envelopes">
      {!count && <Mail className="mx-auto mb-4 text-primary" size={56} aria-hidden="true" />}
      <h1 tabIndex={-1}>
        {count === 0 ? 'Подходящих направлений пока нет' :
          count === 1 ? 'Найдено 1 направление' : 'Найдено ' + count + ' направления'}
      </h1>
      {count > 0 && <>
        <p className="envelope-prompt">
          {count === 1 ? 'Откройте конверт, чтобы увидеть маршрут.' :
            'Выберите один конверт. Остальные останутся закрыты.'}
        </p>
        <p className="mt-1 text-sm text-blue-100">Цены и время в пути демонстрационные</p>
        <p role="status" className="sr-only">{opening && 'Открываем конверт ' + opening}</p>
      </>}
      {failed && (
        <p className="trip-recovery" role="alert" ref={error} tabIndex={-1}>
          Не удалось открыть конверт. Попробуйте еще раз или измените условия.
        </p>
      )}
      {count > 0 && (
        <div className="envelope-list">
          {offers.map((offer, i) => (
            <article className="envelope" key={offer.offerId} data-envelope={i + 1}>
              <EnvelopeFlap number={i + 1} />
              <h2>{offer.atmosphere}</h2>
              <ul className="envelope-hints">
                {offer.hints.map((hint, index) => <li key={index}>{hint}</li>)}
              </ul>
              <dl className="envelope-facts">
                <div>
                  <dt><Clock3 aria-hidden="true" />В пути</dt>
                  <dd>{duration(offer.travelMinutes)}</dd>
                </div>
                <div>
                  <dt><UsersRound aria-hidden="true" />За всех</dt>
                  <dd>{groupPrice(offer.priceRub)} ₽</dd>
                </div>
              </dl>
              <Button disabled={blocked} onClick={() => void select(offer)}
                aria-label={'Открыть конверт ' + (i + 1) + ', ' + offer.atmosphere}>
                {opening === i + 1
                  ? <><LoaderCircle className="animate-spin" size={19} aria-hidden="true" />Открываем конверт…</>
                  : <><MailOpen size={19} aria-hidden="true" />Открыть конверт</>}
              </Button>
              <PeekCity key={generation + ':' + revision + ':' + blocked} number={i + 1}
                offerId={offer.offerId} revision={revision} generation={generation} blocked={blocked} onReload={onReload} />
            </article>
          ))}
        </div>
      )}
      {count < 3 && <p className="envelope-prompt">Попробуйте изменить даты, бюджет или список городов и повторить поиск.</p>}
      <Button variant={count ? 'outline' : 'default'} disabled={blocked} onClick={onEdit}>
        <SlidersHorizontal size={18} aria-hidden="true" />Изменить условия
      </Button>
    </section>
  )
}
