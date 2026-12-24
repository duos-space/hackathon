import { StrictMode } from 'react'
import { act, fireEvent, render, screen, waitFor, within } from '@testing-library/react'
import userEvent from '@testing-library/user-event'
import { beforeEach, expect, it, vi } from 'vitest'
import { App } from '@/App'
import { guestFetch } from '@/test/guest'
import { generation, readResponse } from '@/test/adventure'
import itinerary from '../../../../docs/api/fixtures/mvp/itinerary.json'
import none from '../../../../docs/api/fixtures/offers-0.json'
import one from '../../../../docs/api/fixtures/offers-1.json'
import two from '../../../../docs/api/fixtures/offers-2.json'
import three from '../../../../docs/api/fixtures/offers-3.json'
import reveal from '../../../../docs/api/fixtures/reveal.json'
import revealed from '../../../../docs/api/fixtures/revealed.json'

beforeEach(() => {
  window.history.replaceState(null, '', '/?search')
  return () => window.history.replaceState(null, '', '/')
})

function open(state: object = three) {
  const request = vi.fn<typeof fetch>(async url => {
    if (String(url).startsWith('/api/v1/adventure/itinerary?revision=')) {
      return Response.json(itinerary)
    }
    if (url === '/api/v1/session') return new Response(null, { status: 401 })
    throw new Error('Неожиданный запрос ' + url)
  }).mockResolvedValueOnce(readResponse(state))
  guestFetch(request)
  render(<StrictMode><App /></StrictMode>)
  return request
}

const first = () => screen.findByRole('button', { name: /Открыть конверт 1/ })
const refresh = () => screen.findByRole('button', { name: 'Обновить данные' })
const destination = () => screen.findByRole('heading', { level: 1, name: 'Ярославль' })
const methods = (request: ReturnType<typeof open>) => request.mock.calls.map(([, o]) => o?.method ?? 'GET')

it.each([none, one, two, three])('показывает ровно столько конвертов, сколько пришло, случай %#', async state => {
  const request = open(state)
  expect(await screen.findByRole('button', { name: 'Изменить условия' })).toBeEnabled()
  const cards = screen.queryAllByRole('article')
  expect(cards).toHaveLength(state.offers.length)
  expect(screen.queryAllByRole('button', { name: /Открыть конверт/ })).toHaveLength(state.offers.length)
  expect(screen.queryAllByRole('button', { name: /Подсмотреть город/ })).toHaveLength(state.offers.length)
  if (state.offers.length < 3) expect(screen.getByText(/изменить даты, бюджет/)).toBeVisible()
  state.offers.forEach((offer, i) => {
    const card = within(cards[i]!)
    expect(card.getByRole('heading', { name: offer.atmosphere })).toBeVisible()
    for (const hint of offer.hints) expect(card.getByText(hint)).toBeVisible()
    expect(cards[i]).not.toHaveTextContent(offer.offerId)
  })
  const markup = (document.body.innerHTML + location.href).toLowerCase()
  for (const { id, label } of state.dictionaries.cities) {
    expect(markup).not.toContain(id.toLowerCase())
    expect(markup).not.toContain(label.toLowerCase())
  }
  for (const { offerId } of state.offers) expect(markup).not.toContain(offerId.toLowerCase())
  expect(markup).not.toContain('утренний перрон')
  expect(methods(request)).toEqual(['GET'])
})

const peek = (number: number) => screen.findByRole('button', { name: 'Подсмотреть город в конверте ' + number })

it('подсматривает только выбранный город по запросу и оставляет все конверты закрытыми', async () => {
  const user = userEvent.setup()
  const offers = structuredClone(three.offers)
  offers[1]!.offerId = 'id=/a&b?c'
  const request = open({ ...three, offers })
    .mockResolvedValueOnce(Response.json({ destination: 'Тула' }))
    .mockResolvedValueOnce(Response.json(revealed))
  const trigger = await peek(2)
  trigger.focus()
  expect(methods(request)).toEqual(['GET'])
  await user.keyboard('{Enter}')
  const dialog = await screen.findByRole('dialog', { name: 'Конверт № 2' })
  expect(within(dialog).getByText('Тула')).toBeVisible()
  expect(document.body.innerHTML).not.toMatch(/Владимир|Ярославль/)
  expect(request.mock.calls[1]?.[0]).toBe('/api/v1/adventure/peek?revision=1&offerId=id%3D%2Fa%26b%3Fc')
  expect(request.mock.calls[1]?.[1]).toMatchObject({
    headers: { 'X-Adventure-Generation': generation }, cache: 'no-store', credentials: 'same-origin',
  })
  expect(methods(request)).toEqual(['GET', 'GET'])
  await user.keyboard('{Escape}')
  expect(trigger).toHaveFocus()
  expect(document.body.innerHTML).not.toContain('Тула')
  expect(screen.getAllByRole('article')).toHaveLength(3)
  await user.click(await first())
  expect(await destination()).toBeVisible()
  expect(JSON.parse(String(request.mock.calls[2]?.[1]?.body))).toEqual(reveal)
})

