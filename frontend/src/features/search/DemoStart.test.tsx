import { createAdventureClient } from '@/api/client'
import { act, render, screen } from '@testing-library/react'
import userEvent from '@testing-library/user-event'
import { afterEach, beforeEach, expect, it, vi } from 'vitest'
import { SearchScreen } from './SearchScreen'
import { guestApi } from '@/test/adventure'
import offers from '../../../../docs/api/fixtures/offers-3.json'
import revealed from '../../../../docs/api/fixtures/revealed.json'
import itinerary from '../../../../docs/api/fixtures/mvp/itinerary.json'
import started from '../../../../docs/api/fixtures/started.json'

const read = (body: unknown) => Response.json(body, { headers: { 'X-Adventure-Generation': 'a'.repeat(43) } })
const start = () => screen.findByRole('button', { name: /Перейти к тестовой оплате/ })

beforeEach(() => { vi.stubEnv('MODE', 'game-demo') })
afterEach(() => { vi.unstubAllEnvs() })

function open() {
  const request = vi.fn<typeof fetch>().mockResolvedValueOnce(read(revealed))
  vi.stubGlobal('fetch', guestApi((url, init) => {
    if (String(url).startsWith('/api/v1/adventure/itinerary?revision=')) return Promise.resolve(Response.json(itinerary))
    return request(url, init)
  }))
  render(<SearchScreen client={createAdventureClient()} aboutOpen={false} />)
  return request
}

it.each(['показа', 'отмены'])('блокирует старт до %s анимации маршрута', async mode => {
  const user = userEvent.setup()
  const ticket = Promise.withResolvers<void>()
  // В jsdom нет Web Animations API.
  const previous = Object.getOwnPropertyDescriptor(Element.prototype, 'getAnimations')
  Object.defineProperty(Element.prototype, 'getAnimations', {
    configurable: true,
    value: () => [{ animationName: 'show-ticket', finished: ticket.promise }],
  })
  try {
    const request = open().mockResolvedValueOnce(Response.json(started))
    const button = await start()
    const back = screen.getByRole('button', { name: 'Назад к конвертам' })
    expect(back).toBeDisabled()
    await user.click(back)
    expect(button).toBeDisabled()
    await user.click(button)
    expect(request).toHaveBeenCalledTimes(1)
    await act(async () => {
      if (mode === 'показа') ticket.resolve()
      else ticket.reject(new DOMException('Отключена анимация', 'AbortError'))
    })
    expect(back).toBeEnabled()
    expect(button).toBeEnabled()
    await user.click(button)
    expect(request).toHaveBeenCalledTimes(1)
    await user.click(await screen.findByText('Оплатить и начать игру'))
    expect(request.mock.calls.map(([, options]) => options?.method ?? 'GET')).toEqual(['GET', 'POST'])
  } finally {
    if (previous) Object.defineProperty(Element.prototype, 'getAnimations', previous)
    else Reflect.deleteProperty(Element.prototype, 'getAnimations')
  }
})

it('начинает показанную поездку только по команде, блокирует повтор до подтверждения', async () => {
  const user = userEvent.setup()
  const pending = Promise.withResolvers<Response>()
  const request = open().mockReturnValueOnce(pending.promise)
  const button = await start()
  expect(request).toHaveBeenCalledTimes(1)
  expect(screen.getByRole('heading', { name: revealed.route.destination })).toBeVisible()
  expect(screen.getAllByRole('listitem').map(item => item.textContent)).toEqual(revealed.route.points.map(p => p.name))
  expect(screen.queryByRole('button', { name: 'Начать поездку' })).toBeNull()
  expect(screen.queryByText(/после оформления и начала посадки/)).toBeNull()
  await user.click(button)
  expect(screen.getByRole('dialog', { name: 'Тестовая оплата' })).toHaveTextContent('Ярославль')
  await user.click(screen.getByText('Отмена'))
  expect(request).toHaveBeenCalledTimes(1)
  await user.click(button)
  await user.dblClick(screen.getByText('Оплатить и начать игру'))
  try {
    expect(button).toBeDisabled()
    expect(screen.getByRole('button', { name: 'Назад к конвертам' })).toBeDisabled()
  } finally {
    pending.resolve(Response.json(started))
  }
  expect(request).toHaveBeenCalledTimes(2)
  expect(request.mock.calls[1]?.[0]).toBe('/api/v1/adventure/start')
  expect(request.mock.calls[1]?.[1]?.method).toBe('POST')
  expect(JSON.parse(String(request.mock.calls[1]?.[1]?.body))).toEqual({ revision: revealed.revision })
  expect(await screen.findByRole('heading', { name: 'Поездка идет' })).toBeVisible()
  expect(screen.queryByRole('button', { name: /Перейти к тестовой оплате/ })).toBeNull()
})

