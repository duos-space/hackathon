const { test } = require('node:test')
const assert = require('node:assert/strict')
const { readFileSync } = require('node:fs')
const { join } = require('node:path')

// Сокращенная таблица #42. Время в минутах от назначения, поезд в пути с 60 до 120.
const csv = readFileSync(join(__dirname, '../docs/requirements/pilot-events.csv'), 'utf8')
const [header, ...lines] = csv.trim().split(/\r?\n/)
const columns = header.split(',')
const events = lines.map(line => {
  const cells = line.split(',')
  assert.equal(cells.length, columns.length)
  const row = Object.fromEntries(columns.map((name, i) => [name, cells[i]]))
  return { ...row, minute: Number(row.minute) }
})

function gameOutcome(trip, start) {
  if (!start) return { card: false, final: false, attempts: 0 }
  const message = 'Сверка награды для поездки ' + start.trip
  const finishes = trip.filter(e => e.event === 'finished')
  const [finish] = finishes
  if (finish) assert.ok(finish.minute >= start.minute, message)
  const play = trip.filter(e => e.minute >= start.minute && (!finish || e.minute <= finish.minute))
  const attempts = play.filter(e => e.event === 'attempt')
  const correct = attempts.filter(e => e.result === 'correct')
  const awards = play.filter(e => e.event === 'first_card')
  assert.equal(awards.length > 0, correct.length > 0, message)
  for (const award of awards) {
    assert.ok(correct.some(a => a.point === award.point && a.value === award.value &&
      a.minute === correct[0].minute && a.minute <= award.minute), message)
  }
  const views = trip.filter(e => e.event === 'final_view' && e.minute >= start.minute)
  if (finish) {
    const solved = new Set(correct.map(e => e.point)).size
    for (const summary of finishes) assert.equal(summary.value, String(solved), message)
  }
  for (const view of views) {
    assert.ok(finish && view.minute >= finish.minute, message)
    assert.equal(view.value, finish.value, message)
  }
  return {
    card: awards.length > 0, final: views.length > 0,
    attempts: new Set(attempts.map(e => e.point + '/' + e.value)).size,
  }
}

function participant(rows) {
  const assigned = rows.find(e => e.event === 'assigned')
  assert.ok(assigned, 'Нет назначения группы')
  const [arm, channel] = assigned.value.split('/')
  const shown = rows.find(e => e.event === 'shown')
  const form = shown && rows.find(e => e.event === 'form_open' && e.minute >= shown.minute)
  const searches = rows.filter(e => form && e.event === 'submitted' && e.minute >= form.minute)
  const outcomes = rows.filter(e => ['matched', 'empty'].includes(e.event) &&
    searches.some(q => q.value === e.value && q.minute <= e.minute))
  const matches = outcomes.filter(e => e.event === 'matched')
  const matched = matches.length > 0
  const empty = !matched && searches.length > 0 && searches.every(q => outcomes.some(e => e.value === q.value))
  const reveals = rows.filter(e => e.event === 'revealed' &&
    matches.some(m => m.value === e.value && m.minute <= e.minute))

  // Первый заказ по любому пути остается в сравнении групп, даже без конверта.
  const order = rows.filter(e => e.event === 'ordered')
    .sort((a, b) => a.minute - b.minute || a.trip.localeCompare(b.trip))[0]
  const trip = order ? rows.filter(e => e.trip === order.trip && e.minute >= order.minute) : []
  const issued = trip.find(e => e.event === 'issued')
  const viaEnvelope = arm === 'test' && !!order && reveals.some(e => e.trip === order.trip && e.minute <= order.minute)
  const onboard = trip.filter(e => issued && e.minute >= issued.minute && e.minute >= 60 && e.minute < 120)
  const stories = new Set(onboard.filter(e => e.event === 'story').map(e => e.point))
  const start = viaEnvelope && onboard.find(e => e.event === 'started')
  return {
    arm, channel, shown: !!shown, form: !!form, submitted: searches.length > 0,
    matched, empty, revealed: reveals.length > 0, issued: viaEnvelope && !!issued, fullyIssued: !!issued,
    stay: viaEnvelope && !!issued && trip.some(e => e.event === 'partner_stay' && e.minute >= issued.minute),
    started: !!start, engaged: stories.size >= 2, ...gameOutcome(trip, start),
  }
}