it('отменяет просмотр при закрытии и не подменяет город другого конверта запоздалым ответом', async () => {
  const user = userEvent.setup()
  const delayed = Promise.withResolvers<Response>()
  const request = open().mockReturnValueOnce(delayed.promise)
    .mockResolvedValueOnce(Response.json({ destination: 'Владимир' }))
  await user.click(await peek(1))
  expect(screen.getByText('Узнаем город…')).toBeVisible()
  await user.click(screen.getByRole('button', { name: 'Закрыть' }))
  expect(request.mock.calls[1]?.[1]?.signal?.aborted).toBe(true)
  await user.click(await peek(3))
  await act(async () => delayed.resolve(Response.json({ destination: 'Ярославль' })))
  expect(screen.getByText('Владимир')).toBeVisible()
  expect(screen.queryByText('Ярославль')).toBeNull()
  await user.click(screen.getByRole('button', { name: 'К конвертам' }))
  expect(screen.queryByText('Владимир')).toBeNull()
  expect(methods(request)).toEqual(['GET', 'GET', 'GET'])
})

it.each([401, 409, 422])('после ответа %i на просмотр обновляет выдачу по кнопке без раскрытия', async status => {
  const user = userEvent.setup()
  const request = open().mockResolvedValueOnce(Response.json({ destination: 'Тула' }, { status }))
    .mockResolvedValueOnce(readResponse({ ...one, revision: 3 }))
  await user.click(await peek(1))
  expect(screen.getByRole('alert')).toHaveTextContent('Обновите данные поездки')
  expect(screen.queryByText('Тула')).toBeNull()
  await user.click(await refresh())
  expect(await screen.findByText('Найдено 1 направление')).toBeVisible()
  expect(screen.queryByRole('dialog')).toBeNull()
  expect(methods(request)).toEqual(['GET', 'GET', 'GET'])
})

it.each([503, 200])('после ошибки или неверного формата при статусе %i разрешает повторить просмотр', async status => {
  const user = userEvent.setup()
  const request = open().mockResolvedValueOnce(Response.json({ destination: 'Тула', route: {} }, { status }))
    .mockResolvedValueOnce(Response.json({ destination: 'Ярославль' }))
  await user.click(await peek(1))
  expect(screen.getByRole('alert')).toHaveTextContent('Не удалось узнать город')
  expect(screen.queryByText('Тула')).toBeNull()
  await user.click(screen.getByRole('button', { name: 'Попробовать еще раз' }))
  expect(await screen.findByText('Ярославль')).toBeVisible()
  expect(methods(request)).toEqual(['GET', 'GET', 'GET'])
})

it('отображает длительность, полную цену группы и отметку о демоданных', async () => {
  open()
  const cards = await screen.findAllByRole('article')
  expect(cards[0]).toHaveTextContent('2 ч 35 мин')
  expect(cards[0]).toHaveTextContent(/9\s?000 ₽/)
  expect(cards[0]).toHaveTextContent(/за всех/i)
  expect(cards[1]).toHaveTextContent('2 ч')
  expect(cards[1]).not.toHaveTextContent('0 мин')
  expect(screen.getByText(/Цены и время в пути демонстрационные/)).toBeVisible()
})

