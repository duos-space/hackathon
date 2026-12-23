import { render, screen } from '@testing-library/react'
import userEvent from '@testing-library/user-event'
import { afterEach, expect, it, vi } from 'vitest'
import { App } from '@/App'
import { empty, form, journey, offer } from '@/test/adventure'
import { demoSearch } from './search'

afterEach(() => window.history.replaceState(null, '', '/'))

async function editOffers(status: number, restored: object) {
  const user = userEvent.setup()
  const request = vi.fn<typeof fetch>()
    .mockResolvedValueOnce(Response.json(empty))
    .mockResolvedValueOnce(new Response(null, { status }))
    .mockResolvedValueOnce(Response.json(restored))
  vi.stubGlobal('fetch', request)
  window.history.replaceState(null, '', '/?search')
  render(<App />)
  await user.click(await screen.findByRole('button', { name: 'Изменить условия' }))
  await user.click(screen.getByRole('button', { name: 'Найти направления' }))
  await user.click(await screen.findByRole('button', { name: 'Обновить данные' }))
  return { user, request }
}

it('после 401 показывает новую выдачу даже при совпадении ревизии со старой', async () => {
  const { user, request } = await editOffers(401, form)
  request.mockResolvedValueOnce(Response.json({
    ...empty, revision: 1, search: demoSearch, offers: [offer(1), offer(2), offer(3)],
  }))
  expect(await screen.findByLabelText('Бюджет на всех, ₽')).toHaveValue('')
  await user.click(screen.getByRole('button', { name: 'Заполнить демоанкету' }))
  await user.click(screen.getByRole('button', { name: 'Найти направления' }))
  expect(await screen.findByRole('heading', { name: 'Найдено 3 направления' })).toBeVisible()
  expect(screen.queryByRole('button', { name: 'Найти направления' })).toBeNull()
  expect(request.mock.calls.map(([, options]) => options?.method ?? 'GET')).toEqual(['GET', 'PUT', 'GET', 'PUT'])
  expect(JSON.parse(String(request.mock.calls[3]?.[1]?.body))).toEqual({ ...demoSearch, revision: 0 })
})

it.each([
  [journey('revealed'), 'Направление открыто'],
  [journey('travelling', 3), 'Поездка идет'],
  [journey('finished', 5), 'Поездка завершена'],
] as const)('после 409 переходит на этап из другой вкладки без повтора поиска, случай %#', async (next, title) => {
  const { request } = await editOffers(409, next)
  expect(await screen.findByRole('heading', { name: title })).toBeVisible()
  expect(screen.getByText('Ярославль')).toBeVisible()
  expect(screen.queryByRole('alert')).toBeNull()
  expect(screen.queryByRole('button', { name: 'Обновить данные' })).toBeNull()
  expect(screen.queryByRole('button', { name: 'Найти направления' })).toBeNull()
  expect(request.mock.calls.map(([, options]) => options?.method ?? 'GET')).toEqual(['GET', 'PUT', 'GET'])
})
