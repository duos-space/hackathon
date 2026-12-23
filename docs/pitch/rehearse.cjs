// Только для локальной репетиции на версиях из README. Игровые ответы дает сервер.
const { chromium } = require('playwright')
const { resolve } = require('node:path')
const { access } = require('node:fs/promises')
const assert = require('node:assert/strict')

const origin = 'http://127.0.0.1:18225'
const api = origin + '/api/v1/adventure'
const [envelopes, journey, mode] = process.argv.slice(2)
const loseStart = mode === '--check-lost-start'
const check = mode === '--check' || loseStart

async function rehearse() {
  if (!envelopes || !journey || (mode && !check)) {
    throw new Error('Укажите каталоги dist для #15 и #20. Режим проверки: --check или --check-lost-start.')
  }
  for (const dir of [envelopes, journey]) await access(resolve(dir, 'index.html'))
  const health = await fetch(origin + '/health', { signal: AbortSignal.timeout(5000) })
  if (!health.ok || (await health.json()).status !== 'ok') throw new Error('Проверьте локальный API.')

  const browser = await chromium.launch({ channel: 'chrome', headless: check })
  try {
    const page = await browser.newPage({
      viewport: check ? { width: 1440, height: 900 } : null, serviceWorkers: 'block',
    })
    let dist = envelopes
    let generation
    let startRequests = 0
    let dropped = false
    let reread = false
    await page.route('**/*', async route => {
      const req = route.request()
      const url = new URL(req.url())
      if (url.origin !== origin) return route.abort()
      if (url.pathname === '/api/v1/adventure' && req.method() === 'GET') {
        const response = await route.fetch({ maxRedirects: 0 })
        generation = response.headers()['x-adventure-generation']
        if (dropped && dist === envelopes) reread = true
        return route.fulfill({ response })
      }
      if (req.url().startsWith(api + '/') && generation) {
        const headers = { ...req.headers(), 'x-adventure-generation': generation }
        if (req.url() === api + '/start') {
          startRequests++
          if (loseStart) {
            // Сервер завершает запись, браузер не получает ответ.
            const response = await route.fetch({ headers, maxRedirects: 0 })
            dropped = response.ok()
            return route.abort('connectionreset')
          }
        }
        return route.continue({ headers })
      }
      const file = url.pathname === '/' ? '/index.html' : url.pathname
      if (!/^\/(index\.html|favicon\.ico|(assets|postcards)\/[\w-]+\.[\w]+)$/.test(file)) {
        return route.abort()
      }
      return route.fulfill({ path: resolve(dist, file.slice(1)) })
    })
    await page.addInitScript(() => {
      window.addEventListener('keydown', event => {
        if (event.ctrlKey && event.key === 'Enter' && document.querySelector('.route-ticket')) {
          window.startRequested = true
        }
      })
    })
    await page.goto(origin + '/?search')
    const button = name => page.getByRole('button', { name })
    const click = name => button(name).click()
    if (check) {
      await click('Заполнить демоанкету')
      await click('Найти направления')
      await page.getByText('Найдено 3 направления').waitFor()
      assert.doesNotMatch(await page.locator('body').innerText(), /Ярославль|Владимир|Тула/)
      await click(/Открыть конверт .*Тихие улицы/)
    }
    await page.getByText('Направление открыто').waitFor({ timeout: check ? 15000 : 0 })
    if (check) await page.keyboard.press('Control+Enter')
    await page.waitForFunction(() => window.startRequested, null, { timeout: check ? 5000 : 0 })
    await page.evaluate(async ({ api, generation }) => {
      async function readSession() {
        const response = await fetch(api, { cache: 'no-store', signal: AbortSignal.timeout(8000) })
        if (!response.ok) throw new Error('Не удалось проверить маршрут.')
        if (!generation || response.headers.get('X-Adventure-Generation') !== generation) {
          throw new Error('Сессия изменилась. Перейдите к резервному показу.')
        }
        return response.json()
      }

      const { revision, stage, route } = await readSession()
      if (stage !== 'revealed' || document.querySelector('.route-ticket h1')?.textContent !== route.destination) {
        throw new Error('Сессия изменилась. Проверьте маршрут перед стартом.')
      }
      function started(state) {
        const points = state?.route?.points
        return state?.stage === 'travelling' && state.revision > revision &&
          state.route?.destination === route.destination && Array.isArray(points) &&
          points.length === route.points.length &&
          points.every((point, i) => point.pointId === route.points[i].pointId)
      }

      try {
        const response = await fetch(api + '/start', {
          method: 'POST', headers: { 'Content-Type': 'application/json' },
          body: JSON.stringify({ revision }), signal: AbortSignal.timeout(8000),
        })
        if (response.ok && started(await response.json())) return
      } catch {
        // Даже при разрыве соединения сервер мог принять команду. Повторяем только чтение.
      }
      if (!started(await readSession())) throw new Error('Старт не подтвержден. Перейдите к резервному показу.')
    }, { api, generation })
    if (check) assert.equal(startRequests, 1)
    if (loseStart) assert.ok(dropped && reread, 'После потери ответа нужен GET до смены клиента.')
    dist = journey
    await page.reload()
    await button('Поехали').waitFor()
    if (check) await verifyJourney(page, click)
    else await page.waitForEvent('close', { timeout: 0 })
  } finally {
    await browser.close()
  }
}

async function verifyJourney(page, click) {
  const stops = page.getByRole('list', { name: 'Остановки маршрута' }).getByRole('button')
  await page.getByText('Ярославль', { exact: true }).first().waitFor()
  await click('Ускоренная скорость')
  await click('Поехали')
  await stops.first().click()
  await page.getByLabel('Мост', { exact: true }).check()
  await click('Проверить ответ')
  await page.getByText(/Пока неверно/).waitFor()
  await page.getByText('0 открыток из 5').waitFor()
  await page.getByLabel('Тоннель', { exact: true }).check()
  await click('Проверить ответ')
  await page.getByText(/Верно! Открытка/).waitFor()
  await click('К маршруту')
  await click(/Паспорт/)
  await page.getByText('Дорога в миниатюре').waitFor()
  await page.reload()
  await page.getByText('1 открытка из 5').waitFor()
  assert.equal(await stops.first().getAttribute('aria-current'), 'step')
  await click('Ускоренная скорость')
  await click('Продолжить')
  await stops.nth(1).click()
  await click('К маршруту')
  await page.getByText('Поезд прибыл').waitFor()
  await page.getByRole('button', { name: 'Завершить поездку' }).press('Enter')
  await page.getByText('Выполнено заданий 1 из 5').waitFor()
  await page.getByText('Собрано 1 из 5').waitFor()
  assert.equal(await page.getByRole('list', { name: 'Посещенные места' }).getByRole('listitem').count(), 5)
  console.log('Ярославль. Посещено 5 мест, выполнено 1 задание, получена 1 открытка.')
}

rehearse().catch(error => {
  console.error(error.message)
  process.exitCode = 1
})
