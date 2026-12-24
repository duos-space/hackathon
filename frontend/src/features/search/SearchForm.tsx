import { useLayoutEffect, useRef, useState, type FormEvent, type ReactNode } from 'react'
import { ArrowRight, CheckCircle2, ChevronDown, Compass, MapPin, Sparkles, TrainFront } from 'lucide-react'
import { Button } from '@/components/ui/button'
import {
  demoSearch, hasDemo, origins, readSearch, tripDays,
  type Choice, type Dictionaries, type Errors, type Field, type Search,
} from './search'

type Props = {
  data: Dictionaries
  initial?: Search
  busy: boolean
  blocked: boolean
  onSearch: (search: Search) => Promise<Errors | undefined>
}

const demoDates = new Intl.DateTimeFormat('ru-RU', { day: 'numeric', month: 'short', timeZone: 'UTC' })

function CityList({ name, title, cities, initial, error }: {
  name: 'excludedCityIds' | 'visitedCityIds'
  title: string
  cities: Choice[]
  initial: string[]
  error?: string
}) {
  const [selected, setSelected] = useState(initial)
  return (
    <details className="city-list">
      <summary>
        {title}
        {selected.length > 0 && <span className="count">{selected.length}</span>}
        <ChevronDown size={16} aria-hidden="true" />
      </summary>
      <fieldset>
        <legend className="sr-only">{title}</legend>
        {cities.map(city => (
          <label key={city.id}>
            <input type="checkbox" name={name} value={city.id}
              aria-invalid={!!error} aria-describedby={error ? name + '-error' : undefined}
              checked={selected.includes(city.id)}
              onChange={event => setSelected(event.target.checked
                ? [...selected, city.id] : selected.filter(id => id !== city.id))}
            />
            {city.label}
          </label>
        ))}
      </fieldset>
      {error && <p className="field-error" id={name + '-error'}>{error}</p>}
    </details>
  )
}

