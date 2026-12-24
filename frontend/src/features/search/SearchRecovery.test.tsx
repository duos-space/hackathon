import { guestFetch } from '@/test/guest'
import { act, render, screen, within } from '@testing-library/react'
import { BroadcastChannel } from 'node:worker_threads'
import userEvent from '@testing-library/user-event'
import { afterEach, expect, it, vi } from 'vitest'
import { App } from '@/App'
import { createAdventureClient } from '@/api/client'
import { empty, form, generation, journey, newSessionResponse, readResponse } from '@/test/adventure'
import single from '../../../../docs/api/fixtures/offers-1.json'
import offers from '../../../../docs/api/fixtures/offers-3.json'
import search from '../../../../docs/api/fixtures/search.json'
import itinerary from '../../../../docs/api/fixtures/mvp/itinerary.json'

afterEach(() => window.history.replaceState(null, '', '/'))

it('смена сессии закрывает открытое подтверждение и исключает сброс новой выдачи', async () => {
  vi.stubGlobal('BroadcastChannel', BroadcastChannel)
  const user = userEvent.setup()
  const other = createAdventureClient()
  const request = vi.fn<typeof fetch>()
    .mockResolvedValueOnce(readResponse(empty))
    .mockResolvedValueOnce(newSessionResponse())
    .mockResolvedValueOnce(readResponse({ ...single, revision: 1 }, 'b'.repeat(43)))
  guestFetch(request)
  window.history.replaceState(null, '', '/?search')
  render(<App />)
  try {
    await user.click(await screen.findByRole('button', { name: 'Начать заново' }))
    const confirm = within(screen.getByRole('alertdialog')).getByRole('button', { name: 'Начать заново' })
    await act(async () => { await other.load() })
    expect(await screen.findByRole('alert')).toHaveTextContent('другой вкладке')
    expect(confirm).not.toBeInTheDocument()
    expect(screen.queryByText('Подходящих направлений пока нет')).toBeNull()
    await user.click(screen.getByRole('button', { name: 'Обновить данные' }))
    expect(await screen.findByRole('heading', { name: 'Найдено 1 направление' })).toBeVisible()
    expect(request.mock.calls.map(([, options]) => options?.method ?? 'GET')).toEqual(['GET', 'GET', 'GET'])
  } finally {
    other.dispose()
  }
})

it('на выдаче отмена не отправляет команду, подтверждение отправляет поколение и ревизию снимка', async () => {
  const user = userEvent.setup()
  const request = vi.fn<typeof fetch>()
    .mockResolvedValueOnce(readResponse(empty))
    .mockResolvedValueOnce(Response.json({ ...form, revision: empty.revision + 1 }))
  guestFetch(request)
  window.history.replaceState(null, '', '/?search')
  render(<App />)
  const reset = await screen.findByRole('button', { name: 'Начать заново' })
  await user.click(reset)
  expect(screen.getByRole('button', { name: 'Отмена' })).toHaveFocus()
  await user.keyboard('{Escape}')
  expect(request).toHaveBeenCalledTimes(1)
  await user.click(reset)
  await user.click(within(screen.getByRole('alertdialog')).getByRole('button', { name: 'Начать заново' }))
  expect(await screen.findByLabelText('Бюджет на всех, ₽')).toHaveValue('')
  expect(request).toHaveBeenCalledTimes(2)
  expect(request.mock.calls[1]).toMatchObject(['/api/v1/adventure/restart', {
    method: 'POST', body: JSON.stringify({ revision: empty.revision }),
    headers: { 'X-Adventure-Generation': generation },
  }])
})

async function editOffers(status: number, restored: Response, budget?: string) {
  const user = userEvent.setup()
  const confirmed = restored.clone()
  const request = vi.fn<typeof fetch>()
    .mockResolvedValueOnce(readResponse(empty))
    .mockResolvedValueOnce(new Response(null, { status }))
    .mockResolvedValueOnce(restored)
    .mockImplementation(async url => {
      if (url === '/api/v1/adventure/itinerary?revision=2') return Response.json(itinerary)
      if (url === '/api/v1/session') return Response.json({ code: 'login_required' }, { status: 401 })
      if (url === '/api/v1/adventure') return confirmed
      throw new Error('Неожиданный запрос ' + url)
    })
  guestFetch(request)
  window.history.replaceState(null, '', '/?search')
  render(<App />)
  await user.click(await screen.findByRole('button', { name: 'Изменить условия' }))
  if (budget) {
    const input = screen.getByLabelText('Бюджет на всех, ₽')
    await user.clear(input)
    await user.type(input, budget)
  }
  // Профиль уже проверен. Дальнейшие запросы сессии относятся к восстановлению игры.
  vi.stubGlobal('fetch', request)
  await user.click(screen.getByRole('button', { name: 'Найти направления' }))
  await user.click(await screen.findByRole('button', { name: 'Обновить данные' }))
  return { user, request }
}

