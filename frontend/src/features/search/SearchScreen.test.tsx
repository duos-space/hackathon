import { guestFetch } from '@/test/guest'
import { fireEvent, render, screen, waitFor, within } from '@testing-library/react'
import userEvent from '@testing-library/user-event'
import { beforeEach, expect, it, vi } from 'vitest'
import { App } from '@/App'
import { empty, form, generation, newSessionResponse, offer, readResponse } from '@/test/adventure'
import initialForm from '../../../../docs/api/fixtures/form.json'
import demoRequest from '../../../../docs/api/fixtures/search.json'
import demoResult from '../../../../docs/api/fixtures/offers-3.json'
import { demoSearch } from './search'

beforeEach(() => {
  window.history.replaceState(null, '', '/?search')
  return () => window.history.replaceState(null, '', '/')
})

const searchButton = () => screen.getByRole('button', { name: 'Найти направления' })
const budget = () => screen.getByLabelText('Бюджет на всех, ₽')
const start = () => screen.getByLabelText('Начало поездки')
const end = () => screen.getByLabelText('Конец поездки')
const duration = () => screen.getByLabelText('Длительность, дней')

function mockServer(state: object = form) {
  const request = vi.fn().mockResolvedValueOnce(readResponse(state))
  guestFetch(request)
  return request
}

async function openDemo() {
  const user = userEvent.setup()
  render(<App />)
  await user.click(await screen.findByRole('button', { name: 'Заполнить демоанкету' }))
  return user
}

it('после заполнения демоанкеты переводит фокус к поиску и позволяет исправить данные', async () => {
  const request = mockServer(initialForm).mockResolvedValueOnce(Response.json(demoResult))
  const user = await openDemo()
  expect(searchButton()).toHaveFocus()
  expect(searchButton()).toHaveAccessibleDescription(/Анкета заполнена/)
  expect(request).toHaveBeenCalledTimes(1)
  await user.clear(budget())
  await user.type(budget(), '8000')
  expect(budget()).toHaveFocus()
  expect(searchButton()).not.toHaveAccessibleDescription()
  await user.click(screen.getByRole('button', { name: 'Заполнить демоанкету' }))
  expect(searchButton()).toHaveFocus()
  expect(budget()).toHaveValue(String(demoRequest.budgetRub))
  await user.keyboard('{Enter}')
  expect(await screen.findByText('Найдено 3 направления')).toBeVisible()
  expect(request).toHaveBeenCalledTimes(2)
})

it('позволяет заполнить и отправить анкету вручную для каталога без демоанкеты', async () => {
  const catalog = { ...form.dictionaries, catalogVersion: 'alt', originCityIds: ['tula'],
    transports: [{ id: 'bus', label: 'Автобус' }], moods: [{ id: 'walk', label: 'Прогулка' }] }
  const request = mockServer({ ...form, dictionaries: catalog })
  const user = userEvent.setup()
  render(<App />)
  const origin = await screen.findByLabelText('Откуда')
  expect(origin).toHaveValue('tula')
  expect(within(origin).queryByText('Москва')).toBeNull()
  expect(screen.getByLabelText('Транспорт')).toHaveValue('bus')
  expect(screen.getByRole('radio', { name: 'Прогулка' })).toBeVisible()
  expect(screen.queryByText('Заполнить демоанкету')).toBeNull()
  fireEvent.change(screen.getByLabelText('Начало поездки'), { target: { value: '2026-12-24' } })
  fireEvent.change(screen.getByLabelText('Конец поездки'), { target: { value: '2026-12-24' } })
  await user.type(budget(), '5000')
  expect(screen.queryByLabelText('В одну сторону, мин')).toBeNull()
  await user.click(screen.getByRole('radio', { name: 'Прогулка' }))
  const search = {
    originCityId: 'tula', transport: 'bus', mood: 'walk', durationDays: 1,
    dateFrom: '2026-12-24', dateTo: '2026-12-24', budgetRub: 5000, maxTravelMinutes: Number.MAX_SAFE_INTEGER,
    adults: 1, children: 0, excludedCityIds: [], visitedCityIds: [],
  }
  request.mockResolvedValueOnce(Response.json({ ...empty, dictionaries: catalog, search }))
  await user.click(searchButton())
  expect(await screen.findByText('Подходящих направлений пока нет')).toBeVisible()
  expect(JSON.parse(request.mock.calls[1]![1].body)).toEqual({ ...search, revision: 0 })
})