it('после изменения условий показывает новую выдачу и отправляет только ее идентификатор', async () => {
  const user = userEvent.setup()
  const request = open().mockResolvedValueOnce(Response.json({
    ...one, offers: [{ ...one.offers[0], offerId: 'new-15', travelMinutes: 45 }],
  })).mockResolvedValueOnce(Response.json({
    ...revealed, revision: 3,
    route: { destination: 'Тула', points: revealed.route.points.map((point, i) =>
      ({ ...point, name: ['Подольск', 'Чехов', 'Серпухов', 'Тарусская', 'Тула'][i] })) },
  }))
  request.mockResolvedValueOnce(Response.json({
    ...itinerary, legs: itinerary.legs.map(leg => ({
      ...leg, from: leg.from === 'Москва' ? 'Москва' : 'Тула', to: leg.to === 'Москва' ? 'Москва' : 'Тула',
    })),
  }))
  await user.click(await screen.findByRole('button', { name: 'Изменить условия' }))
  const budget = screen.getByLabelText('Бюджет на всех, ₽')
  await user.clear(budget)
  await user.type(budget, '6000')
  await user.click(screen.getByRole('button', { name: 'Найти направления' }))
  expect(await screen.findByRole('article')).toHaveTextContent('45 мин')
  expect(screen.queryByText('Тихие улицы')).toBeNull()
  await user.click(await first())
  expect(await screen.findByRole('heading', { level: 1, name: 'Тула' })).toHaveFocus()
  expect(await screen.findByText(/Войдите в аккаунт/)).toBeVisible()
  expect(screen.getByText('Подольск')).toBeVisible()
  expect(screen.queryByText('Ярославль')).toBeNull()
  expect(methods(request)).toEqual(['GET', 'PUT', 'POST', 'GET', 'GET'])
  expect(JSON.parse(String(request.mock.calls[2]?.[1]?.body))).toEqual({ revision: 2, offerId: 'new-15' })
})

it('при сокращении движения сразу показывает город без анимации раскрытия', async () => {
  vi.stubGlobal('matchMedia', (query: string) => Object.assign(new EventTarget(), {
    matches: query === '(prefers-reduced-motion: reduce)',
  }))
  const user = userEvent.setup()
  open().mockResolvedValueOnce(Response.json(revealed))
  const envelope = await first()
  expect(document.querySelectorAll('.winter-background img')).toHaveLength(1)
  expect(screen.queryByRole('button', { name: 'Остановить смену фона' })).toBeNull()
  await user.click(envelope)
  expect(await destination()).toHaveFocus()
  expect(document.querySelector('.winter-background')).toBeNull()
  expect(screen.getByRole('region', { name: 'Маршрут' })).not.toHaveAttribute('data-envelope')
  expect(screen.getAllByRole('listitem')).toHaveLength(5)
})

it.each([
  { offerId: 'xxYaRoSlAvL' }, { atmosphere: 'Зимний вЛАДИМир' }, { hints: ['Снег', 'Тула'] },
  { destination: 'Ярославль' }, { coordinates: [0.45, 0.65] },
])('отклоняет конверт, выдающий город, случай %#', async change => {
  open({ ...three, offers: [{ ...three.offers[0], ...change }] })
  expect(await refresh()).toBeEnabled()
  expect(screen.queryByRole('article')).toBeNull()
  expect(document.body.innerHTML).not.toMatch(/yaroslavl|владимир|тула/i)
})

it.each([
  { hints: ['Снег', 'Место встречи (57.6261, 39.8845).'] },
  { atmosphere: 'Зимний вечер (0,45; 0,65)' },
  { hints: ['У реки -57.6261 +39.8845'] },
  { atmosphere: 'Уютный двор 57.6261° N, 39.8845° E' },
  { hints: ['На карте x=0,45, y=0,65'] },
  { hints: ['Широта 57.6261, долгота 39.8845'] },
  { atmosphere: '57.6261° с. ш., 39.8845° в. д.' },
  { hints: ['Дни ярмарки 24.12, 25.12 и 26.12. Место 57.6261, 39.8845'] },
  { atmosphere: 'Координаты 24.12, 25.12' },
])('скрывает всю выдачу при координатах в тексте конверта, случай %#', async change => {
  const user = userEvent.setup()
  const request = open({ ...three, offers: [three.offers[0], { ...three.offers[1], ...change }] })
    .mockResolvedValueOnce(readResponse(three))
  expect(await screen.findByRole('alert')).toHaveFocus()
  expect(screen.queryByRole('article')).toBeNull()
  expect(document.body.innerHTML).not.toMatch(/57\.6261|0,45/)
  await user.click(await refresh())
  expect(await first()).toBeEnabled()
  expect(methods(request)).toEqual(['GET', 'GET'])
})

it.each([
  'До реки 1,5 км, прогулка займет 30 минут',
  'Дни ярмарки 24.12.2026, 25.12.2026',
  'Дни ярмарки 24.12, 25.12 и 26.12',
])('разрешает числа без координат в подсказке «%s»', async hint => {
  open({ ...three, offers: [{ ...three.offers[0], hints: [hint] }] })
  expect(await screen.findByText(hint)).toBeVisible()
})

