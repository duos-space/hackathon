import { act, fireEvent, screen, waitFor, within } from '@testing-library/react'
import userEvent from '@testing-library/user-event'
import { afterEach, expect, it, vi } from 'vitest'
import { generation, newSessionResponse } from '@/test/adventure'
import { openTrip, tripResponse } from '@/test/trip'
import travelling from '../../../../docs/api/fixtures/travelling.json'
import finished from '../../../../docs/api/fixtures/finished.json'

const endpoint = '/api/v1/adventure'
const button = (name: string | RegExp) => screen.getByRole('button', { name })
const submit = () => button('Проверить ответ')

function initial() {
  const page = structuredClone(travelling)
  page.passport = []
  Object.assign(page.route.points[0]!.task!, { attempts: 0, result: 'unanswered' })
  return page
}

function answered(page: typeof travelling, index: number, result: 'correct' | 'incorrect') {
  const next = structuredClone(page)
  const point = next.route.points[index]!
  next.revision++
  point.task!.attempts++
  point.task!.result = result
  if (result === 'correct') {
    next.passport.push({ pointId: point.pointId, title: point.name, imagePath: '/postcards/p.svg' })
  }
  return next
}

async function open(page: object, name: string) {
  const request = await openTrip(page)
  fireEvent.click(button(new RegExp('На карте, ' + name)))
  fireEvent.click(button('К заданию'))
  return request
}

afterEach(() => window.history.replaceState(null, '', '/'))

it('отделяет историю от задания и сохраняет ответ, пока пассажир перечитывает историю', async () => {
  const user = userEvent.setup()
  const page = initial()
  const point = page.route.points[0]!
  point.name = 'Сергиев Посад'
  const request = await openTrip(page)
  const pin = button(/На карте, Сергиев Посад/)
  await user.click(pin)
  expect(screen.getByRole('dialog', { name: point.name })).toHaveAccessibleDescription(point.story!)
  expect(screen.getByText('За окном')).toBeVisible()
  expect(screen.queryByText(point.task!.question)).toBeNull()
  expect(screen.queryByRole('radio')).toBeNull()
  await user.click(button('К заданию'))
  expect(screen.getByRole('heading', { name: 'Задание · Сергиев Посад' })).toHaveFocus()
  expect(screen.getByRole('dialog')).toHaveAccessibleDescription(point.task!.question)
  expect(screen.queryByText(point.story!)).toBeNull()
  await user.click(screen.getByRole('radio', { name: 'Синий' }))
  await user.click(button('К истории'))
  expect(screen.getByText(point.story!)).toBeVisible()
  expect(screen.queryByRole('radio')).toBeNull()
  await user.tab()
  expect(button('К заданию')).toHaveFocus()
  await user.keyboard('{Enter}')
  expect(screen.getByRole('radio', { name: 'Синий' })).toBeChecked()
  await user.keyboard('{Escape}')
  expect(pin).toHaveFocus()
  await user.click(pin)
  expect(screen.getByText(point.story!)).toBeVisible()
  await user.click(button('К маршруту'))
  expect(request).toHaveBeenCalledTimes(1)
})