it('пересчитывает дни по обеим датам и не отправляет обратный интервал', async () => {
  const request = mockServer()
  const user = await openDemo()
  expect(duration()).toHaveAttribute('readonly')
  expect(duration()).toHaveValue('3')
  expect(start()).toHaveAttribute('max', demoRequest.dateTo)
  expect(end()).toHaveAttribute('min', demoRequest.dateFrom)
  fireEvent.change(end(), { target: { value: demoRequest.dateFrom } })
  expect(start()).toHaveAttribute('max', demoRequest.dateFrom)
  expect(duration()).toHaveValue('1')
  fireEvent.change(start(), { target: { value: '2026-12-25' } })
  expect(end()).toHaveAttribute('min', '2026-12-25')
  expect(duration()).toHaveValue('2')
  fireEvent.change(start(), { target: { value: '2026-12-29' } })
  expect(start()).toBeInvalid()
  expect(duration()).toHaveValue('')
  await user.click(searchButton())
  expect(request).toHaveBeenCalledTimes(1)
  fireEvent.change(start(), { target: { value: '' } })
  expect(duration()).toHaveValue('')
  await user.click(screen.getByRole('button', { name: 'Заполнить демоанкету' }))
  expect(duration()).toHaveValue('3')
  expect(start()).toHaveAttribute('max', demoRequest.dateTo)
})

it('позволяет снять настроение, отправляет пересчитанные дни и восстанавливает выбор', async () => {
  const search = { ...demoSearch, dateTo: demoSearch.dateFrom, durationDays: 1, mood: '' }
  const request = mockServer().mockResolvedValueOnce(Response.json({ ...empty, search }))
  const user = await openDemo()
  expect(screen.getByLabelText('Открытия')).not.toBeRequired()
  await user.click(screen.getByLabelText('Без предпочтений'))
  fireEvent.change(end(), { target: { value: search.dateTo } })
  await user.click(searchButton())
  await user.click(await screen.findByRole('button', { name: 'Изменить условия' }))
  expect(JSON.parse(request.mock.calls[1]![1].body)).toEqual({ ...search, revision: 0 })
  expect(screen.getByLabelText('Без предпочтений')).toBeChecked()
  expect(duration()).toHaveValue('1')
})

it('исправляет несколько полей и отправляет точный PUT без двойной записи', async () => {
  const pending = Promise.withResolvers<Response>()
  const request = mockServer(initialForm).mockReturnValueOnce(pending.promise)
  const user = await openDemo()
  expect(request).toHaveBeenCalledWith('/api/v1/adventure',
    expect.objectContaining({ credentials: 'same-origin', cache: 'no-store' }))
  fireEvent.change(budget(), { target: { value: '0' } })
  fireEvent.change(end(), { target: { value: '2026-12-25' } })
  await user.click(searchButton())
  await waitFor(() => expect(end()).toHaveFocus())
  expect(end()).toHaveAccessibleDescription(/раньше начала/)
  expect(budget()).toHaveAttribute('aria-invalid', 'true')
  expect(request).toHaveBeenCalledTimes(1)
  fireEvent.change(end(), { target: { value: demoRequest.dateTo } })
  fireEvent.change(budget(), { target: { value: String(demoRequest.budgetRub) } })
  await user.dblClick(searchButton())
  expect(request).toHaveBeenCalledTimes(2)
  const [url, options] = request.mock.calls[1]!
  expect(url).toBe('/api/v1/adventure/search')
  expect(options).toMatchObject({
    method: 'PUT', credentials: 'same-origin', headers: { 'Content-Type': 'application/json', 'X-Adventure-Generation': generation },
  })
  expect(JSON.parse(options.body)).toEqual({ ...demoRequest, maxTravelMinutes: Number.MAX_SAFE_INTEGER })
  expect(demoResult.dictionaries.catalogVersion).toBe(initialForm.dictionaries.catalogVersion)
  for (const offer of demoResult.offers) {
    expect(offer.priceRub).toBeLessThanOrEqual(demoRequest.budgetRub)
    expect(offer.travelMinutes).toBeLessThanOrEqual(demoRequest.maxTravelMinutes)
  }
  pending.resolve(Response.json(demoResult))
  expect(await screen.findByText('Найдено 3 направления')).toBeVisible()
})

