import { fireEvent, render, screen, within } from '@testing-library/react'
import { expect, it, vi } from 'vitest'
import { Postcards } from './Postcards'

const card = { pointId: 't1', title: 'Город за стежком', imagePath: '/postcards/t1.svg' }
const trip = { tripId: 't1', destination: 'Тула', stage: 'travelling', passport: [card] }

it('разделяет награды по поездкам, сохраняет страницы при сбое и повторяет только нужный запрос', async () => {
  const navigate = vi.fn()
  const request = vi.fn()
    .mockResolvedValueOnce(Response.json({ items: [trip], nextCursor: 'a&b' }))
    .mockResolvedValueOnce(Response.json({ items: [{ ...trip, tripId: 't2', stage: 'finished' }] }))
    .mockResolvedValueOnce(new Response(null, { status: 503 }))
    .mockResolvedValueOnce(Response.json({ items: [{ ...trip, tripId: 't/3', orderId: 'Заказ-3' }] }))
  vi.stubGlobal('fetch', request)
  render(<Postcards navigate={navigate} />)
  const current = within(screen.getByRole('region', { name: 'Текущие поездки' }))
  const past = within(screen.getByRole('region', { name: 'Прошедшие поездки' }))
  expect(await past.findByText(card.title)).toBeVisible()
  expect(current.getByRole('presentation')).toHaveAttribute('src', card.imagePath)
  fireEvent.click(current.getByText('Показать еще'))
  expect(await current.findByRole('alert')).toBeVisible()
  expect(current.getByText(card.title)).toBeVisible()
  fireEvent.click(current.getByText('Повторить'))
  fireEvent.click(await current.findByRole('button', { name: /Заказ-3/ }))
  expect(navigate).toHaveBeenCalledWith('/trips/current/t%2F3')
  expect(current.getAllByText(card.title)).toHaveLength(2)
  expect(current.queryByText('Показать еще')).toBeNull()
  expect(request.mock.calls.map(([url]) => url)).toEqual([
    '/api/v1/trips?period=current', '/api/v1/trips?period=past',
    '/api/v1/trips?period=current&cursor=a%26b', '/api/v1/trips?period=current&cursor=a%26b',
  ])
})

it('пропускает поездки без наград, сохраняет пагинацию и не запрашивает внешние картинки', async () => {
  const request = vi.fn()
    .mockResolvedValueOnce(Response.json({ items: [{ tripId: 't0', destination: 'Тула', stage: 'revealed' }], nextCursor: 'c' }))
    .mockResolvedValueOnce(Response.json({ items: [] }))
    .mockResolvedValueOnce(Response.json({ items: [{ ...trip, passport: [{ ...card, imagePath: '//example.org/test' }] }] }))
  vi.stubGlobal('fetch', request)
  render(<Postcards navigate={vi.fn()} />)
  fireEvent.click(await screen.findByText('Показать еще'))
  expect(await screen.findByText(card.title)).toBeVisible()
  expect(screen.queryByRole('presentation')).toBeNull()
  expect(screen.getAllByText('Тула')).toHaveLength(1)
})

it('не показывает повтор одной награды и отменяет запросы после закрытия', async () => {
  const request = vi.fn()
    .mockResolvedValueOnce(Response.json({ items: [{ ...trip, passport: [card, card] }] }))
    .mockReturnValueOnce(new Promise(() => {}))
  vi.stubGlobal('fetch', request)
  const { unmount } = render(<Postcards navigate={vi.fn()} />)
  expect(await screen.findByRole('alert')).toBeVisible()
  expect(screen.queryByText(card.title)).toBeNull()
  unmount()
  expect(request.mock.calls[1]![1].signal.aborted).toBe(true)
})
