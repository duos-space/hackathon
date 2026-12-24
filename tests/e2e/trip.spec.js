import { expect } from '@playwright/test'
import { activate, api, button, cities, command, reveal, snapshot, tabTo, test } from './adventure.js'

async function selectAnswer(dialog, { type, options, answer }) {
  if (type === 'order') {
    const order = options.map(o => o.id)
    for (const [index, id] of answer.entries()) {
      const up = button(dialog, options.find(o => o.id === id).text + ', переместить вверх')
      while (order.indexOf(id) > index) {
        await activate(up)
        const from = order.indexOf(id)
        order.splice(from, 1)
        order.splice(from - 1, 0, id)
      }
    }
    return
  }
  const touch = test.info().project.use.hasTouch
  const keyboard = dialog.page().keyboard
  if (!touch && type === 'single') {
    const target = dialog.getByLabel(options.find(o => answer.includes(o.id)).text, { exact: true })
    await tabTo(dialog.getByRole('radio'))
    for (let i = 1; i < options.length && !await target.evaluate(el => el === document.activeElement); i++) {
      await keyboard.press('ArrowDown')
    }
    await expect(target).toBeFocused()
    if (!await target.isChecked()) await keyboard.press('Space')
    await expect(target).toBeChecked()
    return
  }
  for (const option of options) {
    if (type === 'single' && !answer.includes(option.id)) continue
    const input = dialog.getByLabel(option.text, { exact: true })
    if (!touch) await tabTo(input)
    if (answer.includes(option.id) !== await input.isChecked()) {
      if (touch) await input.tap()
      else await keyboard.press('Space')
    }
    await expect(input).toBeChecked({ checked: answer.includes(option.id) })
  }
}

async function solve(page, point, index) {
  const dialog = page.getByRole('dialog')
  const submit = button(dialog, 'Проверить ответ')
  const { task, pointId } = point
  if (index === 0) {
    await command(page, 'answer', { pointId, answerIds: ['unknown'] }, 422)
    const wrong = task.options.find(o => !task.answer.includes(o.id))
    await selectAnswer(dialog, { ...task, answer: [wrong.id] })
    await activate(submit)
    await expect(dialog.getByText(/Пока неверно/)).toBeVisible()
    expect((await snapshot(page)).state.passport).toEqual([])
  }
  await selectAnswer(dialog, task)
  let sent = 0
  const countAnswer = req => { if (req.url().endsWith(api + '/answer')) sent++ }
  page.on('request', countAnswer)
  if (index === 1) {
    // Оборвать только доставку ответа, после реальной записи на сервере.
    await page.route('**' + api + '/answer', async route => {
      const response = await route.fetch()
      expect(response.status()).toBe(200)
      await route.abort('connectionreset')
    }, { times: 1 })
    await activate(submit)
    await activate(button(dialog, 'Обновить данные'))
  } else if (index === 2) {
    await submit.dblclick()
  } else {
    await activate(submit)
  }
  await expect(dialog.getByText('Верно! Открытка в паспорте')).toBeVisible()
  await expect(dialog.getByText(point.postcard.title, { exact: true })).toBeVisible()
  page.off('request', countAnswer)
  expect(sent).toBe(1)
  const { state } = await snapshot(page)
  expect(state.route.points[index].task).toMatchObject({ attempts: index === 0 ? 2 : 1, result: 'correct' })
  if (index === 2) await command(page, 'answer', { pointId, answerIds: task.answer }, 409)
}

async function collection(scope, cards) {
  await expect(scope.getByText('Собрано ' + cards.length + ' из 5')).toBeVisible()
  const list = scope.getByRole('list', { name: 'Собранные открытки' })
  await expect(list.getByRole('listitem')).toHaveCount(cards.length)
  for (const [i, card] of cards.entries()) {
    const li = list.getByRole('listitem').nth(i)
    await expect(li).toContainText(card.title)
    await expect(li.locator('img')).toHaveAttribute('src', card.imagePath)
    await expect.poll(() => li.locator('img').evaluate(img => img.naturalWidth)).toBeGreaterThan(0)
  }
}

async function checkPosition(page, points, position) {
  const map = page.getByRole('group', { name: 'Карта маршрута' })
  await expect(map.getByText('Симуляция')).toBeVisible()
  await expect(map.getByRole('img')).toHaveAccessibleName(position
    ? 'Поезд на остановке «' + points[position - 1].name + '»' : 'Поезд в начале пути')
  const stops = page.getByRole('list', { name: 'Остановки маршрута' }).getByRole('button')
  await expect(stops).toHaveCount(5)
  for (const [i, point] of points.entries()) {
    const status = i >= position ? 'закрыта' : i + 1 === position ? 'текущая' : 'пройдена'
    const pin = button(map, 'На карте, ' + point.name + ', ' + status)
    await expect(pin).toBeVisible()
    await expect(stops.nth(i)).toContainText(point.name)
    if (i >= position) {
      await expect(stops.nth(i)).toBeDisabled()
      await expect(pin).toBeDisabled()
    } else {
      await expect(stops.nth(i)).toBeEnabled()
    }
  }
  const { state } = await snapshot(page)
  expect(state).toMatchObject({ position, stage: 'travelling' })
  for (const point of state.route.points.slice(position)) {
    expect(point).not.toHaveProperty('story')
    expect(point).not.toHaveProperty('task')
  }
  return stops
}