it.each([401, 503])('после %i и смены сессии начинает с нуля и показывает новую выдачу', async status => {
  const { user, request } = await editOffers(status, status === 401 ? readResponse(form) : newSessionResponse())
  request.mockResolvedValueOnce(Response.json(offers))
  expect(await screen.findByLabelText('Бюджет на всех, ₽')).toHaveValue('')
  expect(screen.queryByRole('alert')).toBeNull()
  expect(request).toHaveBeenCalledTimes(3)
  await user.click(screen.getByRole('button', { name: 'Заполнить демоанкету' }))
  await user.click(screen.getByRole('button', { name: 'Найти направления' }))
  expect(await screen.findByRole('heading', { name: 'Найдено 3 направления' })).toBeVisible()
  expect(screen.queryByRole('button', { name: 'Найти направления' })).toBeNull()
  expect(request.mock.calls.map(([, options]) => options?.method ?? 'GET')).toEqual(['GET', 'PUT', 'GET', 'PUT'])
  expect(JSON.parse(String(request.mock.calls[3]?.[1]?.body))).toEqual({
    ...search, maxTravelMinutes: Number.MAX_SAFE_INTEGER,
  })
})

it.each([false, true])('после 503 и поврежденной метки сбрасывает ввод только при явном создании сессии (created=%s)', async created => {
  const damaged = readResponse(form, 'broken')
  if (created) damaged.headers.set('X-Adventure-Session-Created', 'true')
  const { user, request } = await editOffers(503, damaged, '9000')
  expect(await screen.findByRole('alert')).toHaveTextContent('Не удалось загрузить поездку')
  if (created) {
    expect(screen.queryByLabelText('Бюджет на всех, ₽')).toBeNull()
  } else {
    expect(screen.getByRole('button', { name: 'Найти направления' })).toBeDisabled()
  }
  request.mockResolvedValueOnce(readResponse(empty))
  await user.click(screen.getByRole('button', { name: 'Обновить данные' }))
  if (created) await user.click(await screen.findByRole('button', { name: 'Изменить условия' }))
  expect(screen.getByLabelText('Бюджет на всех, ₽')).toHaveValue(created ? '5999' : '9000')
  expect(request.mock.calls.map(([, options]) => options?.method ?? 'GET')).toEqual(['GET', 'PUT', 'GET', 'GET'])
})

it('после 503 отклоняет меньшую ревизию без признака новой сессии и сохраняет ввод', async () => {
  const { user, request } = await editOffers(503, readResponse(form))
  expect(await screen.findByRole('alert')).toHaveTextContent('устаревший ответ')
  expect(screen.getByRole('button', { name: 'Найти направления' })).toBeDisabled()
  request.mockResolvedValueOnce(readResponse(empty))
  await user.click(screen.getByRole('button', { name: 'Обновить данные' }))
  expect(screen.getByLabelText('Бюджет на всех, ₽')).toHaveValue(String(empty.search.budgetRub))
  expect(screen.getByRole('button', { name: 'Найти направления' })).toBeEnabled()
  expect(request.mock.calls.map(([, options]) => options?.method ?? 'GET')).toEqual(['GET', 'PUT', 'GET', 'GET'])
})

it('после 503 и поврежденной метки сохраняет измененный бюджет до восстановления сессии', async () => {
  const { user, request } = await editOffers(503, readResponse(empty, 'broken'), '7100')
  expect(await screen.findByRole('alert')).toHaveTextContent('Не удалось загрузить поездку')
  expect(screen.getByRole('button', { name: 'Найти направления' })).toBeDisabled()
  request.mockResolvedValueOnce(readResponse(empty))
  await user.click(screen.getByRole('button', { name: 'Обновить данные' }))
  expect(screen.getByLabelText('Бюджет на всех, ₽')).toHaveValue('7100')
  expect(screen.getByRole('button', { name: 'Найти направления' })).toBeEnabled()
  expect(request.mock.calls.map(([, options]) => options?.method ?? 'GET')).toEqual(['GET', 'PUT', 'GET', 'GET'])
})