function cohort(input, arm, channel) {
  const unique = new Map()
  for (const row of input) {
    assert.ok(row.id?.trim(), 'Нет идентификатора события')
    if (unique.has(row.id)) assert.deepEqual(row, unique.get(row.id), 'Конфликт события')
    unique.set(row.id, row)
  }
  const ordered = [...unique.values()].filter(row =>
    row.mode !== 'demo' && row.minute >= 0 && row.minute < 30 * 24 * 60)
  for (const row of ordered) {
    assert.ok(row.person?.trim(), 'Нет ключа участника')
    if (['submitted', 'empty', 'matched', 'revealed'].includes(row.event)) {
      assert.ok(row.value?.trim(), 'Нет ключа поиска для события ' + row.id)
    }
    if (['revealed', 'ordered', 'issued', 'partner_stay', 'started', 'story', 'attempt',
      'first_card', 'finished', 'final_view'].includes(row.event)) {
      assert.ok(row.trip?.trim(), 'Нет ключа поездки')
    }
    if (['story', 'attempt', 'first_card'].includes(row.event)) {
      assert.ok(row.point?.trim(), 'Нет ключа точки')
    }
    if (['attempt', 'first_card'].includes(row.event)) assert.match(row.value, /^[1-9]\d*$/)
    if (row.event === 'attempt') assert.ok(['correct', 'incorrect'].includes(row.result))
  }
  ordered.sort((a, b) => a.minute - b.minute)
  const people = Map.groupBy(ordered, e => e.person)
  const group = [...people.values()].map(participant)
    .filter(p => p.arm === arm && (!channel || p.channel === channel))
  const count = key => group.filter(p => p[key]).length
  const starts = count('started')
  const ratio = (n, d) => d ? n / d : null
  const withCard = group.filter(p => p.final && p.card).length
  return {
    assigned: group.length, shown: count('shown'), form: count('form'), submitted: count('submitted'),
    empty: count('empty'), matched: count('matched'), revealed: count('revealed'),
    issued: count('issued'), stays: count('stay'), starts,
    attempts: group.reduce((sum, p) => sum + p.attempts, 0),
    cards: count('card'), withCard, withoutCard: count('final') - withCard,
    startRate: ratio(starts, count('revealed')), cardRate: ratio(count('card'), starts),
    finalRate: ratio(count('final'), starts), orderRate: ratio(count('fullyIssued'), group.length),
    primary: ratio(count('engaged'), group.length),
  }
}

test('Воронка #37 учитывает повторный поиск, три старта и два разных финала', () => {
  assert.deepEqual(cohort(events, 'test'), {
    assigned: 5, shown: 5, form: 5, submitted: 5, empty: 1, matched: 4, revealed: 4,
    issued: 3, stays: 1, starts: 3, attempts: 2, cards: 1, withCard: 1, withoutCard: 1,
    startRate: 3/4, cardRate: 1/3, finalRate: 2/3, orderRate: 3/5, primary: 1/5,
  })
})

test('Повтор команды, повторная доставка, новая сессия и восстановление не меняют итог', () => {
  const clean = events.filter(e => e.event !== 'restored' && e.id !== '16')
  const once = [...new Map(clean.map(e => [e.id, e])).values()]
  const replay = once.filter(e => ['attempt', 'first_card', 'final_view', 'started'].includes(e.event))
    .map(e => ({ ...e, id: 'copy' + e.id, session: 'other' }))
  assert.deepEqual(cohort([...events, ...replay].reverse(), 'test'), cohort(once, 'test'))
})

test('Пустая выдача без стартов и сбой поиска дают разные результаты', () => {
  const group = cohort(events, 'test', 'author')
  assert.equal(group.empty, 1)
  assert.equal(group.starts, 0)
  assert.equal(group.cardRate, null)
  assert.equal(group.finalRate, null)
  const failed = events.filter(e => e.id !== '45')
  assert.equal(cohort(failed, 'test', 'author').empty, 0)
})

test('Контроль включает участника без показа и читателя без игры', () => {
  const control = cohort(events, 'control')
  assert.equal(control.shown, 1)
  assert.equal(control.starts, 0)
  assert.equal(control.primary, 1/2)
  assert.equal(control.orderRate, 1/2)
})

test('Две истории нужны в одной поездке в пути. Показ финала ограничен окном участника', () => {
  for (const change of [{ point: 'p1' }, { trip: 'other' }, { minute: 59 }, { minute: 120 }]) {
    const changed = events.map(e => e.id === '17' ? { ...e, ...change } : e)
    assert.equal(cohort(changed, 'test').primary, 0)
  }
  const late = events.map(e => e.id === '32' ? { ...e, minute: 43200 } : e)
  assert.equal(cohort(late, 'test').finalRate, 1/3)
})