async function travel(page, index, skipped) {
  const mode = skipped.length || index === 2 ? 'restore' : index === 0 ? 'early' : 'reduced'
  const starts = []
  let advances = 0
  page.on('request', request => {
    if (request.url().endsWith(api + '/start')) starts.push(request.method())
    if (request.method() === 'POST' && request.url().endsWith(api + '/advance')) advances++
  })
  const { points, destination } = await reveal(page, index, mode)
  expect(starts).toEqual([])
  expect(new Set(points.map(p => p.task.type))).toEqual(new Set(['single', 'multiple', 'order']))
  const payment = button(page, 'Перейти к тестовой оплате')
  await activate(payment)
  const modal = page.getByRole('dialog', { name: 'Тестовая оплата' })
  await expect(modal).toContainText(destination)
  await expect(modal).toContainText([9000, 6000, 12000][index].toLocaleString('ru-RU') + ',00 ₽')
  await activate(button(modal, 'Отмена'))
  expect(starts).toEqual([])
  await activate(payment)
  const start = button(modal, 'Оплатить и начать игру')
  await expect(page.getByText(/после оформления и начала посадки/)).toHaveCount(0)
  await expect(start, 'После раскрытия нужен доступный переход к поездке').toBeVisible()
  const [response] = await Promise.all([
    page.waitForResponse('**' + api + '/start', { timeout: 8000 }),
    activate(start),
  ])
  expect(response.request().method()).toBe('POST')
  expect(response.status()).toBe(200)
  const state = await response.json()
  expect(state).toMatchObject({ stage: 'travelling', position: 0, route: { destination } })
  expect(state.route.points.map(p => p.pointId)).toEqual(points.map(p => p.pointId))
  await expect(page.getByRole('heading', { name: 'Поездка идет' })).toBeVisible()
  await expect(page.getByRole('heading', { name: 'Поездка идет' })).toBeInViewport({ ratio: 1 })
  expect(starts).toEqual(['POST'])
  // Останавливаем время до запуска поезда. Проверки карты и API могут идти дольше шага.
  const now = Date.now()
  await page.clock.install({ time: now })
  await page.clock.pauseAt(now + 60_000)
  await checkPosition(page, points, 0)
  await command(page, 'answer', { pointId: points[0].pointId, answerIds: points[0].task.answer }, 409)
  const cards = []
  const dialog = page.getByRole('dialog')
  const back = button(dialog, 'К маршруту')
  for (const [i, point] of points.entries()) {
    await test.step(point.name, async () => {
      await activate(button(page, 'Ускоренная скорость'))
      await expect(page.getByText('Шаг каждые 5 секунд')).toBeVisible()
      await activate(button(page, i ? 'Продолжить' : 'Поехали'))
      await expect(button(page, 'Пауза')).toBeVisible()
      expect(advances).toBe(i)
      await page.clock.fastForward(5100)
      const stepTime = await page.evaluate(() => Date.now())
      const stops = await checkPosition(page, points, i + 1)
      expect(await page.evaluate(() => Date.now()), 'При сверке карты часы должны стоять').toBe(stepTime)
      expect(advances).toBe(i + 1)
      if (i < 4) await activate(button(page, 'Пауза'))
      if (i === 2) {
        await page.reload()
        await expect(button(page, 'Продолжить')).toBeEnabled()
        // Даже за полный интервал обычной скорости поезд сам не стартует.
        await page.clock.fastForward(16_000)
        await checkPosition(page, points, 3)
        expect(advances).toBe(3)
        await activate(stops.first())
        await expect(dialog.getByText(points[0].story)).toBeVisible()
        await activate(back)
      }
      const readStory = button(page, 'Открыть историю · ' + point.name)
      if (i === 0) await expect(readStory).toBeInViewport({ ratio: 1 })
      await activate(i === 0 ? readStory : stops.nth(i))
      await expect(dialog.getByText(point.story)).toBeVisible()
      await expect(dialog.getByText(point.task.question)).toHaveCount(0)
      await activate(button(dialog, 'К заданию'))
      await expect(dialog.getByText(point.story)).toHaveCount(0)
      await expect(dialog.getByText(point.task.question)).toBeVisible()
      if (!skipped.includes(i)) {
        await solve(page, point, i)
        cards.push({ pointId: point.pointId, ...point.postcard })
      }
      await activate(back)
      await expect(stops.nth(i)).toContainText(skipped.includes(i) ? 'Открыть историю и задание' : 'Открытка получена')
      expect((await snapshot(page)).state.passport).toEqual(cards)
      await activate(button(page, /^Паспорт/))
      await collection(dialog, cards)
      await activate(back)
    })
  }
  // Дать истечь защите от второго нажатия «Дальше» на последней остановке.
  await page.clock.fastForward(500)
  await activate(button(page, 'Завершить поездку'))
  expect(advances).toBe(points.length)
  for (const reload of [false, true]) {
    if (reload) await page.reload()
    await expect(page.getByRole('heading', { name: 'Поездка завершена' })).toBeVisible()
    await expect(page.getByRole('heading', { name: destination, exact: true })).toBeVisible()
    await expect(page.getByText('Выполнено заданий ' + cards.length + ' из 5')).toBeVisible()
    await expect(page.getByRole('list', { name: 'Посещенные места' }).getByRole('listitem'))
      .toHaveText(points.map(p => p.name))
    await collection(page, cards)
    const { state } = await snapshot(page)
    expect(state).toMatchObject({ stage: 'finished', position: 5, route: { destination } })
    expect(state.summary).toEqual({ completedCount: cards.length, visitedPointIds: points.map(p => p.pointId) })
    expect(state.passport).toEqual(cards)
  }
}