it('отправляет single один раз, позволяет исправить неверный ответ и показывает одну открытку', async () => {
  const user = userEvent.setup()
  const page = initial()
  const request = await open(page, 'Утренний перрон')
  const wrong = answered(page, 0, 'incorrect')
  const pending = Promise.withResolvers<Response>()
  request.mockReturnValueOnce(pending.promise).mockResolvedValueOnce(Response.json(answered(wrong, 0, 'correct')))
  expect(submit()).toBeDisabled()
  await user.click(screen.getByRole('radio', { name: 'Зеленый' }))
  const check = submit()
  fireEvent.click(check)
  fireEvent.click(check)
  expect(check).toBeDisabled()
  await waitFor(() => expect(request).toHaveBeenCalledTimes(2))
  expect(request).toHaveBeenLastCalledWith(endpoint + '/answer', expect.objectContaining({
    headers: expect.objectContaining({ 'X-Adventure-Generation': generation }),
    method: 'POST', body: JSON.stringify({ pointId: 'p1', answerIds: ['a'], revision: 9 }),
  }))
  await act(async () => pending.resolve(Response.json(wrong)))
  expect(screen.getByText(/Пока неверно/)).toBeVisible()
  expect(screen.getByText('Попыток: 1')).toBeVisible()
  expect(screen.getByRole('radio', { name: 'Зеленый' })).toHaveFocus()
  await user.keyboard('{ArrowDown}')
  expect(screen.getByRole('radio', { name: 'Синий' })).toBeChecked()
  await user.click(submit())
  expect(JSON.parse(String(request.mock.calls[2]![1]!.body))).toEqual({ pointId: 'p1', answerIds: ['b'], revision: 10 })
  expect(screen.getByText('Попыток: 2')).toBeVisible()
  const reward = within(screen.getByRole('dialog')).getByRole('status')
  expect(reward).toHaveTextContent('Открытка в паспорте')
  expect(reward.querySelector('img')).toHaveAttribute('src', '/postcards/p.svg')
  fireEvent.error(reward.querySelector('img')!)
  expect(reward.querySelector('img')).toBeNull()
  expect(reward).toHaveTextContent('Утренний перрон')
  expect(screen.queryByRole('radio')).toBeNull()
  await user.keyboard('{Escape}')
  expect(screen.getByText('1 открытка')).toBeVisible()
  expect(button(/Утренний перрон.*Открытка получена/)).toBeEnabled()
  await user.click(button(/На карте, Утренний перрон/))
  await user.click(button('К заданию'))
  expect(screen.getByText(/Открытка в паспорте/)).toBeVisible()
  expect(screen.queryByRole('button', { name: 'Проверить ответ' })).toBeNull()
  expect(request).toHaveBeenCalledTimes(3)
})

it('сохраняет выбор multiple при 422 и отправляет только отмеченные варианты', async () => {
  const user = userEvent.setup()
  const request = await open(travelling, 'Зимний лес')
  request.mockResolvedValueOnce(Response.json({ fields: { answerIds: 'Проверьте варианты.' } }, { status: 422 }))
    .mockResolvedValueOnce(Response.json(answered(travelling, 1, 'correct')))
  const rabbit = screen.getByRole('checkbox', { name: 'Зайца' })
  rabbit.focus()
  await user.keyboard(' ')
  await user.click(submit())
  expect(screen.getByRole('alert')).toHaveTextContent('Проверьте варианты.')
  expect(screen.queryByText(/Пока неверно/)).toBeNull()
  expect(rabbit).toBeChecked()
  expect(screen.getByText('Попыток: 1')).toBeVisible()
  await user.click(screen.getByRole('checkbox', { name: 'Лисицу' }))
  await user.click(submit())
  expect(JSON.parse(String(request.mock.calls[2]![1]!.body))).toEqual({ pointId: 'p2', answerIds: ['a', 'c'], revision: 9 })
  expect(screen.getByText(/Открытка в паспорте/)).toBeVisible()
  await user.click(button('К маршруту'))
  expect(screen.getByText('2 открытки')).toBeVisible()
  expect(screen.getByText('3 из 5')).toBeVisible()
})

it('перемещает вариант order с клавиатуры и передает полную перестановку', async () => {
  const user = userEvent.setup()
  const request = await open(travelling, 'Снежный мост')
  request.mockResolvedValueOnce(Response.json(answered(travelling, 2, 'incorrect')))
  const down = button('Тишина, переместить вниз')
  down.focus()
  await user.keyboard('{Enter}{Enter}')
  expect(down).toHaveFocus()
  expect(down).toHaveAttribute('aria-disabled', 'true')
  expect(within(screen.getByRole('dialog')).getAllByRole('listitem')[2]).toHaveTextContent('Тишина')
  await user.dblClick(submit())
  expect(request).toHaveBeenCalledTimes(2)
  expect(JSON.parse(String(request.mock.calls[1]![1]!.body))).toEqual({ pointId: 'p3', answerIds: ['b', 'c', 'a'], revision: 9 })
  expect(screen.getByText(/Пока неверно/)).toBeVisible()
  await user.click(button('Тишина, переместить вверх'))
  expect(within(screen.getByRole('dialog')).getAllByRole('listitem')[1]).toHaveTextContent('Тишина')
})