test('Первый заказ через обычный поиск не заменяется следующим заказом из конверта', () => {
  const earlier = { id: 'earlier', minute: 1, person: 'A', event: 'ordered', trip: 'early' }
  const group = cohort([...events, earlier], 'test')
  assert.equal(group.primary, 0)
  assert.equal(group.starts, 2)
  assert.equal(group.cards, 0)
  assert.equal(group.stays, 0)
})

test('Демо исключается, конфликт идентификатора останавливает расчет', () => {
  const demo = events.map(e => ({ ...e, mode: 'demo', person: 'demo' + e.person, id: 'demo' + e.id }))
  assert.deepEqual(cohort([...events, ...demo], 'test'), cohort(events, 'test'))
  assert.throws(() => cohort([...events, { ...events[0], value: 'control/owned' }], 'test'), /Конфликт/)
})

test('При потере попытки или выдачи финал с наградой требует сверки', () => {
  for (const missing of ['13', '14']) {
    const incomplete = events.filter(e => e.id !== missing)
    assert.throws(() => cohort(incomplete, 'test'), /Сверка награды.*T1/)
  }
  const summaryOnly = events.filter(e => !['13', '14'].includes(e.id))
  assert.throws(() => cohort(summaryOnly, 'test'), /Сверка награды.*T1/)
})

test('Первую открытку подтверждает только правильная попытка на той же точке', () => {
  for (const change of [{ value: '1' }, { point: 'p2' }, { minute: 68 }]) {
    const changed = events.map(e => e.event === 'first_card' ? { ...e, ...change } : e)
    assert.throws(() => cohort(changed, 'test'), /Сверка награды.*T1/)
  }
  const incorrect = events.map(e => e.id === '13' ? { ...e, result: 'incorrect' } : e)
  assert.throws(() => cohort(incorrect, 'test'), /Сверка награды.*T1/)
})

test('События истории, попытки и награды требуют ключ точки в обеих группах', () => {
  for (const id of ['17', '50', '13', '14']) {
    for (const point of ['', '  ', undefined]) {
      const changed = events.map(e => e.id === id ? { ...e, point } : e)
      assert.throws(() => cohort(changed, id === '50' ? 'control' : 'test'), /Нет ключа точки/)
    }
  }
})

test('Конфликт идентификатора выявляется до отбора по времени и режиму', () => {
  for (const change of [{ minute: -1 }, { minute: 43200 }, { mode: 'demo' }]) {
    const conflict = { ...events[0], ...change }
    assert.throws(() => cohort([...events, conflict], 'test'), /Конфликт события/)
    assert.throws(() => cohort([conflict, ...events], 'test'), /Конфликт события/)
  }
})

test('Сводка сервера и показанный финал согласованы с числом решенных точек', () => {
  for (const id of ['18', '19', '30', '32']) {
    const changed = events.map(e => e.id === id ? { ...e, value: '2' } : e)
    assert.throws(() => cohort(changed, 'test'), /Сверка награды/)
  }
  const second = { ...events.find(e => e.id === '13'), id: 'second', minute: 81, point: 'p2', value: '1' }
  const twoCards = events.map(e => ['18', '19'].includes(e.id) ? { ...e, value: '2' } : e)
  assert.throws(() => cohort(twoCards, 'test'), /Сверка награды.*T1/)
  const group = cohort([...twoCards, second], 'test')
  assert.equal(group.cards, 1)
  assert.equal(group.withCard, 1)
})

test('Ключ поиска обязателен при отправке, пустой выдаче, подборе и раскрытии', () => {
  for (const ids of [['06'], ['05'], ['07'], ['08'], ['06', '07', '08']]) {
    for (const value of [undefined, '', '  ']) {
      const changed = events.map(e => ids.includes(e.id) ? { ...e, value } : e)
      assert.throws(() => cohort(changed, 'test'), /Нет ключа поиска/)
    }
  }
})

test('Все итоги поездки должны совпадать независимо от времени и порядка доставки', () => {
  const original = events.find(e => e.id === '18')
  const expected = cohort(events, 'test')
  for (const minute of [121, 120, 119]) {
    const repeat = { ...original, id: 'repeat', minute }
    const conflict = { ...repeat, value: '0' }
    for (const rows of [[...events, conflict], [conflict, ...events]]) {
      assert.throws(() => cohort(rows, 'test'), /Сверка награды.*T1/)
    }
    assert.deepEqual(cohort([...events, repeat], 'test'), expected)
    assert.deepEqual(cohort([repeat, ...events], 'test'), expected)
  }
})