it('по Enter отправляет анкету и переводит фокус на поле с ошибкой 422', async () => {
  const message = 'Длительность поездки превышает выбранный период.'
  mockServer().mockResolvedValueOnce(Response.json({
    code: 'validation_error', message: 'Исправьте параметры поездки.', fields: { durationDays: message },
  }, { status: 422 }))
  const user = await openDemo()
  await user.click(budget())
  await user.keyboard('{Enter}')
  await waitFor(() => expect(duration()).toHaveFocus())
  expect(duration()).toHaveAccessibleDescription(message)
  expect(budget()).toHaveValue(String(demoRequest.budgetRub))
})

it('не скрывает независимые ошибки при изменении начала поездки', async () => {
  mockServer()
  const user = await openDemo()
  fireEvent.change(budget(), { target: { value: '0' } })
  fireEvent.change(screen.getByLabelText('Конец поездки'), { target: { value: '' } })
  await user.click(searchButton())
  fireEvent.change(screen.getByLabelText('Начало поездки'), { target: { value: '2026-12-23' } })
  expect(budget()).toHaveAttribute('aria-invalid', 'true')
  expect(screen.getByLabelText('Конец поездки')).toHaveAttribute('aria-invalid', 'true')
})

it('отображает 422 у полей, раскрывает выбор городов и сохраняет черновик', async () => {
  const request = mockServer().mockResolvedValueOnce(Response.json({
    code: 'validation_error', message: 'Исправьте параметры поездки.',
    fields: { excludedCityIds: 'Измените список исключений.', body: 'Проверьте ограничения.' },
  }, { status: 422 })).mockResolvedValueOnce(Response.json(empty))
  const user = await openDemo()
  await user.click(screen.getByLabelText('Праздник'))
  await user.click(searchButton())
  const excluded = screen.getByRole('group', { name: 'Исключить города' })
  const first = within(excluded).getByLabelText('Владимир')
  await waitFor(() => expect(first).toHaveFocus())
  expect(first).toHaveAccessibleDescription('Измените список исключений.')
  expect(screen.getByRole('alert')).toHaveTextContent('Проверьте ограничения.')
  expect(budget()).toHaveValue(String(demoRequest.budgetRub))
  expect(screen.getByLabelText('Праздник')).toBeChecked()
  await user.keyboard(' ')
  await user.click(searchButton())
  expect(JSON.parse(request.mock.calls[2]![1].body)).toMatchObject({
    revision: 0, mood: 'festive', excludedCityIds: ['vladimir', 'kaluga'],
  })
})

it.each([0, 1, 2])('восстанавливает %i вариантов старой анкеты и отправляет новые условия без лимита времени',
  async count => {
    const request = mockServer({
      ...empty, search: { ...empty.search, maxTravelMinutes: 240 },
      offers: Array.from({ length: count }, (_, i) => offer(i)),
    })
      .mockResolvedValueOnce(Response.json({
        ...empty, revision: 2, offers: [offer(1)], search: { ...demoSearch, budgetRub: 6000 },
      }))
    const user = userEvent.setup()
    render(<App />)
    await user.click(await screen.findByRole('button', { name: 'Изменить условия' }))
    expect(request).toHaveBeenCalledTimes(1)
    expect(budget()).toHaveValue('5999')
    expect(screen.queryByLabelText('В одну сторону, мин')).toBeNull()
    await user.clear(budget())
    await user.type(budget(), '6000')
    await user.click(searchButton())
    expect(await screen.findByText('Найдено 1 направление')).toBeVisible()
    expect(JSON.parse(request.mock.calls[1]![1].body)).toEqual({
      ...demoSearch, budgetRub: 6000, revision: 1, maxTravelMinutes: Number.MAX_SAFE_INTEGER,
    })
  })

it('при потере ответа восстанавливает состояние чтением без повтора записи', async () => {
  const request = mockServer().mockRejectedValueOnce(new TypeError('offline'))
    .mockResolvedValueOnce(readResponse(empty))
  const user = await openDemo()
  await user.click(searchButton())
  expect(searchButton()).toBeDisabled()
  await user.click(await screen.findByRole('button', { name: 'Обновить данные' }))
  expect(await screen.findByText('Подходящих направлений пока нет')).toBeVisible()
  expect(request.mock.calls.map(([, options]) => options.method ?? 'GET')).toEqual(['GET', 'PUT', 'GET'])
})