it('разрешает ответ по прибытии и не переносит выбор между остановками', async () => {
  const { route, passport, revision } = finished
  const request = await open({ ...travelling, route, passport, revision, position: 5 }, 'Зимний лес')
  fireEvent.click(screen.getByRole('checkbox', { name: 'Зайца' }))
  fireEvent.click(button('К маршруту'))
  fireEvent.click(button('Последняя история'))
  fireEvent.click(button('К заданию'))
  expect(submit()).toBeDisabled()
  fireEvent.click(screen.getByRole('checkbox', { name: 'Печенье' }))
  request.mockResolvedValueOnce(new Response(null, { status: 409 }))
  await act(async () => { fireEvent.click(submit()) })
  expect(JSON.parse(String(request.mock.calls[1]![1]!.body))).toEqual({ pointId: 'p5', answerIds: ['a'], revision })
  expect(within(screen.getByRole('dialog')).getByRole('alert')).toHaveTextContent('Условия поездки изменились')
})

it.each([true, false])('при потере ответа читает состояние без повтора POST, запись сохранена = %s', async saved => {
  const user = userEvent.setup()
  const request = await open(travelling, 'Снежный мост')
  request.mockRejectedValueOnce(new TypeError('offline'))
    .mockResolvedValueOnce(tripResponse(saved ? answered(travelling, 2, 'correct') : travelling))
  await user.click(submit())
  const dialog = within(screen.getByRole('dialog'))
  expect(dialog.getByRole('alert')).toHaveTextContent('Не удалось подтвердить')
  expect(dialog.queryByText(/Открытка в паспорте/)).toBeNull()
  expect(submit()).toBeDisabled()
  await user.click(dialog.getByRole('button', { name: 'Обновить данные' }))
  expect(request.mock.calls.map(([url]) => url)).toEqual([endpoint, endpoint + '/answer', endpoint])
  if (saved) expect(dialog.getByText(/Открытка в паспорте/)).toBeVisible()
  else expect(submit()).toBeEnabled()
})

it('сбрасывает прежний порядок, если GET после конфликта вернул другие варианты', async () => {
  const request = await open(travelling, 'Снежный мост')
  const restored = answered(travelling, 1, 'incorrect')
  restored.route.points[2]!.task!.options[0] = { id: 'd', text: 'Звонок' }
  request.mockResolvedValueOnce(new Response(null, { status: 409 }))
    .mockResolvedValueOnce(tripResponse(restored))
  fireEvent.click(button('Тишина, переместить вниз'))
  await act(async () => { fireEvent.click(submit()) })
  await act(async () => { fireEvent.click(button('Обновить данные')) })
  expect(within(screen.getByRole('dialog')).getAllByRole('listitem')[0]).toHaveTextContent('Звонок')
  expect(submit()).toBeEnabled()
})

it.each(['чужая точка', 'лишняя попытка', 'смена маршрута', 'потеря награды', 'подмена открытки', 'другой вопрос'])('отклоняет ложный успех - %s', async change => {
  const request = await open(travelling, 'Снежный мост')
  const next = answered(travelling, change === 'чужая точка' ? 1 : 2, 'correct')
  if (change === 'лишняя попытка') next.route.points[2]!.task!.attempts++
  if (change === 'подмена открытки') next.passport[0]!.imagePath = '/postcards/other.svg'
  if (change === 'другой вопрос') next.route.points[2]!.task!.question = 'Что за окном?'
  if (change === 'смена маршрута') next.route.points[0]!.pointId = next.passport[0]!.pointId = 'other'
  if (change === 'потеря награды') {
    next.passport.shift()
    next.route.points[0]!.task!.result = 'incorrect'
  }
  request.mockResolvedValueOnce(Response.json(next))
  await act(async () => { fireEvent.click(submit()) })
  expect(button('Обновить данные')).toBeVisible()
  expect(screen.queryByText(/Открытка в паспорте/)).toBeNull()
  expect(screen.getByText('Попыток: 0')).toBeVisible()
})

