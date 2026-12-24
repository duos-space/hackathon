import { execFileSync } from 'node:child_process'
import { devNull } from 'node:os'
import { randomBytes, randomUUID } from 'node:crypto'
import { once } from 'node:events'
import { createServer } from 'node:net'
import { resolve } from 'node:path'
import { expect, test } from '@playwright/test'
import { api, button, catalog, reveal, snapshot } from './adventure.js'

async function localStack() {
  const endpoint = execFileSync('docker', ['context', 'inspect', '--format', '{{.Endpoints.docker.Host}}'],
    { encoding: 'utf8' }).trim()
  for (const address of [endpoint, process.env.DOCKER_HOST].filter(Boolean)) {
    if (!address.startsWith('unix:///') && !address.startsWith('npipe:////./pipe/')) {
      throw Error('Для отказа БД нужен локальный Docker через Unix socket или named pipe')
    }
  }
  const socket = createServer().listen(0, '127.0.0.1')
  await once(socket, 'listening')
  const port = socket.address().port
  await new Promise(done => socket.close(done))
  const origin = 'http://127.0.0.1:' + port
  const project = 'stability-' + randomUUID()
  const env = {
    ...process.env, PORT: String(port), DB_PORT: '0', DB_TLS: 'false',
    SUPPLIER_URL: '', SUPPLIER_TOKEN: '', TRIP_GATEWAY_KEY: '',
    TWILIO_TEST_ACCOUNT_SID: '', TWILIO_TEST_AUTH_TOKEN: '',
    YOOKASSA_SHOP_ID: '', YOOKASSA_SECRET_KEY: '', YOOKASSA_RETURN_URL: '',
    DB_NAME: 'stability', DB_USER: 'player', DB_PASSWORD: randomBytes(24).toString('hex'),
    MYSQL_ROOT_PASSWORD: randomBytes(24).toString('hex'),
  }
  const network = env.STABILITY_SUBNET ? ['-f', 'tests/stability/subnet.yaml'] : []
  const compose = (...args) => execFileSync('docker',
    ['compose', '--env-file', devNull, '-p', project, '-f', 'compose.yaml', ...network, '--profile', 'demo', ...args],
    { env, cwd: resolve(import.meta.dirname, '../..'), encoding: 'utf8', stdio: ['ignore', 'pipe', 'inherit'] })
  async function ready() {
    await expect.poll(async () => {
      const response = await fetch(origin + '/health', { signal: AbortSignal.timeout(3000) }).catch(() => null)
      return response?.status
    }, { timeout: 60_000, intervals: [200] }).toBe(200)
    return performance.now()
  }
  console.log(project)
  return { origin, compose, ready }
}

async function request(page, action, click, status = 200) {
  const [response] = await Promise.all([page.waitForResponse('**' + api + action, { timeout: 12000 }), click()])
  expect(response.request().method()).toBe(action ? 'POST' : 'GET')
  expect(response.status()).toBe(status)
  // При 503 клиент обрабатывает статус и не читает тело ответа.
  if (status === 200) return response.json()
}

const state = async page => (await snapshot(page)).state
const form = page => page.locator('form').evaluate(el => [...new FormData(el)])
const refresh = page => button(page, 'Обновить данные')
const next = page => button(page, 'Дальше')
const map = page => page.getByRole('group', { name: 'Карта маршрута' })

async function profile(browser, origin, name, viewport) {
  const context = await browser.newContext({ viewport, serviceWorkers: 'block', hasTouch: name === 'Б',
    isMobile: name === 'Б' })
  await context.route('**/*', route =>
    new URL(route.request().url()).origin === origin ? route.continue() : route.abort())
  await context.routeWebSocket('**/*', socket => socket.close())
  const page = await context.newPage()
  await page.clock.install()
  await page.goto(origin + '/?search')
  await expect(button(page, 'Заполнить демоанкету')).toBeVisible()
  const empty = await state(page)
  expect(empty).toMatchObject({ stage: 'form', revision: 0, passport: [], dictionaries: { catalogVersion: catalog.dictionaries.catalogVersion } })
  return { page, name, empty, defaults: await form(page) }
}

