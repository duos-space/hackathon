import { expect } from '@playwright/test'
import { activate, api, button, catalog, cities, search, snapshot, test } from './adventure.js'

test('TC-01. Даты и нулевые значения не отправляются', async ({ page }) => {
  const requests = []
  page.on('request', req => { if (req.url().endsWith(api + '/search')) requests.push(req.method()) })
  await expect(page.locator('#dateFrom')).toHaveAttribute('max', catalog.demo.dateTo)
  await expect(page.locator('#dateTo')).toHaveAttribute('min', catalog.demo.dateFrom)
  await expect(page.locator('#maxTravelMinutes')).toHaveCount(0)
  await expect(page.locator('#durationDays')).not.toBeEditable()
  await page.locator('#dateTo').fill(catalog.demo.dateFrom)
  await expect(page.locator('#durationDays')).toHaveValue('1')
  await page.locator('#dateTo').fill(catalog.demo.dateTo)
  await expect(page.locator('#durationDays')).toHaveValue('3')
  const shiftDate = (date, days) => new Date(Date.parse(date) + days * 86_400_000).toISOString().slice(0, 10)
  for (const [field, value, invalid] of [
    ['dateTo', shiftDate(catalog.demo.dateFrom, -1), 'dateTo'], ['dateFrom', shiftDate(catalog.demo.dateTo, 1), 'dateTo'],
    ...['budgetRub', 'adults'].map(id => [id, '0', id]),
  ]) {
    await page.locator('#' + field).fill(value)
    await activate(button(page, 'Найти направления'))
    await expect(page.locator('#' + invalid)).toHaveAttribute('aria-invalid', 'true')
    await expect(page.locator('#' + invalid + '-error')).toBeVisible()
    await activate(button(page, 'Заполнить демоанкету'))
  }
  expect(requests).toEqual([])
  expect((await snapshot(page)).state).toMatchObject({ stage: 'form', revision: 0 })
})

for (const [field, value, prices] of [
  ['budgetRub', 5999, []], ['budgetRub', 6000, [6000]],
  ['budgetRub', 11999, [9000, 6000]], ['budgetRub', 12000, [9000, 6000, 12000]],
]) {
  test('TC-02. ' + field + ' = ' + value, async ({ page }) => {
    await page.locator('#' + field).fill(String(value))
    const state = await search(page, prices)
    expect(state.search).toEqual({ ...catalog.demo, maxTravelMinutes: Number.MAX_SAFE_INTEGER, [field]: value })
  })
}

test('TC-02. Без настроения доступны все подходящие направления', async ({ page }) => {
  await page.getByLabel('Без предпочтений').check()
  const state = await search(page)
  expect(state.search.mood).toBe('')
})

test('TC-02. Настроение и фильтры городов', async ({ page }) => {
  await page.getByLabel('Праздник').check()
  await search(page, [6000, 9000, 12000])
  await activate(button(page, 'Изменить условия'))
  for (const [title, city] of [['Исключить города', 'Ярославль'], ['Уже посещенные', 'Владимир']]) {
    const group = page.locator('details').filter({ hasText: title })
    await group.locator('summary').click()
    await group.getByLabel(city).check()
  }
  await search(page, [6000])
})

test('TC-03. Две вкладки сохраняют один выбор', async ({ page, context }) => {
  await search(page)
  const other = await context.newPage()
  await other.goto(page.url())
  const tabs = [page, other]
  const choices = tabs.map((tab, i) => button(tab, /^Открыть конверт/).nth(i))
  await expect(choices[1]).toBeEnabled()
  const replies = tabs.map(tab => tab.waitForResponse('**' + api + '/reveal', { timeout: 8000 }))
  const [responses] = await Promise.all([
    Promise.all(replies), Promise.all(choices.map(choice => choice.click())),
  ])
  expect(responses.map(r => r.status()).sort()).toEqual([200, 409])
  const winner = responses.findIndex(r => r.status() === 200)
  const state = (await snapshot(page)).state
  expect(state).toMatchObject({ stage: 'revealed', revision: 2, route: { destination: cities[winner] } })
  for (const tab of tabs) {
    await tab.reload()
    await expect(tab.getByRole('heading', { name: state.route.destination, exact: true })).toBeVisible()
  }
})

test('Подсмотреть город и вернуться к тем же конвертам после перезагрузки', async ({ page }) => {
  const state = await search(page)
  await button(page, 'Подсмотреть город в конверте 2').click()
  const peek = page.getByRole('dialog')
  await expect(peek.getByText(cities[1], { exact: true })).toBeVisible()
  await button(peek, 'Закрыть').click()
  expect((await snapshot(page)).state).toEqual(state)
  await expect(page.getByText(cities[1], { exact: true })).toHaveCount(0)
  await button(page, /^Открыть конверт 1/).click()
  await expect(page.getByRole('heading', { name: cities[0], exact: true })).toBeVisible()
  await page.reload()
  await expect(button(page, 'Назад к конвертам')).toBeEnabled()
  await expect(button(page, 'Вернуться к подбору')).toHaveCount(0)
  await button(page, 'Назад к конвертам').click()
  await expect(button(page, /^Открыть конверт/)).toHaveCount(3)
  expect((await snapshot(page)).state).toEqual({ ...state, revision: state.revision + 2 })
  await button(page, /^Открыть конверт 2/).click()
  await expect(page.getByRole('heading', { name: cities[1], exact: true })).toBeVisible()
})

test('Демоанкета показывает условия и поиск без ручной прокрутки', async ({ page }) => {
  const submit = button(page, 'Найти направления')
  for (const [width, height] of [[320, 568], [375, 667], [390, 844], [1280, 720]]) {
    await page.setViewportSize({ width, height })
    await activate(button(page, 'Заполнить демоанкету'))
    await expect(submit).toBeFocused()
    await expect(submit).toBeInViewport({ ratio: 1 })
    await expect(page.getByText('Анкета заполнена')).toBeInViewport({ ratio: 1 })
    expect(await page.evaluate(() => document.documentElement.scrollWidth)).toBeLessThanOrEqual(width)
  }
  expect((await snapshot(page)).state.stage).toBe('form')
})

test('В гостевом демо из раздела без сети можно вернуться к игре', async ({ page }) => {
  await page.getByRole('link', { name: 'Поездка без интернета' }).click()
  await expect(page.getByText(/Для доступа войдите/)).toBeVisible()
  await expect(page.getByText(/билет|оплаты|заказа/i)).toHaveCount(0)
  await page.getByRole('link', { name: 'Вернуться к игре' }).click()
  await expect(button(page, 'Заполнить демоанкету')).toBeVisible()
})
