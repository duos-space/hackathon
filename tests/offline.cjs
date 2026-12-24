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
const textOriginal = 'ДЕМО\nКвитанция <b>билет</b>\n' + 'А'.repeat(120)
const firstVersion = '/api/v1/orders/order-01/documents/d1/versions/1'
const finished = require('../docs/api/fixtures/finished.json')
const revealed = require('../docs/api/fixtures/revealed.json')
const hotelCancelled = require('../docs/api/fixtures/mvp/cancelled.json')
const types = { '.svg': 'image/svg+xml', '.js': 'text/javascript', '.css': 'text/css', '.html': 'text/html',
  '.woff2': 'font/woff2', '.webp': 'image/webp' }

async function check(width, scenario) {
  const profile = mkdtempSync(join(tmpdir(), 'tutu-offline-'))
  let pdf
  let issued = false
  let cancelled = false
  let checkout
  let game = scenario.startsWith('map') ? trip.adventure : undefined
  let signedOut = false
  let cutSession = 0
  let denyTrip = ''
  let brokenCard = false
  let owner = session.accountId
  const staffBinding = { accountId: 'manager-01', offlineBinding: 'staff-01' }
  let staff = false
  let expires = Date.now() + 600_000
  const calls = []
  const failedRead = Promise.withResolvers()
  const server = createServer((req, res) => {
    const path = new URL(req.url, 'http://localhost').pathname
    const send = value => {
      res.setHeader('Content-Type', 'application/json')
      res.end(JSON.stringify(value))
    }
    // Продление входа по клику учитывается отдельно от команд игры и заказа.
    if (path === '/api/v1/session/activity' && req.method === 'POST') {
      if (signedOut || checkout?.expired) return res.writeHead(401).end()
      return send({ ...session, accountId: owner, ...checkout?.identity, tripId: checkout ? checkout.tripId : session.tripId,
        expiresAt: new Date(expires + 10000), idleExpiresAt: new Date(expires) })
    }
    if (path.startsWith('/api/')) calls.push(req.method + ' ' + path)
    if (game) {
      if (path === '/api/v1/adventure') {
        if (signedOut && scenario === 'map-denied') {
          res.writeHead(503).end()
          failedRead.resolve()
          return
        }
        res.setHeader('X-Adventure-Generation', 'a'.repeat(43))
        res.setHeader('X-Adventure-Trip', trip.tripId)
        return send(game)
      }
      if (path === '/api/v1/adventure/advance') {
        if (scenario === 'map-sibling' && game.position === 1) return res.writeHead(409).end()
        const first = require('../docs/api/fixtures/travelling.json').route.points[0]
        const point = { ...first, task: { ...first.task, attempts: 0, result: 'unanswered' } }
        game = { ...game, revision: 4, position: 1, route: { ...game.route, points: [point, ...game.route.points.slice(1)] } }
        return send(game)
      }
      if (path === '/api/v1/session' && signedOut) {
        res.statusCode = 401
        // Иначе соседняя вкладка может отозвать доступ до начала GET игры.
        if (scenario === 'map-denied') return failedRead.promise.then(() => send({ code: 'login_required' }))
        return send({ code: 'login_required' })
      }
      if (path === '/api/v1/trips/trip-01' || path === '/api/v1/trips/trip-01/position') {
        return send({ ...trip, adventure: game, sequence: game.position, revision: game.revision })
      }
    }
    if (checkout && path.startsWith('/api/')) {
      if (path === '/api/v1/adventure') {
        res.setHeader('X-Adventure-Generation', 'a'.repeat(43))
        return send(revealed)
      }
      if (scenario === 'start' && path === '/api/v1/adventure/start' && req.method === 'POST') {
        checkout.expired = true
        return send(trip.adventure)
      }
      if (path === '/api/v1/adventure/itinerary') return send(trip.itinerary)
      if (path === '/api/v1/session') {
        if (checkout.expired) {
          res.statusCode = 401
          return send({ code: 'login_required' })
        }
        return send({ ...session, ...checkout.identity, tripId: checkout.tripId,
          expiresAt: new Date(expires + 10000), idleExpiresAt: new Date(expires) })
      }
      if (path === '/api/v1/trips/trip-01') return send({ ...trip, adventure: revealed })
      if (path === '/api/v1/trips/trip-02') return send({ ...trip, adventure: revealed, tripId: 'trip-02', orderId: 'order-02' })
      if (path === '/api/v1/orders/order-02') return send({ ...checkout.second, tripId: 'trip-02', orderId: 'order-02' })
      if (path === '/api/v1/orders/order-01') {
        const snapshot = checkout.current
        if (!checkout.hold) return send(snapshot)
        const hold = checkout.hold
        checkout.hold = undefined
        return hold(() => send(snapshot))
      }
      if (path === '/api/v1/orders/order-01/cancellations' && req.method === 'POST') {
        let body = ''
        req.on('data', chunk => { body += chunk })
        return req.on('end', () => {
          const ids = JSON.parse(body).serviceIds
          checkout.cancellations.push(ids)
          checkout.current = ids.length === 1 ? hotelCancelled : {
            ...hotelCancelled, status: 'cancelled', documents: [],
            services: order.services.map(item => ({ ...item, status: 'cancelled', verification: 'unknown' })),
            readiness: { canStart: false, boarding: 'closed', reasons: ['game_ticket_invalid'] },
            payment: { ...order.payment, status: 'refunded' }, balanceKopecks: 0, refundedKopecks: order.paidKopecks,
          }
          send(checkout.current)
        })
      }
      if (path === firstVersion && checkout.denied) {
        return checkout.denied.then(() => res.writeHead(403).end())
      }
      if (checkout.current.documents.some(doc =>
        path === '/api/v1/orders/order-01/documents/' + doc.documentId + '/versions/' + doc.version)) {
        if (scenario === 'denied-file' || scenario === 'newer-file') {
          res.setHeader('Content-Type', 'text/plain; charset=utf-8')
          return res.end('ДЕМО ' + path)
        }
        res.setHeader('Content-Type', 'application/pdf')
        return res.end(pdf)
      }
      return res.writeHead(404).end()
    }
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
    if (scenario === 'game-only' && path === '/api/v1/trips' && req.url.includes('period=current')) {
      return send({ items: [] })
    }
    if (path === '/api/v1/trips') return send({ items: [
      { tripId: trip.tripId, stage: 'finished', destination: 'Ярославль' },
      { tripId: 'trip-02', stage: 'finished', destination: 'Тверь' },
    ] })
    if (path === '/api/v1/trips/' + denyTrip || path === '/api/v1/orders/order-02') return res.writeHead(403).end()
    if (path === '/api/v1/trips/trip-02' && scenario === 'game-only') {
      return send({ ...trip, tripId: 'trip-02', gameOnly: true, itinerary: undefined, orderId: undefined,
        adventure: { ...finished, route: { ...finished.route, destination: 'Тверь' } } })
    }
    if (path === '/api/v1/trips/trip-02') return send({ ...trip, tripId: 'trip-02', orderId: 'order-02' })
    if (path === '/api/v1/trips/trip-01') return send({ ...trip, adventure: finished })
    if (path === '/api/v1/orders/order-01') return send({ ...order, documents: issued && !cancelled ? order.documents.slice(0, 1) : [] })
    if (path === firstVersion && issued && !cancelled) {
      if (scenario === 'text') {
        res.setHeader('Content-Type', 'text/plain; charset=utf-8')
        return res.end(textOriginal)
      }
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
  const storedRecords = () => page.evaluate(async () => {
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
  const file = (service, tab = page) => tab.locator('form').filter({ hasText: 'Услуга ' + service + ' ·' })
  async function openFile(service, action, tab = page) {
    await file(service, tab).locator('input[type=password]').fill(password)
    await file(service, tab).getByRole('button', { name: action }).click()
    await tab.locator('iframe[src^="blob:"]').waitFor()
  }
  async function viewDocument(action) {
    const viewer = await context.newPage()
    await viewer.goto(base + '/?offline')
    await openFile('s1', action, viewer)
    return viewer
  }
  async function openOrder(tab, id) {
    const previous = await marker()
    await tab.goto(base + '/?search')
    await tab.getByText(id ? 'Заказ № ' + id : 'Покупатель · ' + session.displayName, { exact: true }).waitFor()
    // Обе вкладки должны получить результат начальной синхронизации до изменения состояния заказа.
    await tab.waitForFunction(old => {
      const value = localStorage.getItem('tutu:offline:v1')
      return value && value !== old
    }, previous)
  }
  async function checkNoAccess(viewer) {
    assert.equal(await marker(), null)
    assert.equal(await storedRecords(), 0)
    await viewer.getByText(/Доступ закрыт/).waitFor()
    assert.equal(await viewer.locator('input, iframe, summary').count(), 0)
    await viewer.close()
    await context.setOffline(true)
    await page.getByText('Справка и поддержка').waitFor()
    // При истечении сессии профиль открывает окно входа поверх копии.
    if (await button('Закрыть аккаунт').isVisible()) await button('Закрыть аккаунт').click()
    await button('Проверить связь').waitFor()
    assert.doesNotMatch(await page.locator('main').innerText(), /Ярославль|Выполнено заданий|Разблокировать/)
    assert.equal(await page.locator('input, iframe, summary').count(), 0)
    assert.match(await page.locator('main').innerText(), /support@/)
  }

  async function liveMap() {
    await launch(false)
    await button('Сохранить поездку').click()
    await button('Обновить копию').waitFor()
    const viewer = page
    const saved = await marker()
    page = await context.newPage()
    const subscriptions = []
    const resumed = Promise.withResolvers()
    let socket
    await page.routeWebSocket('**/api/v1/trip-events', ws => {
      socket = ws
      ws.onMessage(data => {
        subscriptions.push(JSON.parse(data).after)
        if (subscriptions.length === 2) resumed.resolve()
      })
    })
    await page.goto(base + '/?search')
    await page.waitForFunction(old => localStorage.getItem('tutu:offline:v1') !== old, saved)
    await button('Дальше').click()
    await page.getByText('1 из 5', { exact: true }).waitFor()
    if (scenario === 'map-sibling') {
      // После 409 у второй карты нет подписки. Об отзыве узнает первая вкладка.
      const previous = await marker()
      await viewer.routeWebSocket('**/api/v1/trip-events', ws => ws.onMessage(() => {}))
      await viewer.goto(base + '/?search')
      await viewer.waitForFunction(old => localStorage.getItem('tutu:offline:v1') !== old, previous)
      await viewer.getByRole('button', { name: 'Дальше', exact: true }).click()
      await viewer.getByText(/Условия поездки изменились/).waitFor()
      await viewer.locator('.journey-stop').first().click()
      const story = viewer.getByText('Какого цвета был фонарь?')
      await story.waitFor()
      signedOut = true
      await socket.close({ code: 1008 })
      await page.getByText(/Доступ к поездке завершен/).waitFor()
      await page.waitForFunction(() => !localStorage.getItem('tutu:offline:v1'))
      await story.waitFor({ state: 'detached' })
      await viewer.locator('.journey').waitFor({ state: 'detached' })
      assert.equal(await storedRecords(), 0)
      console.log('OK', width, 'px, отзыв доступа к соседней карте после 409')
      return
    }
    const time = await page.locator('.journey-time time').getAttribute('datetime')
    await context.setOffline(true)
    await page.getByText(/Последняя позиция/).waitFor()
    assert.equal(await page.locator('.journey-time time').getAttribute('datetime'), time)
    assert.equal(await button('Дальше').isDisabled(), true)
    await page.locator('.journey-stop').first().click()
    await page.getByText('Какого цвета был фонарь?').waitFor()
    if (scenario === 'map-denied' || scenario === 'map-account') {
      const before = calls.length
      if (scenario === 'map-denied') {
        // На телефоне отказ получает сама карта, на широком экране синхронизируются обе вкладки.
        if (width === 390) await viewer.close()
        signedOut = true
        await context.setOffline(false)
      } else {
        await viewer.evaluate(() => {
          const account = new BroadcastChannel('tutu:account')
          account.postMessage('changed')
          account.close()
        })
      }
      await page.waitForFunction(() => !localStorage.getItem('tutu:offline:v1'))
      await page.locator('.journey').waitFor({ state: 'detached' })
      await page.getByText('Какого цвета был фонарь?').waitFor({ state: 'detached' })
      assert.equal(await storedRecords(), 0)
      assert.deepEqual(subscriptions, [0])
      const requests = calls.slice(before)
      if (scenario === 'map-account') assert.deepEqual(requests, [])
      else {
        assert.ok(requests.includes('GET /api/v1/session'))
        assert.ok(requests.includes('GET /api/v1/adventure'))
        assert.ok(requests.every(path => path.startsWith('GET ')))
      }
      console.log('OK', width, 'px, отзыв доступа к открытой истории и копии', scenario)
      return
    }
    await page.keyboard.press('Escape')
    await layout()
    await context.setOffline(false)
    await page.getByText(/Позиция подтверждена/).waitFor()
    await Promise.race([resumed.promise, require('node:timers/promises').setTimeout(5000, null, { ref: false })])
    await viewer.getByText('Пройдено остановок 1 из 5').waitFor()
    assert.deepEqual(subscriptions, [0, 1])
    assert.deepEqual(calls.filter(call => call.startsWith('POST')), ['POST /api/v1/adventure/advance'])
    signedOut = true
    await socket.close({ code: 1011 })
    await page.getByText(/Доступ к поездке завершен/).waitFor()
    await viewer.getByText(/Доступ закрыт/).waitFor()
    await checkNoAccess(viewer)
    console.log('OK', width, 'px, позиция карты и отзыв доступа к копии')
  }

  async function savedText() {
    issued = true
    await launch(false)
    await button('Сохранить поездку').click()
    await enter(password, 'Открыть и сохранить')
    const readText = async () => {
      assert.equal(await page.locator('pre').textContent(), textOriginal)
      assert.equal(await page.locator('pre b, iframe').count(), 0)
      await layout()
    }
    await readText()
    await context.close()
    const before = calls.length
    await launch(true)
    await button('Разблокировать').waitFor()
    assert.equal(await page.locator('pre').count(), 0)
    await enter('wrong-password', 'Разблокировать')
    await page.getByText(/Проверьте пароль/).waitFor()
    assert.equal(await page.locator('pre').count(), 0)
    await enter(password, 'Разблокировать')
    await readText()
    await button('Закрыть документ').click()
    assert.equal(await page.locator('pre').count(), 0)
    assert.equal(calls.length, before)
    console.log('OK', width, 'px, TXT без сети')
  }

  async function gameOnly() {
    issued = true
    await launch(false)
    pdf = await page.pdf()
    await button('Сохранить поездку').click()
    await enter(password, 'Открыть и сохранить')
    await pdfVisible()
    const saved = await marker()
    await button('Выбрать поездку').click()
    await button('История поездок').click()
    await button('Сохранить · Тверь · Завершена').click()
    await page.getByText('Поездку без расчета нельзя сохранить для просмотра без сети.', { exact: true }).waitFor()
    assert.equal(await marker(), saved)
    assert.ok(!calls.includes('GET /api/v1/orders/order-02'))
    await context.setOffline(true)
    await page.getByText(/Нет сети/).waitFor()
    assert.match(await page.locator('main').innerText(), /Ярославль/)
    await enter(password, 'Разблокировать')
    await pdfVisible()
    console.log('OK', width, 'px, game-only')
  }

  async function deniedFile() {
    const newer = scenario === 'newer-file'
    const save = 'Открыть и сохранить'
    const unlock = 'Разблокировать'
    async function openText(tab, service, action, version) {
      const form = file(service, tab).filter({ hasText: 'Версия ' + version })
      await form.locator('input[type=password]').fill(password)
      await form.getByRole('button', { name: action }).click()
      const id = service === 's1' ? 'd1' : 'd4'
      assert.equal(await tab.locator('pre').textContent(), 'ДЕМО /api/v1/orders/order-01/documents/' + id + '/versions/' + version)
    }
    checkout = { tripId: trip.tripId, current: order }
    await launch(false)
    await button('Сохранить поездку').click()
    await openText(page, 's4', save, 1)
    await button('Закрыть документ').click()
    await openText(page, 's1', save, 1)
    await openOrder(page, 'order-01')
    const viewer = await context.newPage()
    await viewer.goto(base + '/?offline')
    await openText(viewer, 's1', unlock, 1)
    await page.getByText('Квитанция · Пассажир 1', { exact: true }).click()
    let release
    checkout.denied = new Promise(resolve => { release = resolve })
    const [request] = await Promise.all([
      page.waitForRequest(base + firstVersion),
      button('Скачать оригинал').click(),
    ])
    try {
      if (newer) {
        // Отказ для версии 1 придет уже после сохранения версии 2 того же оригинала.
        checkout.current = { ...order, documents: order.documents.map(doc =>
          doc.documentId === 'd1' ? { ...doc, version: 2 } : doc) }
        await viewer.getByRole('button', { name: 'Обновить копию' }).click()
        await openText(viewer, 's1', save, 2)
      }
    } finally {
      release()
    }
    assert.equal((await request.response()).status(), 403)
    await page.getByRole('alert').waitFor()
    // Сеть отключаем после проверки закрытия, иначе сам offline скроет открытый TXT.
    if (!newer) await viewer.locator('pre').waitFor({ state: 'detached' })
    await context.setOffline(true)
    await page.getByText(/Нет сети/).waitFor()
    await page.getByText('Документы · сохранено ' + (newer ? 2 : 1)).waitFor()
    assert.equal(await file('s1').filter({ hasText: 'Версия 1' }).count(), 0)
    await openText(page, 's4', unlock, 1)
    if (newer) {
      await button('Закрыть документ').click()
      await openText(page, 's1', unlock, 2)
    }
    assert.ok(calls.every(path => path.startsWith('GET ')))
    console.log('OK', width, 'px,', scenario)
  }

  async function baseline() {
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
    assert.equal(await storedRecords(), 0)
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

    await context.close()
    checkout = { tripId: trip.tripId, current: order, second: order, expired: false, cancellations: [] }
    expires = Date.now() + 600_000
    await launch(false)
    await button('Сохранить поездку').click()
    await openFile('s1', 'Открыть и сохранить')
    checkout.tripId = 'trip-02'
    await openOrder(page, 'order-02')
    await context.setOffline(true)
    await button('Разблокировать').waitFor()
    assert.equal(await page.locator('.checkout').count(), 0)
    checkout.second = hotelCancelled
    const beforeRestore = calls.length
    await context.setOffline(false)
    await page.getByText('Заказ № order-02', { exact: true }).waitFor()
    await page.getByText('Частичный возврат', { exact: true }).waitFor()
    assert.ok(calls.slice(beforeRestore).includes('GET /api/v1/orders/order-02'))
    assert.ok(calls.every(path => path.startsWith('GET ')))

    checkout.tripId = trip.tripId
    await openOrder(page, 'order-01')
    const viewer = await viewDocument('Разблокировать')
    checkout.expired = true
    await button('Обновить заказ').click()
    await page.getByText(/Войдите в аккаунт/).waitFor()
    await checkNoAccess(viewer)

    checkout.expired = false
    await context.setOffline(false)
    await page.goto(base + '/?offline')
    await button('Сохранить поездку').click()
    await openFile('s1', 'Открыть и сохранить')
    await button('Закрыть документ').click()
    await openFile('s4', 'Открыть и сохранить')
    const current = await context.newPage()
    await openOrder(current, 'order-01')
    const cancel = async () => {
      await current.getByRole('checkbox', { name: 'Подтверждаю отмену выбранных услуг' }).check()
      await current.getByRole('button', { name: 'Отменить без штрафа' }).click()
    }
    await openFile('s4', 'Разблокировать')
    await current.getByRole('checkbox', { name: /Отменить услугу .*Демо-отель/ }).check()
    await cancel()
    await current.getByText('Частичный возврат', { exact: true }).waitFor()
    await page.getByText('Документы · сохранено 1').waitFor()
    assert.equal(await page.locator('iframe').count(), 0)
    assert.equal(await file('s4').count(), 0)
    await context.setOffline(true)
    await current.getByText('Документы · сохранено 1').waitFor()
    await page.getByText(/Нет сети/).waitFor()
    await openFile('s1', 'Разблокировать')
    await context.setOffline(false)
    await current.getByText('Заказ № order-01', { exact: true }).waitFor()
    await current.getByRole('button', { name: 'Выбрать все для отмены' }).click()
    await cancel()
    await current.getByText('Оформление отменено', { exact: true }).waitFor()
    await context.setOffline(true)
    await current.getByText('Документы · сохранено 0').waitFor()
    assert.equal(await current.locator('input[type=password], iframe').count(), 0)
    assert.deepEqual(checkout.cancellations, [['s4'], ['s1', 's2', 's3']])
    assert.deepEqual(calls.filter(path => !path.startsWith('GET ')), Array(2).fill('POST /api/v1/orders/order-01/cancellations'))
    console.log('OK', width, 'px, оформление, 401, возврат к заказу и отмена')
  }

  async function changeOwner() {
    const viewer = await viewDocument('Разблокировать')
    checkout.identity = { accountId: 'customer-02', offlineBinding: 'binding-02', displayName: 'Другой покупатель' }
    const [response] = await Promise.all([
      page.waitForResponse(base + '/api/v1/session'),
      button('Обновить заказ').click(),
    ])
    assert.equal(response.status(), 200)
    await page.getByText('Покупатель · Другой покупатель').waitFor()
    await checkNoAccess(viewer)
  }

  async function lateOrder() {
    // Замораживаем только ответ оформления. Соседняя вкладка уже увидит выданный билет.
    const held = new Promise((resolve, reject) => {
      const timer = setTimeout(() => reject(new Error('Не получен запрос заказа')), 10000)
      checkout.hold = release => { clearTimeout(timer); resolve(release) }
    })
    const [release] = await Promise.all([held, button('Обновить заказ').click()])
    checkout.current = order
    let viewer
    let verified = false
    try {
      await button('Проверяем данные…').waitFor()
      viewer = await viewDocument('Открыть и сохранить')
      if (scenario === 'revoked') checkout.current = { ...order, documents: [] }
      page.on('request', request => {
        if (request.method() === 'GET' && request.url() === base + '/api/v1/orders/order-01') verified = true
      })
    } finally {
      release()
    }
    await button('Обновить заказ').waitFor()
    assert.equal(await page.locator('.checkout fieldset').isDisabled(), false)
    assert.ok(verified, 'Нужна повторная сверка заказа после изменения копии')
    if (scenario === 'revoked') await viewer.locator('iframe').waitFor({ state: 'detached' })
    await context.setOffline(true)
    await page.getByText('Нет сети. Доступен только просмотр.').waitFor()
    if (scenario === 'issued') {
      await page.getByText('Документы · сохранено 1').waitFor()
      await openFile('s1', 'Разблокировать')
    } else {
      await page.getByText('Документы · сохранено 0').waitFor()
      assert.equal(await page.locator('input[type=password], iframe').count(), 0)
    }
  }

  try {
    if (game) return await liveMap()
    if (scenario === 'baseline') return await baseline()
    if (scenario === 'text') return await savedText()
    if (scenario === 'game-only') return await gameOnly()
    if (scenario === 'denied-file' || scenario === 'newer-file') return await deniedFile()
    checkout = { tripId: trip.tripId, current: ['owner', 'start', 'checkout-denied'].includes(scenario) ? order : { ...order, documents: [] } }
    await launch(false)
    await button('Сохранить поездку').waitFor()
    pdf = await page.pdf()
    await button('Сохранить поездку').click()
    await button('Обновить копию').waitFor()
    if (scenario === 'owner') {
      await openFile('s1', 'Открыть и сохранить')
      checkout.tripId = undefined
    }
    await openOrder(page, checkout.tripId && 'order-01')
    if (scenario === 'checkout-denied') {
      const viewer = await viewDocument('Открыть и сохранить')
      assert.ok(await button('Начать поездку').isEnabled())
      checkout.expired = true
      const response = viewer.waitForResponse(base + '/api/v1/session')
      await viewer.reload()
      assert.equal((await response).status(), 401)
      await viewer.getByText(/Для доступа войдите в свой аккаунт|Доступ закрыт/).waitFor()
      await page.waitForFunction(() => !localStorage.getItem('tutu:offline:v1'))
      await page.getByText('Заказ № order-01', { exact: true }).waitFor({ state: 'detached' })
      assert.equal(await button('Начать поездку').count(), 0)
      assert.equal(await storedRecords(), 0)
      assert.ok(calls.every(path => path.startsWith('GET ')))
      console.log('OK', width, 'px, отзыв доступа к заказу из соседней вкладки')
      return
    }
    if (scenario === 'start') {
      const viewer = await viewDocument('Открыть и сохранить')
      const before = calls.length
      await button('Начать поездку').click()
      await page.getByText(/Доступ к поездке завершен/).waitFor()
      assert.deepEqual(calls.slice(before), ['POST /api/v1/adventure/start', 'GET /api/v1/session'])
      await viewer.getByText(/Доступ закрыт/).waitFor()
      await checkNoAccess(viewer)
      console.log('OK', width, 'px, отзыв копии и документа при старте')
      return
    }
    if (scenario === 'owner') await changeOwner()
    else await lateOrder()
    assert.ok(calls.every(path => path.startsWith('GET ')))
    console.log('OK', width, 'px,', scenario)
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
  const scenarios = ['baseline', 'owner', 'issued', 'revoked', 'text', 'denied-file', 'newer-file', 'game-only',
    'map', 'map-denied', 'map-account', 'map-sibling', 'start', 'checkout-denied']
  const selected = process.argv.slice(2)
  for (const scenario of selected.length ? selected : scenarios) {
    assert.ok(scenarios.includes(scenario), 'Неизвестный сценарий ' + scenario)
    for (const width of [390, 1440]) await check(width, scenario)
  }
}

main().catch(error => { console.error(error); process.exitCode = 1 })