it('после раскрытия под справкой переводит фокус на город только при первом закрытии', async () => {
  const user = userEvent.setup()
  const pending = Promise.withResolvers<Response>()
  open().mockReturnValueOnce(pending.promise)
  await user.click(await first())
  const help = screen.getByRole('button', { name: 'Об игре' })
  await user.click(help)
  const close = screen.getByRole('button', { name: 'Закрыть' })
  expect(close).toHaveFocus()
  pending.resolve(Response.json(revealed))
  const title = await screen.findByText('Ярославль', { selector: 'h1' })
  expect(close).toHaveFocus()
  await user.keyboard('{Escape}')
  await waitFor(() => expect(title).toHaveFocus())

  await user.click(help)
  await user.keyboard('{Escape}')
  await waitFor(() => expect(help).toHaveFocus())
})

it('блокирует все действия при двойном нажатии и открывает выбранный конверт только после подтверждения', async () => {
  const user = userEvent.setup()
  const pending = Promise.withResolvers<Response>()
  const request = open().mockReturnValueOnce(pending.promise)
  await user.dblClick(await first())
  expect(screen.getByRole('status')).toHaveTextContent(/Открываем конверт/)
  const actions = screen.getAllByRole('button', { name: /Открыть конверт|Подсмотреть город|Изменить условия/ })
  expect(actions).toHaveLength(7)
  for (const button of actions) expect(button).toBeDisabled()
  expect(screen.queryByText('Ярославль')).toBeNull()
  expect(request.mock.calls[1]?.[0]).toBe('/api/v1/adventure/reveal')
  expect(JSON.parse(String(request.mock.calls[1]?.[1]?.body))).toEqual(reveal)
  pending.resolve(Response.json(revealed))
  expect(await destination()).toHaveFocus()
  expect(screen.getByRole('region', { name: 'Маршрут' })).toHaveAttribute('data-envelope', '1')
  expect(screen.getAllByRole('listitem').map(item => item.textContent)).toEqual([
    'Утренний перрон', 'Зимний лес', 'Снежный мост', 'Вечерние огни', 'Ярославль',
  ])
  expect(screen.getByText(/0 из 5/)).toBeVisible()
  expect(screen.queryByRole('button', { name: /Открыть конверт|Начать поездку|Изменить условия/ })).toBeNull()
  expect(await screen.findByText(/Войдите в аккаунт/)).toBeVisible()
  expect(methods(request)).toEqual(['GET', 'POST', 'GET', 'GET'])
  expect(request.mock.calls.slice(2).map(([url]) => url)).toEqual([
    '/api/v1/adventure/itinerary?revision=2', '/api/v1/session',
  ])
  expect(new Headers(request.mock.calls[1]?.[1]?.headers).get('X-Adventure-Generation')).toBe(generation)
  expect(new Headers(request.mock.calls[2]?.[1]?.headers).get('X-Adventure-Generation')).toBe(generation)
})

it('открывает клавиатурой второй конверт даже при совпадении атмосфер', async () => {
  const user = userEvent.setup()
  const request = open({ ...two, revision: 9, offers: two.offers.map(o => ({ ...o, atmosphere: 'Тишина' })) })
    .mockResolvedValueOnce(Response.json({ ...revealed, revision: 10 }))
  await first()
  await user.tab()
  await user.tab()
  expect(screen.getByRole('button', { name: 'Подсмотреть город в конверте 1' })).toHaveFocus()
  await user.tab()
  expect(screen.getByRole('button', { name: /Открыть конверт 2/ })).toHaveFocus()
  await user.keyboard('{Enter}')
  expect(await destination()).toHaveFocus()
  expect(JSON.parse(String(request.mock.calls[1]?.[1]?.body))).toEqual({ revision: 9, offerId: 'b2Wn4Rm7' })
  expect(screen.getByRole('region', { name: 'Маршрут' })).toHaveAttribute('data-envelope', '2')
})

it('по GET сразу восстанавливает маршрут без повторной анимации и записи', async () => {
  const request = open(revealed)
  expect(await destination()).toHaveFocus()
  expect(screen.getByRole('region', { name: 'Маршрут' })).not.toHaveAttribute('data-envelope')
  expect(await screen.findByText(/Войдите в аккаунт/)).toBeVisible()
  expect(methods(request)).toEqual(['GET', 'GET', 'GET'])
})