async function begin(player, index, round) {
  const { page, empty, defaults } = player
  if (round > 1) {
    const previous = await state(page)
    await button(page, 'Новая поездка').click()
    const fresh = await request(page, '/restart', () => button(page, 'Начать заново').click())
    expect(fresh).toEqual({ ...empty, revision: previous.revision + 1 })
    await expect(button(page, 'Заполнить демоанкету')).toBeVisible()
    expect(await form(page)).toEqual(defaults)
  }
  await button(page, 'Заполнить демоанкету').click()
  await expect(page.getByLabel('Начало поездки')).toHaveValue(catalog.demo.dateFrom)
  await expect(page.getByLabel('Конец поездки')).toHaveValue(catalog.demo.dateTo)
  const route = await reveal(page, index, ['early', 'reduced', 'restore'][round - 1])
  await button(page, 'Перейти к тестовой оплате').click()
  const started = await request(page, '/start', () => button(page, 'Оплатить и начать игру').click())
  expect(started).toMatchObject({ stage: 'travelling', position: 0, passport: [], route: { destination: route.destination } })
  await expect(map(page)).toBeVisible()
  Object.assign(player, route, { cards: [], position: 0 })
}

async function choose(dialog, { type, options, answer }) {
  if (type !== 'order') {
    for (const option of options.filter(o => answer.includes(o.id))) {
      await dialog.getByLabel(option.text, { exact: true }).check()
    }
    return
  }
  const order = [...options]
  for (const [i, id] of answer.entries()) {
    const from = order.findIndex(o => o.id === id)
    const [option] = order.splice(from, 1)
    for (let j = from; j > i; j--) await button(dialog, option.text + ', переместить вверх').click()
    order.splice(i, 0, option)
  }
}

async function loseAnswer(page, submit, other) {
  const before = await state(page)
  const sent = []
  const record = req => { if (req.url().endsWith(api + '/answer')) sent.push(req.method()) }
  page.on('request', record)
  let committed
  await page.route('**' + api + '/answer', async route => {
    const response = await route.fetch()
    expect(response.status()).toBe(200)
    committed = await response.json()
    await route.abort('connectionreset')
  }, { times: 1 })
  await submit.click()
  await expect(refresh(page)).toBeVisible()
  await page.context().setOffline(true)
  await step(other)
  await page.context().setOffline(false)
  const start = performance.now()
  const restored = await request(page, '', () => refresh(page).click())
  await expect(page.getByText('Верно! Открытка в паспорте')).toBeVisible()
  await expect(button(page, 'К маршруту')).toBeEnabled()
  console.log('Ответ A, мс', Math.round(performance.now() - start))
  page.off('request', record)
  expect(sent).toEqual(['POST'])
  expect(restored).toEqual(committed)
  expect(restored.revision).toBe(before.revision + 1)
}

async function step(player, { skip = false, loseWhile } = {}) {
  const { page, points, cards, position } = player
  const point = points[position]
  await button(page, 'Ускоренная скорость').click()
  await button(page, position ? 'Продолжить' : 'Поехали').click()
  await expect(button(page, 'Пауза')).toBeVisible()
  const advanced = await request(page, '/advance', () => page.clock.fastForward(5100))
  player.position++
  expect(advanced.position).toBe(player.position)
  if (player.position < 5) await button(page, 'Пауза').click()
  await page.getByRole('list', { name: 'Остановки маршрута' }).getByRole('button').nth(position).click()
  const dialog = page.getByRole('dialog')
  await expect(dialog.getByText(point.story)).toBeVisible()
  if (!skip) {
    await button(dialog, 'К заданию').click()
    await choose(dialog, point.task)
    const submit = button(dialog, 'Проверить ответ')
    if (loseWhile) await loseAnswer(page, submit, loseWhile)
    else await request(page, '/answer', () => submit.click())
    await expect(dialog.getByText('Верно! Открытка в паспорте')).toBeVisible()
    cards.push({ pointId: point.pointId, ...point.postcard })
  }
  await button(dialog, 'К маршруту').click()
  const saved = await state(page)
  expect(saved.passport).toEqual(cards)
  if (!skip) expect(saved.route.points[position].task).toMatchObject({ attempts: 1, result: 'correct' })
}