it('предупреждает гостя о сбросе прогресса без упоминания заказов и позволяет отменить сброс', async () => {
  const user = userEvent.setup()
  const request = open().mockResolvedValueOnce(Response.json(started))
  await user.click(await start())
  await user.click(await screen.findByText('Оплатить и начать игру'))
  await user.click(await screen.findByRole('button', { name: 'Начать заново' }))
  const dialog = screen.getByRole('alertdialog')
  expect(dialog).toHaveAccessibleDescription(/Несохраненный прогресс будет потерян/)
  expect(dialog).not.toHaveTextContent(/заказ|оплачен|билет/i)
  expect(screen.getByRole('button', { name: 'Отмена' })).toHaveFocus()
  await user.keyboard('{Escape}')
  expect(screen.getByRole('heading', { name: 'Поездка идет' })).toBeVisible()
  expect(request).toHaveBeenCalledTimes(2)
})

it('после 409 восстанавливает маршрут и возвращает прежнюю выдачу без сброса анкеты', async () => {
  const user = userEvent.setup()
  const current = { ...revealed, revision: revealed.revision + 1 }
  const request = open()
    .mockResolvedValueOnce(Response.json({}, { status: 409 }))
    .mockResolvedValueOnce(read(current))
    .mockResolvedValueOnce(Response.json({ ...offers, revision: current.revision + 1 }))
  const back = () => screen.getByRole('button', { name: 'Назад к конвертам' })

  await user.click(await start())
  await user.click(await screen.findByText('Оплатить и начать игру'))
  await screen.findByRole('alert')
  expect(back()).toBeDisabled()
  await user.click(screen.getByRole('button', { name: 'Обновить данные' }))
  expect(await start()).toBeEnabled()
  expect(back()).toBeEnabled()
  expect(screen.queryByRole('button', { name: 'Вернуться к подбору' })).toBeNull()
  expect(screen.queryByRole('button', { name: 'Начать заново' })).toBeNull()
  expect(request).toHaveBeenCalledTimes(3)

  await user.click(back())
  await user.click(await screen.findByRole('button', { name: 'Изменить условия' }))
  expect(screen.getByLabelText('Бюджет на всех, ₽')).toHaveValue(String(offers.search.budgetRub))
  expect(screen.getByLabelText('Начало поездки')).toHaveValue(offers.search.dateFrom)
  expect(request).toHaveBeenCalledTimes(4)
  expect(request).toHaveBeenLastCalledWith('/api/v1/adventure/back', expect.objectContaining({
    method: 'POST', body: JSON.stringify({ revision: current.revision }),
    headers: expect.objectContaining({ 'X-Adventure-Generation': 'a'.repeat(43) }),
  }))
})

it.each([409, 422, 503, 'обрыв', 'подмена остановки'])('после сбоя старта (%s) читает результат без второго POST', async failure => {
  const user = userEvent.setup()
  const request = open()
  if (failure === 'обрыв') request.mockRejectedValueOnce(new TypeError())
  else if (typeof failure === 'number') request.mockResolvedValueOnce(Response.json({}, { status: failure }))
  else {
    const changed = structuredClone(started)
    changed.route.points[0]!.name = 'Другая остановка'
    request.mockResolvedValueOnce(Response.json(changed))
  }
  request.mockResolvedValueOnce(read(started))
  await user.click(await start())
  await user.click(await screen.findByText('Оплатить и начать игру'))
  expect(await screen.findByRole('alert')).toBeVisible()
  expect(await start()).toBeDisabled()
  await user.click(screen.getByRole('button', { name: 'Обновить данные' }))
  expect(await screen.findByRole('heading', { name: 'Поездка идет' })).toBeVisible()
  expect(request.mock.calls.map(([, options]) => options?.method ?? 'GET')).toEqual(['GET', 'POST', 'GET'])
})
