const { test } = require('node:test')
const assert = require('node:assert/strict')
const { readFileSync } = require('node:fs')
const { join } = require('node:path')
const vm = require('node:vm')

const html = readFileSync(join(__dirname, '../docs/requirements/pilot.html'), 'utf8')
const code = html.match(/<script id="model">([\s\S]+?)<\/script>/)[1]
const { calculate, preset, sensitivity } = vm.runInNewContext(code + '\n;({calculate, preset, sensitivity})')
const base = preset(1)
const round = n => Number(n.toFixed(2))

test('Ручной расчет трех сценариев, включая затраты и контроль', () => {
  const expected = [
    [347, 0.45, 0.41, 58645.59, 79.12, 60.70, -119981.58, -121189.14, 2667, null],
    [3238.67, 47.57, 41.23, 582.14, 20692.75, 4423.97, -103731.22, -120637.06, 305, null],
    [12492, 789, 745.17, 32.21, 670669.39, 63777.64, 486891.75, 405743.72, 117, 136],
  ]
  for (const [i, row] of expected.entries()) {
    const r = calculate(preset(i))
    assert.equal(r.fixed, 120000)
    assert.deepEqual([r.reach, r.booked, r.starts, r.cac, r.revenue, r.variable, r.profit, r.delta]
      .map(round).concat(r.required, r.additional), row)
    assert.equal(round(r.finals), round(r.rewarded + r.empty))
    assert.ok(r.finals <= r.starts && r.booked <= r.orders)
  }
})

test('Пустая выдача, финал без наград, выдача продуктов бренда', () => {
  const unmatched = calculate({...base, match: 0})
  assert.equal(unmatched.forms, unmatched.misses)
  assert.equal(unmatched.opens, 0)
  const all = calculate({...base, card: 0, finishEmpty: 100, gift: 100})
  assert.equal(all.finals, all.starts)
  assert.equal(all.rewarded, 0)
  assert.equal(all.sales, calculate(base).sales)
  assert.equal(round(all.variable - calculate(base).variable), round(all.starts * 50))
})

test('Без партнерских броней сохраняются размещение и затраты', () => {
  const p = preset(2)
  const r = calculate({...p, partner: 0})
  assert.equal(r.sales, 0)
  assert.equal(r.revenue, 30000)
  assert.equal(r.variable, calculate(p).variable)
  assert.equal(r.required, null)
  assert.equal(r.additional, null)
  assert.equal(calculate({...base, support: 0, game: 0, rate: 0}).required, null)
})

test('При нуле стартов нет цены привлечения и деления на ноль', () => {
  for (const change of [{start: 0}, {coverage: 0}, {order: 0}]) {
    const r = calculate({...base, ...change})
    assert.equal(r.cac, null)
    assert.equal(r.margin, null)
    assert.equal(r.required, null)
    assert.equal(r.finals, 0)
    assert.ok(Object.values(r).every(x => x === null || Number.isFinite(x)))
  }
  assert.equal(calculate({...base, start: 0}).sales, calculate(base).sales)
})

test('Чувствительность и проверка границ ввода', () => {
  const [a,b] = sensitivity(base)
  assert.equal(a.k, 'fee')
  assert.equal(b.k, 'control')
  assert.equal(round(b.spread), 16905.84)
  assert.equal(round(calculate({...base, fee: 30000, control: 0.8}).delta), -85001.78)
  for (const invalid of [{start: 101}, {game: -1}, {order: NaN}, {rate: null}]) {
    assert.throws(() => calculate({...base, ...invalid}), {name: 'RangeError'})
  }
})

test('Равные ненулевые комиссия и расходы не покрывают остаток в 90 000 ₽', () => {
  const p = {...preset(2), support: 718.05}
  const r = calculate(p)
  assert.ok(r.sales > 0 && r.variable > 0)
  assert.equal(r.required, null)
  assert.equal(r.margin, 0)
  const noControl = calculate({...p, control: 0})
  assert.equal(noControl.extra, 0)
  assert.equal(noControl.additional, null)
})

test('Точная граница в 2 000 стартов и недостача одной копейки', () => {
  const p = {...preset(0), fee: 30000, control: 0}
  for (const [fee, expected] of [[30000, 2000], [29999.99, 2001], [30000.01, 2000]]) {
    const r = calculate({...p, fee})
    assert.equal(r.required, expected)
    assert.equal(r.additional, expected)
  }
})

test('Комиссия контроля может обнулить только дополнительный вклад', () => {
  const p = {...preset(2), click: 100, submit: 100, match: 100, reveal: 100, order: 100, control: 5}
  const r = calculate({...p, support: 677.45})
  assert.ok(r.required > 0)
  assert.equal(r.extra, 0)
  assert.equal(r.additional, null)
  assert.equal(calculate({...p, support: 639.20}).additional, 2000)
})

test('Положительный вклад в копейку на заказ сохраняется при близких суммах', () => {
  const p = {...preset(2), support: 718.04, control: 0}
  const r = calculate(p)
  assert.equal(r.required, 7650000)
  assert.equal(r.additional, 7650000)
  assert.equal(calculate({...p, support: 718.06}).required, null)
})

test('План запуска #41 учитывает охват и обязательства при отказе автора', () => {
  const plan = readFileSync(join(__dirname, '../docs/requirements/pilot-launch.md'), 'utf8')
  const table = plan.split(/\r?\n\r?\n/).find(block => /^\|\s*Сценарий\s*\|/.test(block))
  assert.ok(table, 'Таблица охвата и расходов')
  const [header, , ...rows] = table.split(/\r?\n/)
    .map(line => line.split('|').slice(1, -1).map(cell => cell.trim()))
  assert.deepEqual(header, [
    'Сценарий', 'Охват, %', 'Обе группы', 'На группу', 'Заказы', 'Старты',
    'Привлечение', 'Постоянные', 'Переменные', 'Всего',
  ])

  for (const [scenario, params] of [
    ['С автором', base],
    ['Без автора до договора', {...base, coverage: 35, barter: 0}],
    ['Без автора после оплаты', {...base, coverage: 35}],
  ]) {
    const r = calculate(params)
    const matches = rows.filter(([name]) => name === scenario)
    assert.equal(matches.length, 1, `Для сценария «${scenario}» нужна ровно одна строка`)
    const values = matches[0].slice(1).map(cell => Number(cell.replaceAll(' ', '').replace(',', '.')))
    assert.deepEqual(values, [
      params.coverage, r.pool, r.reach, r.orders, r.starts,
      r.acquisition, r.fixed, r.variable, r.fixed + r.variable,
    ].map(round), scenario)
    assert.ok(r.reach < 5844, scenario)
  }
})