export function SearchForm({ data, initial, busy, blocked, onSearch }: Props) {
  const disabled = busy || blocked
  const [demo, setDemo] = useState(0)
  const [showSummary, setShowSummary] = useState(false)
  const values = demo ? demoSearch : initial
  const [dateFrom, setDateFrom] = useState(initial?.dateFrom ?? '')
  const [dateTo, setDateTo] = useState(initial?.dateTo ?? '')
  const [errors, setErrors] = useState<Errors>({})
  const notice = useRef<HTMLDivElement>(null)
  const form = useRef<HTMLFormElement>(null)
  const searchButton = useRef<HTMLButtonElement>(null)

  useLayoutEffect(() => {
    if (!demo) return
    searchButton.current?.focus({ preventScroll: true })
    searchButton.current?.scrollIntoView?.({ block: 'nearest' })
  }, [demo])

  function fillDemo() {
    setShowSummary(true)
    setErrors({})
    setDateFrom(demoSearch.dateFrom)
    setDateTo(demoSearch.dateTo)
    setDemo(value => value + 1)
  }

  function showErrors(next: Errors) {
    const element = form.current
    if (!element) return
    setErrors(next)
    const invalid = Array.from(element.querySelectorAll<HTMLElement>('[name]'))
      .filter(input => Object.hasOwn(next, input.getAttribute('name')!))
    for (const input of invalid) {
      const group = input.closest('details')
      if (group) group.open = true
    }
    requestAnimationFrame(() => (invalid[0] ?? notice.current)?.focus())
  }

  async function submit(event: FormEvent<HTMLFormElement>) {
    event.preventDefault()
    if (disabled) return
    const result = readSearch(new FormData(event.currentTarget), data)
    if (Object.keys(result.errors).length) {
      showErrors(result.errors)
      return
    }
    setErrors({})
    const fields = await onSearch(result.search)
    if (fields) showErrors(fields)
  }

  function clearError(target: EventTarget) {
    if (!(target instanceof HTMLInputElement || target instanceof HTMLSelectElement)) return
    setShowSummary(false)
    const { name } = target
    const dates = (name === 'dateFrom' || name === 'dateTo') && target.form
      ? readSearch(new FormData(target.form), data) : undefined
    setErrors(current => {
      if (!dates && !Object.keys(current).length) return current
      const next = { ...current }
      delete next[name]
      if (dates) {
        delete next.durationDays
        if (!dates.errors.dateTo) delete next.dateTo
        else if (dates.search.dateTo) next.dateTo = dates.errors.dateTo
      }
      return next
    })
  }

  function attrs(name: Field) {
    return {
      id: name, name, 'aria-invalid': !!errors[name],
      'aria-describedby': errors[name] ? name + '-error' : undefined,
    }
  }

  function field(name: Field, label: string, input: ReactNode) {
    return (
      <div className="trip-field">
        <label htmlFor={name}>{label}</label>
        {input}
        {errors[name] && <p id={name + '-error'} className="field-error">{errors[name]}</p>}
      </div>
    )
  }

  function select(name: 'originCityId' | 'transport', label: string, options: Choice[]) {
    const Icon = name === 'originCityId' ? MapPin : TrainFront
    return field(name, label,
      <div className="trip-select">
        <Icon size={18} aria-hidden="true" />
        <select {...attrs(name)} defaultValue={values?.[name] ?? (options.length === 1 ? options[0]?.id : '')}>
          <option value="" disabled>Выберите</option>
          {options.map(({ id, label }) => <option value={id} key={id}>{label}</option>)}
        </select>
        <ChevronDown size={16} aria-hidden="true" />
      </div>,
    )
  }

  function number(name: 'budgetRub' | 'adults' | 'children',
    label: string, unit?: string) {
    const fallback = { adults: 1, children: 0, budgetRub: '' }
    return field(name, label,
      <div className="trip-number">
        <input {...attrs(name)} type="text" inputMode="numeric" required
          defaultValue={values?.[name] ?? fallback[name]} />
        {unit && <span aria-hidden="true">{unit}</span>}
      </div>,
    )
  }

  const otherErrors = Object.entries(errors)
    .filter(([key]) => key === 'maxTravelMinutes' || !Object.hasOwn(demoSearch, key))
    .map(([, message]) => message)

  return (
    <form ref={form} className="trip-layout" onSubmit={submit} noValidate
      onChange={event => clearError(event.target)}>
      <div className="trip-intro">
        <h1 tabIndex={-1}>Куда поедем?</h1>
        <p>Укажите даты и бюджет. Подберем до трех направлений и спрячем их в конвертах.</p>
        {hasDemo(data) && (
          <Button type="button" variant="outline" size="sm" disabled={disabled}
            onClick={fillDemo}>
            <Sparkles size={18} aria-hidden="true" /> Заполнить демоанкету
          </Button>
        )}
      </div>
      <div className="trip-panel">
        <div className="trip-head">
          <h2>Условия поездки</h2>
          <p>Цены и время в пути демонстрационные</p>
        </div>
        {Object.keys(errors).length > 0 && (
          <div ref={notice} role="alert" className="trip-warning" tabIndex={-1}>
            {otherErrors.length ? otherErrors.join(' ') : 'Исправьте отмеченные поля.'}
          </div>
        )}
        <fieldset key={demo} disabled={disabled} className="trip-fields">
          <div className="trip-pair">
            {select('originCityId', 'Откуда', origins(data))}
            {select('transport', 'Транспорт', data.transports)}
          </div>
          <div className="trip-pair">
            {field('dateFrom', 'Начало поездки',
              <input type="date" {...attrs('dateFrom')} required min="0001-01-01" max={dateTo || '9999-12-31'}
                value={dateFrom} onChange={event => setDateFrom(event.target.value)} />)}
            {field('dateTo', 'Конец поездки',
              <input type="date" {...attrs('dateTo')} required min={dateFrom || '0001-01-01'} max="9999-12-31"
                value={dateTo} onChange={event => setDateTo(event.target.value)} />)}
          </div>
          <div className="trip-pair">
            {field('durationDays', 'Длительность, дней',
              <input {...attrs('durationDays')} readOnly value={tripDays(dateFrom, dateTo) ?? ''}
                placeholder="По датам" />)}
            {number('budgetRub', 'Бюджет на всех, ₽', '₽')}
          </div>
          <div className="trip-pair travelers">
            {number('adults', 'Взрослые')}
            {number('children', 'Дети')}
          </div>
          <fieldset className="trip-moods">
            <legend>Настроение поездки (необязательно)</legend>
            {[{ id: '', label: 'Без предпочтений' }, ...data.moods].map(({ id, label }) => (
              <label key={id}>
                <input type="radio" name="mood" value={id}
                  defaultChecked={(values?.mood ?? '') === id}
                  aria-invalid={!!errors.mood} aria-describedby={errors.mood ? 'mood-error' : undefined} />
                {label}
              </label>
            ))}
            {errors.mood && <p id="mood-error" className="field-error">{errors.mood}</p>}
          </fieldset>
          <div className="trip-pair city-groups">
            <CityList name="excludedCityIds" title="Исключить города" cities={data.cities}
              initial={values?.excludedCityIds ?? []} error={errors.excludedCityIds} />
            <CityList name="visitedCityIds" title="Уже посещенные" cities={data.cities}
              initial={values?.visitedCityIds ?? []} error={errors.visitedCityIds} />
          </div>
        </fieldset>
        {showSummary && (
          <p id="demo-summary" className="trip-summary">
            <strong><CheckCircle2 size={17} aria-hidden="true" /> Анкета заполнена</strong>
            {data.cities.find(city => city.id === demoSearch.originCityId)?.label} ·{' '}
            {demoDates.formatRange(new Date(demoSearch.dateFrom), new Date(demoSearch.dateTo))} ·{' '}
            {demoSearch.budgetRub.toLocaleString('ru-RU')}&nbsp;₽
          </p>
        )}
        <Button ref={searchButton} type="submit" className="trip-submit mt-5 w-full max-sm:px-3 max-sm:text-base"
          aria-describedby={showSummary ? 'demo-summary' : undefined} disabled={disabled}>
          {busy
            ? <><Compass aria-hidden="true" className="animate-spin" /> Ищем направления</>
            : <>Найти направления <ArrowRight aria-hidden="true" /></>}
        </Button>
      </div>
    </form>
  )
}
