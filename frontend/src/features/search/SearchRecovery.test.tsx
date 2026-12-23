import { render, screen } from '@testing-library/react'
import userEvent from '@testing-library/user-event'
import { afterEach, expect, it, vi } from 'vitest'
import { App } from '@/App'
import { empty, form, journey, newSessionResponse, readResponse } from '@/test/adventure'
import offers from '../../../../docs/api/fixtures/offers-3.json'
import search from '../../../../docs/api/fixtures/search.json'

afterEach(() => window.history.replaceState(null, '', '/'))

async function editOffers(status: number, restored: Response) {
  const user = userEvent.setup()
  const request = vi.fn<typeof fetch>()
    .mockResolvedValueOnce(readResponse(empty))
    .mockResolvedValueOnce(new Response(null, { status }))
    .mockResolvedValueOnce(restored)
  vi.stubGlobal('fetch', request)
  window.history.replaceState(null, '', '/?search')
  render(<App />)
  await user.click(await screen.findByRole('button', { name: 'Изменить условия' }))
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
  expect(JSON.parse(String(request.mock.calls[3]?.[1]?.body))).toEqual(search)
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

it.each([empty, { ...form, revision: 1 }])('не принимает неверный начальный этап новой сессии, случай %#', async next => {
  const { user, request } = await editOffers(503, newSessionResponse(next))
  expect(await screen.findByRole('alert')).toHaveTextContent('Не удалось загрузить поездку')
  expect(screen.queryByLabelText('Бюджет на всех, ₽')).toBeNull()
  request.mockResolvedValueOnce(readResponse(form))
  await user.click(screen.getByRole('button', { name: 'Обновить данные' }))
  expect(await screen.findByLabelText('Бюджет на всех, ₽')).toHaveValue('')
})

it.each([
  [journey('revealed'), 'Направление открыто'],
  [journey('travelling', 3), 'Поездка идет'],
  [journey('finished', 5), 'Поездка завершена'],
] as const)('после 409 переходит на этап из другой вкладки без повтора поиска, случай %#', async (next, title) => {
  const { request } = await editOffers(409, readResponse(next))
  expect(await screen.findByRole('heading', { name: title })).toBeVisible()
  expect(screen.getByText('Ярославль')).toBeVisible()
  expect(screen.queryByRole('alert')).toBeNull()
  expect(screen.queryByRole('button', { name: 'Обновить данные' })).toBeNull()
  expect(screen.queryByRole('button', { name: 'Найти направления' })).toBeNull()
  expect(request.mock.calls.map(([, options]) => options?.method ?? 'GET')).toEqual(['GET', 'PUT', 'GET'])
})

it('при поврежденной метке сохраняет черновик и проверяет ревизию следующего ответа', async () => {
  const { user, request } = await editOffers(503, readResponse(form, 'bad'))
  expect(await screen.findByRole('alert')).toHaveTextContent('Не удалось загрузить поездку')
  request.mockResolvedValueOnce(readResponse(form))
  await user.click(screen.getByRole('button', { name: 'Обновить данные' }))
  expect(await screen.findByRole('alert')).toHaveTextContent('устаревший ответ')
  expect(screen.getByRole('button', { name: 'Найти направления' })).toBeDisabled()
  request.mockResolvedValueOnce(readResponse(empty))
  await user.click(screen.getByRole('button', { name: 'Обновить данные' }))
  expect(screen.getByLabelText('Бюджет на всех, ₽')).toHaveValue(String(empty.search.budgetRub))
  expect(screen.getByRole('button', { name: 'Найти направления' })).toBeEnabled()
})