it.each([
  { ...form, dictionaries: { ...form.dictionaries, originCityIds: [] } },
  { ...form, dictionaries: { ...form.dictionaries, originCityIds: ['moscow', 'moscow'] } },
  { ...empty, search: { ...empty.search, visitedCityIds: null } },
  { ...empty, search: { ...empty.search, visitedCityIds: ['tula', 'tula'] } },
  { ...empty, search: { ...empty.search, dateFrom: '2026-02-30' } },
  { ...empty, search: { ...empty.search, durationDays: 4 } },
])('дает перечитать данные после некорректного ответа $stage, случай №%#', async state => {
  const user = userEvent.setup()
  mockServer(state).mockResolvedValueOnce(readResponse(form))
  render(<App />)
  await screen.findByRole('alert')
  await user.click(screen.getByRole('button', { name: 'Обновить данные' }))
  expect(await screen.findByLabelText('Откуда')).toHaveValue('moscow')
})

it('не подтверждает поиск при пропуске ревизии и сохраняет ввод после чтения исходной версии', async () => {
  const request = mockServer()
    .mockResolvedValueOnce(Response.json({ ...empty, revision: 2 }))
    .mockResolvedValueOnce(readResponse(form))
  const user = await openDemo()
  await user.click(searchButton())
  expect(await screen.findByRole('alert')).toHaveTextContent('Не удалось подтвердить поиск')
  await user.click(screen.getByRole('button', { name: 'Обновить данные' }))
  await waitFor(() => expect(searchButton()).toBeEnabled())
  expect(budget()).toHaveValue(String(demoRequest.budgetRub))
  expect(request.mock.calls.map(([, options]) => options.method ?? 'GET')).toEqual(['GET', 'PUT', 'GET'])
})

it('после 503 сохраняет черновик при той же ревизии и очищает его при замене сессии', async () => {
  const request = mockServer()
    .mockResolvedValueOnce(new Response(null, { status: 503 }))
    .mockResolvedValueOnce(readResponse(form))
    .mockResolvedValueOnce(new Response(null, { status: 503 }))
    .mockResolvedValueOnce(newSessionResponse())
  const user = await openDemo()
  await user.clear(budget())
  await user.type(budget(), '8000')
  for (const expected of ['8000', '']) {
    await user.click(searchButton())
    await user.click(await screen.findByRole('button', { name: 'Обновить данные' }))
    await waitFor(() => expect(searchButton()).toBeEnabled())
    expect(budget()).toHaveValue(expected)
  }
  expect(request.mock.calls.map(([, options]) => options.method ?? 'GET')).toEqual(['GET', 'PUT', 'GET', 'PUT', 'GET'])
})

it('после смены каталога в новой сессии не оставляет выбор из прежнего каталога', async () => {
  const dictionaries = { ...form.dictionaries, catalogVersion: 'next',
    cities: [{ id: 'moscow', label: 'Москва' }] }
  mockServer().mockResolvedValueOnce(new Response(null, { status: 401 }))
    .mockResolvedValueOnce(readResponse({ ...form, dictionaries }))
  const user = await openDemo()
  const excluded = () => screen.getByText('Исключить города', { selector: 'summary' })
  expect(excluded()).toHaveTextContent('1')
  await user.click(searchButton())
  expect(await screen.findByRole('alert')).toHaveTextContent('Не удалось подтвердить сессию. Обновите данные.')
  await user.click(screen.getByRole('button', { name: 'Обновить данные' }))
  await waitFor(() => expect(searchButton()).toBeEnabled())
  expect(excluded()).not.toHaveTextContent('1')
  expect(screen.queryByText('Заполнить демоанкету')).toBeNull()
})

it('при конфликте загружает новые условия и не повторяет поиск автоматически', async () => {
  const request = mockServer(empty)
    .mockResolvedValueOnce(new Response(null, { status: 409 }))
    .mockResolvedValueOnce(readResponse({ ...empty, revision: 2, offers: [offer(1)],
      search: { ...demoSearch, budgetRub: 6000 } }))
  const user = userEvent.setup()
  render(<App />)
  await user.click(await screen.findByRole('button', { name: 'Изменить условия' }))
  await user.click(searchButton())
  await user.click(await screen.findByRole('button', { name: 'Обновить данные' }))
  expect(await screen.findByText('Найдено 1 направление')).toBeVisible()
  await user.click(screen.getByRole('button', { name: 'Изменить условия' }))
  expect(budget()).toHaveValue('6000')
  expect(request).toHaveBeenCalledTimes(3)
})