it('при явном создании сессии даже с поврежденной меткой удаляет старый черновик', async () => {
  const created = newSessionResponse()
  created.headers.set('X-Adventure-Generation', 'broken')
  const { user, request } = await editOffers(503, created, '7100')
  expect(await screen.findByRole('alert')).toHaveTextContent('Не удалось загрузить поездку')
  expect(screen.queryByLabelText('Бюджет на всех, ₽')).toBeNull()
  request.mockResolvedValueOnce(readResponse(form))
  await user.click(screen.getByRole('button', { name: 'Обновить данные' }))
  expect(await screen.findByLabelText('Бюджет на всех, ₽')).toHaveValue('')
})

it.each([empty, { ...form, revision: 1 }])('не принимает неверный начальный этап новой сессии, случай %#', async next => {
  const { user, request } = await editOffers(503, newSessionResponse(next))
  expect(await screen.findByRole('alert')).toHaveTextContent('Не удалось загрузить поездку')
  expect(screen.queryByLabelText('Бюджет на всех, ₽')).toBeNull()
  request.mockResolvedValueOnce(readResponse(form))
  await user.click(screen.getByRole('button', { name: 'Обновить данные' }))
  expect(await screen.findByLabelText('Бюджет на всех, ₽')).toHaveValue('')
})

it.each([
  [journey('revealed'), 'Ярославль'],
  [journey('travelling', 3), 'Поездка идет'],
  [journey('finished', 5), 'Поездка завершена'],
] as const)('после 409 переходит на этап из другой вкладки без повтора поиска, случай %#', async (next, title) => {
  const { request } = await editOffers(409, readResponse(next))
  expect(await screen.findByRole('heading', { name: title })).toBeVisible()
  expect(screen.getByText('Ярославль')).toBeVisible()
  expect(screen.queryByRole('alert')).toBeNull()
  expect(screen.queryByRole('button', { name: 'Обновить данные' })).toBeNull()
  expect(screen.queryByRole('button', { name: 'Найти направления' })).toBeNull()
  if (next.stage === 'revealed') {
    expect(await screen.findByText(/Войдите в аккаунт/)).toBeVisible()
    expect(request.mock.calls.slice(3).map(([url]) => url)).toEqual(['/api/v1/adventure/itinerary?revision=2', '/api/v1/session'])
  } else {
    expect(request.mock.calls.slice(3).map(([url]) => url)).toEqual(['/api/v1/session', '/api/v1/adventure'])
  }
  expect(request.mock.calls.map(([, options]) => options?.method ?? 'GET')).toEqual(['GET', 'PUT', 'GET', 'GET', 'GET'])
})

it('после 409 заменяет черновик выдачей другой сессии с такой же ревизией', async () => {
  const other = 'b'.repeat(43)
  const { user, request } = await editOffers(409, readResponse({ ...single, revision: empty.revision }, other))
  expect(await screen.findByRole('heading', { name: 'Найдено 1 направление' })).toBeVisible()
  expect(request).toHaveBeenCalledTimes(3)
  expect(request.mock.calls[1]?.[1]?.headers).toMatchObject({ 'X-Adventure-Generation': generation })
  await user.click(screen.getByRole('button', { name: 'Изменить условия' }))
  expect(screen.getByLabelText('Бюджет на всех, ₽')).toHaveValue('6000')
  request.mockResolvedValueOnce(Response.json(single))
  await user.click(screen.getByRole('button', { name: 'Найти направления' }))
  expect(request.mock.calls[3]?.[1]?.headers).toMatchObject({ 'X-Adventure-Generation': other })
})

it('при поврежденной метке сохраняет черновик и проверяет ревизию следующего ответа', async () => {
  const { user, request } = await editOffers(503, readResponse(form, 'bad'), '7100')
  expect(await screen.findByRole('alert')).toHaveTextContent('Не удалось загрузить поездку')
  request.mockResolvedValueOnce(readResponse(form))
  await user.click(screen.getByRole('button', { name: 'Обновить данные' }))
  expect(await screen.findByRole('alert')).toHaveTextContent('устаревший ответ')
  expect(screen.getByRole('button', { name: 'Найти направления' })).toBeDisabled()
  request.mockResolvedValueOnce(readResponse(empty))
  await user.click(screen.getByRole('button', { name: 'Обновить данные' }))
  expect(screen.getByLabelText('Бюджет на всех, ₽')).toHaveValue('7100')
  expect(screen.getByRole('button', { name: 'Найти направления' })).toBeEnabled()
})