it('не расходует вторую попытку при двух быстрых активациях без счетчика кликов', async () => {
  const request = await open(travelling, 'Снежный мост')
  const wrong = answered(travelling, 2, 'incorrect')
  request.mockResolvedValueOnce(Response.json(wrong))
    .mockResolvedValueOnce(Response.json(answered(wrong, 2, 'correct')))
  const time = vi.spyOn(performance, 'now').mockReturnValue(1000)
  try {
    await act(async () => { fireEvent.click(submit(), { detail: 0 }) })
    time.mockReturnValue(1050)
    await act(async () => { fireEvent.click(submit(), { detail: 0 }) })
    expect(request).toHaveBeenCalledTimes(2)
    fireEvent.click(button('Тишина, переместить вниз'))
    await act(async () => { fireEvent.click(submit(), { detail: 0 }) })
    expect(request).toHaveBeenCalledTimes(3)
    expect(screen.getByText(/Открытка в паспорте/)).toBeVisible()
  } finally {
    time.mockRestore()
  }
})

it('относит ожидание и запоздалую ошибку 422 к точке отправки после смены истории', async () => {
  const request = await open(travelling, 'Снежный мост')
  const pending = Promise.withResolvers<Response>()
  request.mockReturnValueOnce(pending.promise)
  fireEvent.click(submit())
  fireEvent.click(button('К маршруту'))
  fireEvent.click(button(/На карте, Зимний лес/))
  fireEvent.click(button('К заданию'))
  expect(screen.queryByText('Проверяем ответ…')).toBeNull()
  expect(screen.getByRole('checkbox', { name: 'Зайца' })).toBeDisabled()
  await act(async () => pending.resolve(Response.json({ fields: { answerIds: 'Неверный порядок.' } }, { status: 422 })))
  expect(screen.queryByRole('alert')).toBeNull()
  fireEvent.click(button('К маршруту'))
  expect(screen.getByRole('alert')).toHaveTextContent(/Снежный мост.*Неверный порядок/)
  fireEvent.click(button(/На карте, Снежный мост/))
  fireEvent.click(button('К заданию'))
  expect(screen.getByRole('alert')).toHaveTextContent('Неверный порядок.')
  fireEvent.click(button('Тишина, переместить вниз'))
  expect(screen.queryByRole('alert')).toBeNull()
})

it('не показывает старую ошибку 422 рядом с восстановленной наградой', async () => {
  const request = await open(travelling, 'Снежный мост')
  request.mockResolvedValueOnce(Response.json({ fields: { answerIds: 'Проверьте варианты.' } }, { status: 422 }))
    .mockResolvedValueOnce(tripResponse(answered(travelling, 2, 'correct')))
  await act(async () => { fireEvent.click(submit()) })
  expect(screen.getByRole('alert')).toHaveTextContent('Проверьте варианты.')
  fireEvent(window, new Event('offline'))
  await act(async () => { fireEvent.click(button('Обновить данные')) })
  expect(screen.getByText(/Открытка в паспорте/)).toBeVisible()
  expect(screen.queryByRole('alert')).toBeNull()
})

it('не принимает новую награду при восстановлении той же ревизии', async () => {
  const request = await open(travelling, 'Снежный мост')
  const next = answered(travelling, 2, 'correct')
  request.mockRejectedValueOnce(new TypeError('offline'))
    .mockResolvedValueOnce(tripResponse({ ...next, revision: travelling.revision }))
    .mockResolvedValueOnce(tripResponse(next))
  await act(async () => { fireEvent.click(submit()) })
  await act(async () => { fireEvent.click(button('Обновить данные')) })
  expect(screen.queryByText(/Открытка в паспорте/)).toBeNull()
  await act(async () => { fireEvent.click(button('Обновить данные')) })
  expect(screen.getByText(/Открытка в паспорте/)).toBeVisible()
  expect(request.mock.calls.map(([url]) => url)).toEqual([endpoint, endpoint + '/answer', endpoint, endpoint])
})

