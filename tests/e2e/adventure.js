import { readFileSync } from 'node:fs'
import { test as base, expect } from '@playwright/test'

const data = new URL('../../backend/internal/catalog/data/', import.meta.url)
const version = readFileSync(new URL('current.txt', data), 'utf8').trim()
export const catalog = JSON.parse(readFileSync(new URL(version + '.json', data), 'utf8'))
export const api = '/api/v1/adventure'
export const button = (scope, name) => scope.getByRole('button', { name, exact: typeof name === 'string' })
const routes = catalog.offers.map(offer => catalog.routes.find(route => route.id === offer.routeId))
export const cities = routes.map(route =>
  catalog.dictionaries.cities.find(city => city.id === route.destinationCityId).label)

export const test = base.extend({
  page: async ({ page, context }, use) => {
    const url = new URL(process.env.E2E_URL)
    await context.route('**/*', route =>
      new URL(route.request().url()).origin === url.origin ? route.continue() : route.abort())
    await context.routeWebSocket('**/*', socket => {
      const target = new URL(socket.url())
      if (target.host === url.host && target.pathname === '/api/v1/trip-events') socket.connectToServer()
      else socket.close()
    })
    await page.goto(new URL('?search', url).href)
    await expect(page.getByText('Цены и время в пути демонстрационные')).toBeVisible()
    await activate(button(page, 'Заполнить демоанкету'))
    await use(page)
  },
})

// Tab должен достигать самого элемента или одной из радиокнопок группы.
export async function tabTo(locator) {
  const page = locator.page()
  for (let i = 0; i < 40; i++) {
    await page.keyboard.press('Tab')
    if (await locator.evaluateAll(nodes => nodes.includes(document.activeElement))) return
  }
  throw Error('Элемент недоступен по Tab: ' + locator)
}

export async function activate(locator) {
  await expect(locator).toBeEnabled()
  if (test.info().project.use.hasTouch) return locator.tap()
  if (!await locator.evaluate(el => el === document.activeElement)) await tabTo(locator)
  await locator.page().keyboard.press('Enter')
}

export async function snapshot(page) {
  const response = await page.request.get(new URL(api, page.url()).href)
  expect(response.status()).toBe(200)
  return { state: await response.json(), generation: response.headers()['x-adventure-generation'] }
}

export async function command(page, action, fields, status) {
  const { state, generation } = await snapshot(page)
  const response = await page.request.post(new URL(api + '/' + action, page.url()).href, {
    headers: { 'X-Adventure-Generation': generation, Origin: new URL(page.url()).origin },
    data: { revision: state.revision, ...fields },
  })
  expect(response.status()).toBe(status)
  if (status !== 200) expect((await snapshot(page)).state).toEqual(state)
  return response.json()
}

export async function search(page, prices = [9000, 6000, 12000]) {
  const response = page.waitForResponse('**' + api + '/search', { timeout: 5000 })
  const [result] = await Promise.all([response, activate(button(page, 'Найти направления'))])
  expect(result.status()).toBe(200)
  const state = await result.json()
  expect(state.stage).toBe('offers')
  expect(state.offers.map(o => o.priceRub)).toEqual(prices)
  expect(new Set(state.offers.map(o => o.offerId)).size).toBe(prices.length)
  await expect(button(page, 'Изменить условия')).toBeVisible()
  await expect(button(page, /^Открыть конверт/)).toHaveCount(prices.length)
  if (prices.length < 3) await expect(page.getByText(/Попробуйте изменить даты/)).toBeVisible()
  if (prices.length) await expect(page.getByText(/Цены и время в пути демонстрационные/)).toBeVisible()

  // Справочник анкеты перечисляет все города. В выдаче связь с конкретным городом закрыта.
  const { dictionaries, search, ...publicData } = state
  expect(publicData).not.toHaveProperty('route')
  const visible = await page.locator('body').ariaSnapshot()
  const markup = await page.locator('main').innerHTML()
  const images = await page.locator('img').evaluateAll(nodes => nodes.map(img => img.currentSrc))
  const surfaces = [JSON.stringify(publicData), visible, markup, ...images.map(decodeURI), decodeURI(page.url())].join(' ')
  for (const name of [...cities, ...catalog.routes.flatMap(r => [r.id, r.destinationCityId])]) {
    expect(surfaces.toLowerCase()).not.toContain(name.toLowerCase())
  }
  return state
}

export async function reveal(page, index, mode) {
  const state = await search(page)
  expect(state.search).toEqual({ ...catalog.demo, maxTravelMinutes: Number.MAX_SAFE_INTEGER })
  const offer = catalog.offers[index]
  const route = routes[index]
  const destination = cities[index]
  const { atmosphere, hints, travelMinutes } = offer
  expect(state.offers[index]).toMatchObject({ atmosphere, hints, travelMinutes })
  const envelope = page.getByRole('article').nth(index)
  for (const hint of hints) await expect(envelope.getByText(hint, { exact: true })).toBeVisible()
  const duration = [Math.floor(travelMinutes / 60) + ' ч', travelMinutes % 60 && travelMinutes % 60 + ' мин']
  await expect(envelope.locator('dd')).toHaveText([
    duration.filter(Boolean).join(' '), state.offers[index].priceRub.toLocaleString('ru-RU') + ' ₽',
  ])
  const choice = button(page, 'Открыть конверт ' + (index + 1) + ', ' + atmosphere)
  if (mode === 'reduced') await page.emulateMedia({ reducedMotion: 'reduce' })
  // Удерживаем первый прозрачный кадр, чтобы проверить ввод даже на медленном CI.
  const pause = mode === 'early' && await page.addStyleTag({
    content: '.route-preview[data-envelope] .route-ticket { animation-play-state: paused !important }',
  })
  await activate(choice)
  const heading = page.getByRole('heading', { name: destination, exact: true })
  await expect(heading).toBeAttached()
  if (mode === 'restore') await page.reload()
  const ticket = page.locator('.route-ticket')
  if (pause) {
    const start = button(page, 'Перейти к тестовой оплате')
    await expect(ticket).toHaveCSS('opacity', '0')
    if (test.info().project.use.hasTouch) {
      // Обычный tap ждал бы разблокировки кнопки.
      await start.tap({ force: true })
    } else {
      await expect(heading).toBeFocused()
      await page.keyboard.press('Tab')
      await expect(page.getByRole('region', { name: 'Начало поездки' })).toBeFocused()
      await page.keyboard.press('Enter')
      await page.keyboard.press('Escape')
    }
    await expect(start).toBeDisabled()
    expect((await snapshot(page)).state.stage).toBe('revealed')
    await pause.evaluate(el => el.remove())
  } else {
    await expect(ticket).toHaveCSS('animation-name', 'none')
  }
  await expect(ticket).toHaveCSS('opacity', '1')
  await expect(heading).toBeVisible()
  await expect(page.getByRole('list', { name: 'Остановки по порядку' }).getByRole('listitem'))
    .toHaveText(route.points.map(point => point.name))
  const saved = (await snapshot(page)).state
  expect(saved).toMatchObject({ stage: 'revealed', position: 0, passport: [], route: { destination } })
  expect(saved.route.points).toEqual(route.points.map(({ pointId, name, x, y }) => ({ pointId, name, x, y })))
  return { destination, points: route.points }
}
