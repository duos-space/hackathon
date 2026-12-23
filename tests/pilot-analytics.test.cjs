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
  const finish = start && trip.find(e => e.event === 'finished' && e.minute >= start.minute)
  const play = start ? trip.filter(e => e.minute >= start.minute && (!finish || e.minute <= finish.minute)) : []
  const attempts = play.filter(e => e.event === 'attempt')
  const card = play.some(e => e.event === 'first_card' &&
    attempts.some(a => a.point === e.point && a.value === e.value && a.minute <= e.minute))
  const final = !!finish && trip.some(e => e.event === 'final_view' && e.minute >= finish.minute)
  return {
    arm, channel, shown: !!shown, form: !!form, submitted: searches.length > 0,
    matched, empty, revealed: reveals.length > 0, issued: viaEnvelope && !!issued, fullyIssued: !!issued,
    stay: viaEnvelope && !!issued && trip.some(e => e.event === 'partner_stay' && e.minute >= issued.minute),
    started: !!start, card, final, engaged: stories.size >= 2,
    attempts: new Set(attempts.map(e => e.point + '/' + e.value)).size,
  }
}

function cohort(input, arm, channel) {
  const unique = new Map()
  for (const row of input) {
    if (row.mode === 'demo' || row.minute < 0 || row.minute >= 30 * 24 * 60) continue
    if (unique.has(row.id)) assert.deepEqual(row, unique.get(row.id), 'Конфликт события')
    unique.set(row.id, row)
  }
  const ordered = [...unique.values()].sort((a, b) => a.minute - b.minute)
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
