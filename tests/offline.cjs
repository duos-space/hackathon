// Запуск после production-сборки. Нужны Playwright и Chromium.
const { chromium } = require('playwright')
const { createServer } = require('node:http')
const { mkdtempSync, readFileSync, rmSync } = require('node:fs')
const { tmpdir } = require('node:os')
const { extname, join } = require('node:path')
const assert = require('node:assert/strict')
const trip = require('../docs/api/fixtures/mvp/trip.json')
const order = require('../docs/api/fixtures/mvp/ready.json')
const session = require('../docs/api/fixtures/mvp/session.json')
const finished = require('../docs/api/fixtures/finished.json')
const types = { '.svg': 'image/svg+xml', '.js': 'text/javascript', '.css': 'text/css', '.html': 'text/html',
  '.woff2': 'font/woff2', '.webp': 'image/webp' }

async function check(width) {
  const profile = mkdtempSync(join(tmpdir(), 'tutu-offline-'))
  let pdf
  let issued = false
  let cancelled = false
  let cutSession = 0
  let denyTrip = ''
  let brokenCard = false
  let owner = session.accountId
  const staffBinding = { accountId: 'manager-01', offlineBinding: 'staff-01' }
  let staff = false
  let expires = Date.now() + 600_000
  const calls = []
  const server = createServer((req, res) => {
    const path = new URL(req.url, 'http://localhost').pathname
    const send = value => {
      res.setHeader('Content-Type', 'application/json')
      res.end(JSON.stringify(value))
    }
    if (path.startsWith('/api/')) calls.push(req.method + ' ' + path)
    if (path === '/api/v1/session' && cutSession && --cutSession === 0) {
      // HTTP 200 уже получен, но соединение закрывается до конца тела ответа.
      res.writeHead(200, { 'Content-Type': 'application/json', 'Content-Length': 512, Connection: 'close' })
      return res.end('{"accountId":')
    }
    if (path === '/api/v1/session' && staff) return send({
      ...staffBinding, displayName: 'Тестовый сотрудник', role: 'manager', permissions: ['view'],
      expiresAt: new Date(expires + 10000), idleExpiresAt: new Date(expires),
    })
    if (path === '/api/v1/session') return send({ ...session, accountId: owner,
      expiresAt: new Date(expires + 10000), idleExpiresAt: new Date(expires) })
    if (path === '/api/v1/trips') return send({ items: [
      { tripId: trip.tripId, stage: 'finished', destination: 'Ярославль' },
      { tripId: 'trip-02', stage: 'finished', destination: 'Тверь' },
    ] })
    if (path === '/api/v1/trips/' + denyTrip || path === '/api/v1/orders/order-02') return res.writeHead(403).end()
    if (path === '/api/v1/trips/trip-02') return send({ ...trip, tripId: 'trip-02', orderId: 'order-02' })
    if (path === '/api/v1/trips/trip-01') return send({ ...trip, adventure: finished })
    if (path === '/api/v1/orders/order-01') return send({ ...order, documents: issued && !cancelled ? order.documents.slice(0, 1) : [] })
    if (path === '/api/v1/orders/order-01/documents/d1/versions/1' && issued && !cancelled) {
      res.setHeader('Content-Type', 'application/pdf')
      return res.end(pdf)
    }
    const file = path === '/' ? '/index.html' : path.replace('/postcards/demo/', '/postcards/')
    if ((cancelled && file.includes('p1.svg')) || !/^\/(assets\/|postcards\/|index\.html$|offline-sw\.js$)/.test(file)) {
      return res.writeHead(404).end()
    }
    res.setHeader('Content-Type', types[extname(file)])
    if (brokenCard && file === '/postcards/p1.svg') return res.end('<svg xmlns="http://www.w3.org/2000/svg"><path')
    res.end(readFileSync(join(__dirname, '../frontend/dist', file)))
  })
  await new Promise(resolve => server.listen(0, '127.0.0.1', resolve))
  const base = 'http://127.0.0.1:' + server.address().port
  let context
  let page
  const launch = async offline => {
    context = await chromium.launchPersistentContext(profile, {
      channel: process.env.OFFLINE_BROWSER, headless: true, viewport: { width, height: 850 }, offline,
    })
    context.setDefaultTimeout(12000)
    page = context.pages()[0]
    page.on('pageerror', error => console.error(error.message))
    if (staff) {
      await page.routeWebSocket('**/api/v1/staff/access-events', socket => {
        socket.send(JSON.stringify({ type: 'active', ...staffBinding }))
      })
    }
    await page.goto(base + (staff ? '/?staff' : offline ? '/?search' : '/?offline'))
  }
  const button = name => page.getByRole('button', { name, exact: true })
  const enter = async (password, action) => {
    await page.locator('input[type=password]').fill(password)
    await button(action).click()
  }
  const password = 'demo-local-only'
  const pdfVisible = () => page.locator('iframe[src^="blob:"]').waitFor()
  const layout = async () => assert.ok(await page.evaluate(() => document.documentElement.scrollWidth <= innerWidth))
  const marker = () => page.evaluate(() => localStorage.getItem('tutu:offline:v1'))
  try {
    await launch(false)
    await button('Сохранить поездку').waitFor()
    assert.match(await page.locator('main').innerText(), /Доступ до/)
    pdf = await page.pdf()
    await button('Сохранить поездку').click()
    await button('Обновить копию').waitFor()
    assert.equal(await page.locator('input').count(), 0)
    assert.ok(!calls.some(path => path.includes('documents')))
    issued = true
    await button('Обновить копию').click()
    await enter(password, 'Открыть и сохранить')
    await pdfVisible()
    const cached = await page.evaluate(async () => (await Promise.all((await caches.keys()).map(async key =>
      (await caches.open(key)).keys().then(list => list.map(request => new URL(request.url).pathname))))).flat())
    assert.ok(cached.includes('/') && cached.every(path => path === '/' || path.startsWith('/assets/')))
    const saved = await marker()
    assert.ok(saved)
    const checkPreserved = async () => {
      await page.getByText(/Не удалось обновить/).waitFor()
      assert.equal(await marker(), saved)
      await button('Разблокировать').waitFor()
      assert.match(await page.locator('main').innerText(), /Ярославль/)
    }
    cutSession = 2
    await button('Обновить копию').click()
    await checkPreserved()
    assert.equal(cutSession, 0)
    for (denyTrip of ['trip-02', '']) {
      await button('Выбрать поездку').click()
      await button('Сохранить · Тверь · Завершена').click()
      await checkPreserved()
      assert.equal(calls.at(-1), denyTrip ? 'GET /api/v1/trips/trip-02' : 'GET /api/v1/orders/order-02')
    }
    brokenCard = true
    await button('Обновить копию').click()
    await checkPreserved()
    brokenCard = false
    await context.close()
    await launch(true)
    await button('Разблокировать').waitFor()
    await page.locator('summary').first().click()
    await page.waitForFunction(() => document.querySelector('details img')?.naturalWidth > 0)
    await layout()
    assert.match(await page.locator('main').innerText(), /Выполнено заданий 2/)
    await enter('incorrect-password', 'Разблокировать')
    await page.getByRole('alert').waitFor()
    await enter(password, 'Разблокировать')
    await pdfVisible()
    cancelled = true
    await context.setOffline(false)
    await page.getByText(/Не удалось обновить/).waitFor()
    assert.equal(await page.locator('iframe').count(), 0)
    await context.setOffline(true)
    await page.getByText(/Нет сети/).waitFor()
    assert.equal(await page.locator('input').count(), 0)
    assert.match(await page.locator('main').innerText(), /Ярославль/)
    cancelled = false
    await context.setOffline(false)
    await page.locator('input').waitFor()
    denyTrip = 'trip-01'
    await button('Обновить копию').click()
    await page.getByText(/Для доступа войдите/).waitFor()
    assert.equal(await marker(), null)
    assert.equal(await page.locator('summary').count(), 0)
    denyTrip = ''
    await button('Проверить связь').click()
    await button('Сохранить поездку').click()
    await button('Обновить копию').waitFor()
    owner = 'another-owner'
    await button('Обновить копию').click()
    await page.getByText(/Для доступа войдите/).waitFor()
    assert.ok(!(await page.locator('main').innerText()).includes('Ярославль'))
    owner = session.accountId
    await button('Проверить связь').click()
    await button('Выбрать поездку').click()
    await button('Сохранить · Ярославль · Завершена').click()
    await button('Обновить копию').waitFor()
    const other = await context.newPage()
    await other.goto(base + '/?offline')
    await other.getByRole('button', { name: 'Обновить копию' }).waitFor()
    await button('Удалить копию').click()
    await other.getByText(/Доступ закрыт/).waitFor()
    assert.equal(await other.locator('summary').count(), 0)
    await other.close()
    await button('Проверить связь').click()
    await button('Сохранить поездку').click()
    await button('Обновить копию').waitFor()
    await page.evaluate(() => new BroadcastChannel('tutu:account').postMessage('changed'))
    await page.getByText(/Доступ закрыт/).waitFor()
    assert.equal(await page.locator('summary').count(), 0)
    await button('Проверить связь').click()
    await button('Сохранить поездку').click()
    await enter(password, 'Открыть и сохранить')
    await pdfVisible()
    assert.ok(await marker())
    await context.close()
    staff = true
    await launch(false)
    await page.getByText('Тестовый сотрудник · Менеджер').waitFor()
    await context.setOffline(true)
    await page.getByRole('link', { name: 'К игре' }).click()
    await page.getByText(/Для доступа войдите|Нет сети/).waitFor()
    assert.doesNotMatch(await page.locator('main').innerText(), /Ярославль|Выполнено заданий|Разблокировать/)
    assert.match(await page.locator('main').innerText(), /support@/)
    assert.equal(await page.locator('input, iframe, summary').count(), 0)
    assert.equal(await marker(), null)
    const records = await page.evaluate(async () => {
      const db = await new Promise((resolve, reject) => {
        const request = indexedDB.open('tutu:offline:v1')
        request.onsuccess = () => resolve(request.result)
        request.onerror = () => reject(request.error)
      })
      const result = db.transaction('offline').objectStore('offline').count()
      db.close()
      return new Promise((resolve, reject) => {
        result.onsuccess = () => resolve(result.result)
        result.onerror = () => reject(result.error)
      })
    })
    assert.equal(records, 0)
    staff = false
    expires = Date.now() + 6000
    await context.setOffline(false)
    await button('Сохранить поездку').click()
    await enter(password, 'Открыть и сохранить')
    await pdfVisible()
    await context.setOffline(true)
    await enter(password, 'Разблокировать')
    await pdfVisible()
    await page.getByText(/Доступ закрыт/).waitFor()
    assert.equal(await page.locator('iframe').count(), 0)
    assert.match(await page.locator('main').innerText(), /support@/)
    assert.ok(calls.every(path => path.startsWith('GET ')))
    console.log('OK', width, 'px,', calls.length, 'GET')
  } catch (error) {
    console.error((await page?.locator('main').innerText({ timeout: 1000 }).catch(() => ''))?.slice(0, 440))
    throw error
  } finally {
    await context?.close()
    server.close()
    assert.equal(require('node:path').dirname(profile), tmpdir())
    rmSync(profile, { recursive: true, force: true })
  }
}

async function main() {
  for (const width of [390, 1440]) await check(width)
}

main().catch(error => { console.error(error); process.exitCode = 1 })
