import { expect } from '@playwright/test'
import { activate, api, button, catalog, cities, search, snapshot, test } from './adventure.js'

test('TC-01. Даты и нулевые значения не отправляются', async ({ page }) => {
  const requests = []
  page.on('request', req => { if (req.url().endsWith(api + '/search')) requests.push(req.method()) })
  const start = Date.parse(catalog.demo.dateFrom)
  const day = offset => new Date(start + offset * 86_400_000).toISOString().slice(0, 10)
  for (const [field, value, invalid] of [
    ['dateTo', day(-1), 'dateTo'], ['dateTo', day(catalog.demo.durationDays - 2), 'durationDays'],
    ...['durationDays', 'budgetRub', 'maxTravelMinutes', 'adults'].map(id => [id, '0', id]),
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
  ['budgetRub', 11999, [9000, 6000]], ['maxTravelMinutes', 239, [9000, 6000]],
  ['maxTravelMinutes', 240, [9000, 6000, 12000]],
]) {
  test('TC-02. ' + field + ' = ' + value, async ({ page }) => {
    await page.locator('#' + field).fill(String(value))
    const state = await search(page, prices)
    expect(state.search).toEqual({ ...catalog.demo, [field]: value })
  })
}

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