it('сохраняет город и точки при недоступности оформления', async () => {
  const request = open().mockResolvedValueOnce(Response.json(revealed))
    .mockResolvedValueOnce(new Response(null, { status: 503 }))
  await userEvent.click(await first())
  expect(await screen.findByRole('alert')).toHaveTextContent(/Обновите заказ/)
  expect(await destination()).toHaveFocus()
  expect(screen.getAllByRole('listitem')).toHaveLength(5)
  expect(methods(request)).toEqual(['GET', 'POST', 'GET'])
})

it.each([409, 503, 200, 0])('после сбоя %i перечитывает выбор без автоматического повтора и анимации', async status => {
  const user = userEvent.setup()
  const request = open()
  if (status) request.mockResolvedValueOnce(Response.json({ ...revealed, revision: 5 }, { status }))
  else request.mockRejectedValueOnce(new TypeError('offline'))
  request.mockResolvedValueOnce(new Response(null, { status: 503 })).mockResolvedValueOnce(readResponse(revealed))
  await user.click(await first())
  expect(await screen.findByRole('alert')).toHaveFocus()
  expect(screen.queryByText('Ярославль')).toBeNull()
  expect(await first()).toBeDisabled()
  await user.click(await refresh())
  expect(await first()).toBeDisabled()
  await user.click(await refresh())
  expect(await destination()).toHaveFocus()
  expect(screen.getByRole('region', { name: 'Маршрут' })).not.toHaveAttribute('data-envelope')
  expect(await screen.findByText(/Войдите в аккаунт/)).toBeVisible()
  expect(methods(request)).toEqual(['GET', 'POST', 'GET', 'GET', 'GET', 'GET'])
})

it('при 422 оставляет выбор доступным с той же ревизией и не выдает город в тексте ошибки', async () => {
  const user = userEvent.setup()
  const request = open().mockResolvedValueOnce(Response.json({
    fields: { offerId: 'Ярославль' },
  }, { status: 422 })).mockResolvedValueOnce(Response.json(revealed))
  await user.click(await first())
  expect(await screen.findByRole('alert')).toHaveTextContent(/конверт/i)
  expect(screen.queryByText(/Ярославль/)).toBeNull()
  await user.click(await first())
  expect(await destination()).toBeVisible()
  expect(JSON.parse(String(request.mock.calls[2]?.[1]?.body))).toEqual(reveal)
})

it('скрывает конверты, если сессия потеряна во время выбора', async () => {
  const user = userEvent.setup()
  open().mockResolvedValueOnce(new Response(null, { status: 401 }))
  await user.click(await first())
  expect(await screen.findByRole('alert')).toHaveTextContent('Не удалось подтвердить сессию. Обновите данные.')
  expect(screen.queryByRole('article')).toBeNull()
  expect(await refresh()).toBeEnabled()
})

it('не заменяет маршрут из другой вкладки запоздалым подтверждением после тайм-аута', async () => {
  // После заголовков Web Lock освобождается, а тело ответа приходит после тайм-аута.
  const late = Promise.withResolvers<typeof revealed>()
  const response = new Response()
  const readBody = vi.spyOn(response, 'json').mockReturnValueOnce(late.promise)
  const request = open().mockResolvedValueOnce(response).mockResolvedValueOnce(readResponse(revealed))
  const button = await first()
  vi.useFakeTimers()
  fireEvent.click(button)
  await act(() => vi.advanceTimersByTimeAsync(0))
  expect(readBody).toHaveBeenCalledOnce()
  const signal = request.mock.calls[1]?.[1]?.signal
  expect(signal?.aborted).toBe(false)
  await act(() => vi.advanceTimersByTimeAsync(8000))
  expect(button).toBeDisabled()
  expect(signal?.aborted).toBe(true)
  vi.useRealTimers()
  await userEvent.click(await refresh())
  expect(await destination()).toHaveFocus()
  expect(request.mock.calls[2]?.[0]).toBe('/api/v1/adventure')
  await act(async () => {
    late.resolve({ ...revealed, route: { ...revealed.route, destination: 'Владимир' } })
  })
  expect(screen.getByRole('heading', { level: 1 })).toHaveTextContent('Ярославль')
  expect(await screen.findByText(/Войдите в аккаунт/)).toBeVisible()
  expect(methods(request)).toEqual(['GET', 'POST', 'GET', 'GET', 'GET'])
})

it.each([
  [2.55, '2,55'],
  ['90071992547409.91', '90071992547409,91'],
] as const)('показывает копейки без потери точности у цены %s', async (priceRub, expected) => {
  open({ ...one, offers: [{ ...one.offers[0], priceRub }] })
  expect((await screen.findByRole('article')).textContent?.replace(/\s/g, '')).toContain(expected + '₽')
})