it('не подтверждает попытку при подмене уже полученной открытки', async () => {
  const request = await open(travelling, 'Снежный мост')
  const next = answered(travelling, 2, 'correct')
  next.passport[0]!.title = 'Другое место'
  request.mockResolvedValueOnce(Response.json(next))
  await act(async () => { fireEvent.click(submit()) })
  expect(screen.queryByText(/Открытка в паспорте/)).toBeNull()
  expect(button('Обновить данные')).toBeVisible()
})

it('принимает награду за пропущенную точку перед уже полученной открыткой', async () => {
  const page = answered(initial(), 2, 'correct')
  const request = await open(page, 'Утренний перрон')
  const next = answered(page, 0, 'correct')
  next.passport.reverse()
  request.mockResolvedValueOnce(Response.json(next))
  fireEvent.click(screen.getByRole('radio', { name: 'Синий' }))
  await act(async () => { fireEvent.click(submit()) })
  expect(screen.getByText(/Открытка в паспорте/)).toBeVisible()
  fireEvent.click(button('К маршруту'))
  expect(screen.getByText('2 открытки')).toBeVisible()
})

it('после 409 не переносит выбор в новую поездку по тому же маршруту на той же позиции', async () => {
  const request = await open(travelling, 'Зимний лес')
  const restarted = initial()
  restarted.revision = 16
  Object.assign(restarted.route.points[1]!.task!, { attempts: 0, result: 'unanswered' })
  request.mockResolvedValueOnce(new Response(null, { status: 409 }))
    .mockResolvedValueOnce(tripResponse(restarted))
  fireEvent.click(screen.getByRole('checkbox', { name: 'Зайца' }))
  await act(async () => { fireEvent.click(submit()) })
  await act(async () => { fireEvent.click(button('Обновить данные')) })
  expect(screen.queryByRole('dialog')).toBeNull()
  fireEvent.click(button(/На карте, Зимний лес/))
  fireEvent.click(button('К заданию'))
  expect(screen.getByText('Попыток: 0')).toBeVisible()
  expect(screen.getByRole('checkbox', { name: 'Зайца' })).not.toBeChecked()
  expect(submit()).toBeDisabled()
  expect(request).toHaveBeenCalledTimes(3)
})

it('при восстановлении той же поездки сохраняет выбор после попытки в другой точке', async () => {
  const request = await open(travelling, 'Зимний лес')
  request.mockResolvedValueOnce(new Response(null, { status: 409 }))
    .mockResolvedValueOnce(tripResponse(answered(travelling, 2, 'incorrect')))
  fireEvent.click(screen.getByRole('checkbox', { name: 'Зайца' }))
  await act(async () => { fireEvent.click(submit()) })
  await act(async () => { fireEvent.click(button('Обновить данные')) })
  expect(screen.getByRole('checkbox', { name: 'Зайца' })).toBeChecked()
  expect(submit()).toBeEnabled()
})

it('сохраняет запоздалую ошибку моста при ошибке в другой точке и снимает их независимо', async () => {
  const request = await open(travelling, 'Снежный мост')
  const pending = Promise.withResolvers<Response>()
  const invalid = (message: string) => Response.json({ fields: { answerIds: message } }, { status: 422 })
  request.mockReturnValueOnce(pending.promise).mockResolvedValueOnce(invalid('Ошибка леса'))
  fireEvent.click(submit())
  fireEvent.click(button('К маршруту'))
  fireEvent.click(button(/На карте, Зимний лес/))
  fireEvent.click(button('К заданию'))
  await act(async () => pending.resolve(invalid('Ошибка моста')))
  fireEvent.click(screen.getByRole('checkbox', { name: 'Зайца' }))
  await act(async () => { fireEvent.click(submit()) })
  expect(screen.getByRole('alert')).toHaveTextContent('Ошибка леса')
  fireEvent.click(button('К маршруту'))
  fireEvent.click(button(/На карте, Снежный мост/))
  fireEvent.click(button('К заданию'))
  expect(screen.getByRole('alert')).toHaveTextContent('Ошибка моста')
  fireEvent.click(button('Тишина, переместить вниз'))
  expect(screen.queryByRole('alert')).toBeNull()
  fireEvent.click(button('К маршруту'))
  expect(screen.getByRole('alert')).toHaveTextContent(/Зимний лес.*Ошибка леса/)
})