async function finish(player, round) {
  const { page, name, points, destination, cards } = player
  while (player.position < 5) await step(player, { skip: name === 'Б' && player.position === 3 })
  await page.clock.fastForward(500)
  const final = await request(page, '/finish', () => button(page, 'Завершить поездку').click())
  expect(cards).toHaveLength(name === 'Б' ? 4 : 5)
  expect(final).toMatchObject({ stage: 'finished', position: 5, route: { destination } })
  expect(final.summary).toEqual({ completedCount: cards.length, visitedPointIds: points.map(p => p.pointId) })
  expect(final.passport).toEqual(cards)
  for (const reload of [false, true]) {
    if (reload) await page.reload()
    await expect(page.getByRole('heading', { name: destination, exact: true })).toBeVisible()
    await expect(page.getByText('Выполнено заданий ' + cards.length + ' из 5')).toBeVisible()
    await expect(page.getByRole('list', { name: 'Посещенные места' }).getByRole('listitem'))
      .toHaveText(points.map(p => p.name))
    await expect(page.getByRole('list', { name: 'Собранные открытки' }).locator('strong'))
      .toHaveText(cards.map(c => c.title))
    expect(await state(page)).toEqual(final)
  }
  console.log(round, name, destination, final.position, final.summary.completedCount, final.passport.length)
}

async function outage(stack, players) {
  const { compose, origin, ready } = stack
  for (const player of players) {
    player.saved = await state(player.page)
    await player.page.clock.fastForward(500)
  }
  compose('stop', 'db')
  expect((await fetch(origin + '/health', { signal: AbortSignal.timeout(5000) })).status).toBe(503)
  console.log('БД остановлена, /health 503')
  await Promise.all(players.map(async ({ page, points, position }) => {
    await request(page, '/advance', () => next(page).click(), 503)
    await request(page, '', () => refresh(page).click(), 503)
    console.log('Статус шага и чтения 503, позиция', position)
    await expect(refresh(page)).toBeEnabled()
    await expect(next(page)).toBeDisabled()
    await expect(map(page).getByRole('img')).toHaveAccessibleName('Поезд на остановке «' + points[position - 1].name + '»')
  }))
  for (const service of ['db', 'app']) {
    console.log('Возврат', service)
    if (service === 'db') compose('start', 'db')
    else compose('restart', 'app')
    const start = await ready()
    await Promise.all(players.map(async ({ page, name, saved, points, position }) => {
      const restored = await request(page, '', () => service === 'db' ? refresh(page).click() : page.reload())
      await expect(next(page)).toBeEnabled()
      await expect(map(page).getByRole('img')).toHaveAccessibleName('Поезд на остановке «' + points[position - 1].name + '»')
      console.log(service, name, 'мс', Math.round(performance.now() - start))
      expect(restored).toEqual(saved)
      expect(await state(page)).toEqual(saved)
      await button(page, /^Паспорт/).click()
      await expect(page.getByRole('dialog').locator('li strong')).toHaveText(saved.passport.map(c => c.title))
      await button(page, 'К маршруту').click()
    }))
  }
}

test('Два профиля, шесть поездок, потеря ответа, отказ MySQL и перезапуск Go', async ({ browser }) => {
  const stack = await localStack()
  const { compose, ready, origin } = stack
  try {
    compose('build', '--build-arg', 'VITE_MODE=game-demo', 'app')
    compose('up', '-d', '--wait', '--wait-timeout', '180', 'db')
    compose('run', '--rm', 'migrate')
    compose('up', '-d', '--no-build', 'app')
    await ready()
    console.log('Chrome', browser.version(), 'app', compose('images', '-q', 'app').trim())
    const a = await profile(browser, origin, 'A', { width: 1440, height: 900 })
    const b = await profile(browser, origin, 'Б', { width: 390, height: 844 })
    for (const round of [1, 2, 3]) {
      await test.step('Поездка ' + round, async () => {
        const other = await state(b.page)
        await begin(a, round - 1, round)
        expect(await state(b.page)).toEqual(other)
        const first = await state(a.page)
        await begin(b, round % 3, round)
        expect(await state(a.page)).toEqual(first)
        expect(a.destination).not.toBe(b.destination)
        if (round === 2) await step(a, { loseWhile: b })
        if (round === 3) {
          await Promise.all([step(a), step(b)])
          await Promise.all([step(a), step(b)])
          await step(b)
          await outage(stack, [a, b])
        }
        await Promise.all([finish(a, round), finish(b, round)])
      })
    }
  } finally {
    compose('down', '--volumes', '--rmi', 'local')
  }
})
