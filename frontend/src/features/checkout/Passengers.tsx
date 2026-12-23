import type { Consent, Itinerary, PassengerOptions } from '@/api/order'
import { Button } from '@/components/ui/button'

type Props = {
  route: Itinerary
  options: PassengerOptions
  draft?: PassengerChoice[]
  onEdit: (choices: PassengerChoice[]) => void
  onRefresh: (consents: Consent[]) => void
}

export type PassengerChoice = { id: string; authority: Consent['authority']; accepted: boolean }

export function Passengers({ route, options, draft, onEdit, onRefresh }: Props) {
  const { people, profiles, policy } = options
  const choices: PassengerChoice[] = draft ??
    Array.from({ length: Math.min(route.adults + route.children, people.length) }, (_, i) => ({
      id: '', authority: i ? 'representative' : 'self', accepted: false,
    }))

  function update(index: number, patch: Partial<PassengerChoice>) {
    onEdit(choices.map((item, i) => i === index ? { ...item, accepted: false, ...patch } : item))
  }

  const consents: Consent[] = []
  const selected = new Set<string>()
  const rows = choices.map((choice, i) => {
    const adult = i < route.adults
    const label = adult ? 'Взрослый ' + (i + 1) : 'Ребенок ' + (i - route.adults + 1)
    const candidates = people.filter(person => person.category === (adult ? 'adult' : 'child'))
    const person = candidates.find(p => p.travellerId === choice.id)
    const profile = profiles.find(p => p.demoProfileId === person?.demoProfileId)
    const supported = profile && profile.category === person?.category &&
      profile.document === 'ru_internal_passport' && profile.phone === 'ru'
    const duplicate = person && selected.has(person.demoProfileId)
    if (person) selected.add(person.demoProfileId)
    if (person && supported && !duplicate && choice.accepted) {
      consents.push({
        travellerId: person.travellerId, demoProfileId: person.demoProfileId,
        authority: choice.authority, policyVersion: policy.version, accepted: true,
      })
    }
    return (
      <fieldset key={i} className="passenger">
        <legend>{label}</legend>
        <select aria-label={label} value={choice.id} onChange={event => update(i, { id: event.target.value })}>
          <option value="">Выберите путешественника</option>
          {candidates.map(p => <option key={p.travellerId} value={p.travellerId}>{p.displayName}</option>)}
        </select>
        {!candidates.length && <p>Добавьте путешественника в профиле и обновите заказ.</p>}
        {person && !supported && <p>Нужны тестовый внутренний паспорт РФ и российский номер телефона.</p>}
        {duplicate && <p>Этот пассажир уже выбран.</p>}
        {person && supported && !duplicate && <>
          {adult && <select aria-label={'Основание согласия, ' + label} value={choice.authority}
            onChange={event => update(i, { authority: event.target.value === 'self' ? 'self' : 'representative' })}>
            <option value="self">За себя</option>
            <option value="representative">Как представитель</option>
          </select>}
          <label><input type="checkbox" checked={choice.accepted}
            onChange={event => update(i, { accepted: event.target.checked })} />
            {choice.authority === 'representative' ? 'Подтверждаю полномочия и даю' : 'Даю'} согласие
            на обработку данных ({person.displayName}) по условиям версии {policy.version}
          </label>
        </>}
      </fieldset>
    )
  })

  return (
    <section className="order-panel">
      <h2>Пассажиры</h2>
      <p>{policy.purpose}. Используйте только вымышленные профили.</p>
      <dl className="order-pairs">
        <dt>Данные</dt><dd>{policy.data.join(', ')}</dd>
        <dt>Получатели</dt><dd>{policy.recipients.join(', ')}</dd>
        <dt>Срок хранения</dt><dd>{policy.retention}</dd>
        <dt>Как отозвать</dt><dd>{policy.withdrawal}</dd>
      </dl>
      {choices.length < route.adults + route.children
        ? <p>Не хватает путешественников. Добавьте их в профиле и обновите заказ.</p>
        : rows}
      <Button disabled={consents.length !== route.adults + route.children} onClick={() => onRefresh(consents)}>
        Обновить все брони
      </Button>
    </section>
  )
}