it.each(['incorrect', '422'])('после %s удержание Enter не меняет порядок, а новое нажатие перемещает один раз', async kind => {
  const user = userEvent.setup()
  const request = await open(travelling, 'Снежный мост')
  const pending = Promise.withResolvers<Response>()
  request.mockReturnValueOnce(pending.promise)
  submit().focus()
  await user.keyboard('{Enter>}')
  await act(async () => pending.resolve(kind === '422'
    ? Response.json({ fields: { answerIds: 'Исправьте порядок' } }, { status: 422 })
    : Response.json(answered(travelling, 2, 'incorrect'))))

  const down = button('Тишина, переместить вниз')
  expect(down).toHaveFocus()
  const order = () => within(screen.getByRole('dialog')).getAllByRole('listitem')
  // jsdom не создает click для keydown. Воспроизводим действие браузера, если оно не отменено.
  if (fireEvent.keyDown(down, { key: 'Enter', code: 'Enter', repeat: true })) fireEvent.click(down)
  expect(order()[0]).toHaveTextContent('Тишина')
  expect(screen.getByText(kind === '422' ? /Исправьте порядок/ : /Пока неверно/)).toBeVisible()
  expect(request).toHaveBeenCalledTimes(2)

  await user.keyboard('{/Enter}{Enter}')
  expect(order()[1]).toHaveTextContent('Тишина')
  expect(screen.queryByRole('alert')).toBeNull()
  expect(request).toHaveBeenCalledTimes(2)
})

it.each(['incorrect', '422'])('после %s возвращает фокус к перестановке и позволяет повтор без мыши', async kind => {
  const user = userEvent.setup()
  const request = await open(travelling, 'Снежный мост')
  const wrong = answered(travelling, 2, 'incorrect')
  request.mockResolvedValueOnce(kind === '422'
    ? Response.json({ fields: { answerIds: 'Исправьте порядок' } }, { status: 422 })
    : Response.json(wrong))
    .mockResolvedValueOnce(Response.json(answered(kind === '422' ? travelling : wrong, 2, 'correct')))
  submit().focus()
  await user.keyboard('{Enter}')
  const down = button('Тишина, переместить вниз')
  expect(down).toHaveFocus()
  await user.keyboard('{Enter}{Enter}')
  await user.tab()
  expect(submit()).toHaveFocus()
  await user.keyboard('{Enter}')
  expect(screen.getByText(/Открытка в паспорте/)).toBeVisible()
})

it('не перехватывает фокус, переведенный на возврат к маршруту во время запроса', async () => {
  const user = userEvent.setup()
  const request = await open(travelling, 'Снежный мост')
  const pending = Promise.withResolvers<Response>()
  request.mockReturnValueOnce(pending.promise)
  submit().focus()
  await user.keyboard('{Enter}')
  button('К маршруту').focus()
  await act(async () => pending.resolve(Response.json(answered(travelling, 2, 'incorrect'))))
  expect(button('К маршруту')).toHaveFocus()
})

it('после истечения сессии закрывает прежнюю историю и возвращает анкету', async () => {
  const request = await open(travelling, 'Снежный мост')
  request.mockResolvedValueOnce(new Response(null, { status: 401 })).mockResolvedValueOnce(newSessionResponse())
  await act(async () => { fireEvent.click(submit()) })
  expect(screen.queryByRole('dialog')).toBeNull()
  await act(async () => { fireEvent.click(button('Обновить данные')) })
  expect(button('Заполнить демоанкету')).toBeVisible()
  expect(screen.queryByText('Снежный мост')).toBeNull()
})