for (const [i, city] of cities.entries()) {
  test('TC-03 - TC-07. ' + city + ', все задания', async ({ page }) => travel(page, i, []))
}
test('TC-07. Пропущена четвертая точка', async ({ page }) => travel(page, 0, [3]))
test('TC-07. Без наград', async ({ page }) => travel(page, 1, [0, 1, 2, 3, 4]))

test('Аккаунт. Пустой список и открытка после повторного входа', async ({ page }) => {
  const login = 'demo-' + crypto.randomUUID()
  const password = crypto.randomUUID()
  const dialog = page.getByRole('dialog')
  async function signIn(register) {
    await button(page, 'Аккаунт').click()
    if (register) await button(dialog, 'Зарегистрироваться').click()
    await dialog.getByLabel('Логин').fill(login)
    await dialog.getByLabel('Пароль').fill(password)
    await button(dialog, register ? 'Зарегистрироваться' : 'Войти').click()
    await expect(button(dialog, 'Мои поездки')).toBeEnabled()
  }

  await expect(page).toHaveTitle('Туту Приключение')
  await expect(page.getByRole('banner').getByRole('button', { name: /смену фона/ })).toHaveCount(0)
  await button(page, 'Об игре').click()
  await button(dialog, 'Остановить смену фона').click()
  await expect(button(dialog, 'Возобновить смену фона')).toBeVisible()
  await button(dialog, 'Закрыть').click()
  await signIn(true)
  await button(dialog, 'Мои поездки').click()
  await expect(dialog.getByText('Текущих и предстоящих поездок пока нет.')).toBeVisible()
  await button(dialog, 'Прошедшие').click()
  await expect(dialog.getByText('Прошедших поездок пока нет.')).toBeVisible()
  await button(dialog, 'Открытки').click()
  await expect(dialog.getByText('В прошедших поездках пока нет открыток.')).toBeVisible()
  await button(dialog, 'Закрыть аккаунт').click()

  const { points, destination } = await reveal(page, 0, 'restore')
  await button(page, 'Перейти к тестовой оплате').click()
  await expect(dialog).toContainText(destination)
  await button(dialog, 'Оплатить и начать игру').click()
  await expect(page.getByRole('heading', { name: 'Поездка идет' })).toBeVisible()
  await button(page, 'Дальше').click()
  const stops = page.getByRole('list', { name: 'Остановки маршрута' }).getByRole('button')
  await stops.first().click()
  await expect(dialog.getByText(points[0].story)).toBeVisible()
  await button(dialog, 'К заданию').click()
  await selectAnswer(dialog, points[0].task)
  await button(dialog, 'Проверить ответ').click()
  await expect(dialog.getByText('Верно! Открытка в паспорте')).toBeVisible()
  await button(dialog, 'К маршруту').click()

  await page.getByRole('link', { name: /на главную/ }).click()
  await expect(page).toHaveURL(process.env.E2E_URL)
  await expect(page.getByRole('heading', { name: 'Поездка с сюрпризом', exact: true })).toBeVisible()
  await expect(page.getByRole('link', { name: 'Начать приключение' })).toHaveAttribute('href', '?search')
  await button(page, 'Аккаунт').click()
  await button(dialog, 'Выйти').click()
  await expect(dialog).toHaveCount(0)
  await signIn(false)
  await button(dialog, 'Открытки').click()
  const current = dialog.getByRole('region', { name: 'Текущие поездки' })
  await expect(current.getByText(destination)).toBeVisible()
  await expect(current.getByRole('listitem')).toHaveCount(1)
  await expect(current.getByText(points[0].postcard.title)).toBeVisible()
  await expect(current.locator('img')).toHaveJSProperty('complete', true)
  await current.getByRole('button', { name: /Открыть поездку/ }).click()
  await expect(dialog.getByText('Собрано 1 из 5')).toBeVisible()
})
