// Скопируйте файл в tests/e2e сборки #84 по инструкции в README.
const assert = require('node:assert/strict')
const { chromium } = require('@playwright/test')

const mode = process.argv[2]
const loseStart = mode === '--check-lost-start'
const places = ['Сергиев Посад', 'Александров', 'Ростов Великий', 'Семибратово', 'Ярославль']

async function openGame(browser) {
  const origin = new URL(process.env.E2E_URL)
  const page = await browser.newPage({
    viewport: mode ? { width: 1280, height: 840 } : null,
    serviceWorkers: 'block',
  })
  await page.route('**/*', route =>
    new URL(route.request().url()).origin === origin.origin ? route.continue() : route.abort())
  await page.routeWebSocket('**/*', socket => socket.close())
  await page.goto(new URL('?search', origin).href)
  await page.getByRole('button', { name: 'Заполнить демоанкету' }).waitFor()
  return page
}

async function check(page) {
  const button = name => page.getByRole('button', { name, exact: typeof name === 'string' })
  const click = name => button(name).click()
  const see = text => page.getByText(text, { exact: typeof text === 'string' }).first().waitFor()
  const stops = page.getByRole('list', { name: 'Остановки маршрута' }).getByRole('button')
  await click('Заполнить демоанкету')
  await click('Найти направления')
  await see('Найдено 3 направления')
  assert.doesNotMatch(await page.locator('body').innerText(), /Ярославль|Владимир|Тула/)
  await click(/Открыть конверт .*Тихие улицы/)
  await see('Направление открыто')
  await see('Ярославль')
  const itinerary = page.getByRole('list', { name: 'Остановки по порядку' })
  assert.deepEqual(await itinerary.getByRole('listitem').allTextContents(), places)

  let starts = 0
  let dropped = false
  let reread = false
  page.on('request', request => {
    if (request.url().endsWith('/adventure/start')) starts++
    if (dropped && request.method() === 'GET' && request.url().endsWith('/adventure')) reread = true
  })
  if (loseStart) {
    await page.route('**/api/v1/adventure/start', async route => {
      dropped = (await route.fetch()).ok()
      await route.abort('connectionreset')
    }, { times: 1 })
  }
  await click('Начать путешествие')
  if (loseStart) await click('Обновить данные')
  await button('Поехали').waitFor()
  assert.equal(starts, 1)
  if (loseStart) assert.ok(dropped && reread, 'После потери ответа нужно повторное чтение поездки.')
  await see('Ярославль')
  await click('Ускоренная скорость')
  await click('Поехали')
  await stops.first().click()
  await page.getByLabel('Мост', { exact: true }).check()
  await click('Проверить ответ')
  await see(/Пока неверно/)
  await see('0 открыток из 5')
  await page.getByLabel('Тоннель', { exact: true }).check()
  await click('Проверить ответ')
  await see(/Верно! Открытка/)
  await click('К маршруту')
  await click(/Паспорт/)
  await see('Дорога в миниатюре')
  await page.reload()
  await see('1 открытка из 5')
  assert.equal(await stops.first().getAttribute('aria-current'), 'step')
  await click('Ускоренная скорость')
  await click('Продолжить')
  await stops.nth(1).click()
  await click('К маршруту')
  await see('Поезд прибыл')
  await button('Завершить поездку').press('Enter')
  for (let i = 0; i < 2; i++) {
    if (i) await page.reload()
    await see('Выполнено заданий 1 из 5')
    await see('Собрано 1 из 5')
    await see('Дорога в миниатюре')
    const visited = page.getByRole('list', { name: 'Посещенные места' })
    assert.deepEqual(await visited.getByRole('listitem').allTextContents(), places)
  }
  console.log('Ярославль. Посещено 5 мест, выполнено 1 задание, получена 1 открытка.')
}

async function rehearse() {
  if (mode && mode !== '--check' && !loseStart) throw new Error('Режимы проверки: --check или --check-lost-start.')
  const { default: setup } = await import('./setup.js')
  const cleanup = await setup()
  let browser
  try {
    browser = await chromium.launch({ channel: 'chrome', headless: Boolean(mode) })
    const page = await openGame(browser)
    if (mode) return await check(page)
    // Две независимые сессии на одном локальном сервере.
    const reserve = await openGame(browser)
    await page.bringToFront()
    await Promise.all([page, reserve].map(tab => tab.waitForEvent('close', { timeout: 0 })))
  } finally {
    try {
      await browser?.close()
    } finally {
      await cleanup()
    }
  }
}

rehearse().catch(error => {
  console.error(error.message)
  process.exitCode = 1
})
