import { fireEvent, render, screen, waitFor, within } from '@testing-library/react'
import userEvent from '@testing-library/user-event'
import { expect, it, vi } from 'vitest'
import { App } from '@/App'
import { SearchScreen } from './SearchScreen'
import { demoSearch } from './search'

const form = {
  revision: 0, stage: 'form', position: 0, offers: [], passport: [],
  dictionaries: {
    catalogVersion: 'demo-v1',
    cities: [
      { id: 'vladimir', label: 'Владимир' }, { id: 'kaluga', label: 'Калуга' },
      { id: 'moscow', label: 'Москва' }, { id: 'tula', label: 'Тула' },
      { id: 'yaroslavl', label: 'Ярославль' },
    ],
    originCityIds: ['moscow'],
    transports: [{ id: 'train', label: 'Поезд' }],
    moods: [
      { id: 'discovery', label: 'Открытия' }, { id: 'calm', label: 'Спокойствие' },
      { id: 'festive', label: 'Праздник' },
    ],
  },
}
const empty = { ...form, stage: 'offers', revision: 1, search: { ...demoSearch, budgetRub: 5999 } }
const searchButton = () => screen.getByRole('button', { name: 'Найти направления' })
const budget = () => screen.getByLabelText('Бюджет на всех, ₽')
const duration = () => screen.getByLabelText('Длительность, дней')

function mockServer(state: object = form) {
  const request = vi.fn().mockResolvedValueOnce(Response.json(state))
  vi.stubGlobal('fetch', request)
  return request
}

async function openDemo() {
  const user = userEvent.setup()
  render(<SearchScreen />)
  await user.click(await screen.findByRole('button', { name: 'Заполнить демоанкету' }))
  return user
}

it('открывает поиск из оболочки и показывает подписи актуального каталога', async () => {
  const catalog = { ...form.dictionaries, catalogVersion: 'alt', originCityIds: ['tula'],
    transports: [{ id: 'bus', label: 'Автобус' }], moods: [{ id: 'walk', label: 'Прогулка' }] }
  mockServer({ ...form, dictionaries: catalog })
  window.history.replaceState(null, '', '?search')
  try {
    render(<App />)
    const origin = await screen.findByLabelText('Откуда')
    expect(origin).toHaveValue('tula')
    expect(within(origin).queryByText('Москва')).toBeNull()
    expect(screen.getByLabelText('Транспорт')).toHaveValue('bus')
    expect(screen.getByRole('radio', { name: 'Прогулка' })).toBeVisible()
    expect(screen.queryByText('Заполнить демоанкету')).toBeNull()
  } finally {
    window.history.replaceState(null, '', '/')
  }
})

it('исправляет несколько полей и отправляет точный PUT без двойной записи', async () => {
  const pending = Promise.withResolvers<Response>()
  const request = mockServer().mockReturnValueOnce(pending.promise)
  const user = await openDemo()
  expect(request).toHaveBeenCalledWith('/api/v1/adventure',
    expect.objectContaining({ credentials: 'same-origin', cache: 'no-store' }))
  fireEvent.change(budget(), { target: { value: '0' } })
  fireEvent.change(duration(), { target: { value: '4' } })
  await user.click(searchButton())
  await waitFor(() => expect(duration()).toHaveFocus())
  expect(duration()).toHaveAccessibleDescription(/Сократите поездку/)
  expect(budget()).toHaveAttribute('aria-invalid', 'true')
  expect(request).toHaveBeenCalledTimes(1)
  fireEvent.change(duration(), { target: { value: '3' } })
  fireEvent.change(budget(), { target: { value: '12000' } })
  await user.dblClick(searchButton())
  expect(request).toHaveBeenCalledTimes(2)
  const [url, options] = request.mock.calls[1]!
  expect(url).toBe('/api/v1/adventure/search')
  expect(options).toMatchObject({
    method: 'PUT', credentials: 'same-origin', headers: { 'Content-Type': 'application/json' },
  })
  expect(JSON.parse(options.body)).toEqual({
    revision: 0, originCityId: 'moscow', dateFrom: '2026-12-24', dateTo: '2026-12-26',
    durationDays: 3, budgetRub: 12000, adults: 2, children: 1, maxTravelMinutes: 240,
    transport: 'train', excludedCityIds: ['kaluga'], visitedCityIds: [], mood: 'discovery',
  })
  pending.resolve(Response.json({ ...empty, search: demoSearch, offers: [{}, {}, {}] }))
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
  expect(budget()).toHaveValue('12000')
})

it('не скрывает независимые ошибки при изменении начала поездки', async () => {
  mockServer()
  const user = await openDemo()
  fireEvent.change(duration(), { target: { value: '0' } })
  fireEvent.change(screen.getByLabelText('Конец поездки'), { target: { value: '' } })
  await user.click(searchButton())
  fireEvent.change(screen.getByLabelText('Начало поездки'), { target: { value: '2026-12-23' } })
  expect(duration()).toHaveAttribute('aria-invalid', 'true')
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
  expect(budget()).toHaveValue('12000')
  expect(screen.getByLabelText('Праздник')).toBeChecked()
  await user.keyboard(' ')
  await user.click(searchButton())
  expect(JSON.parse(request.mock.calls[2]![1].body)).toMatchObject({
    revision: 0, mood: 'festive', excludedCityIds: ['vladimir', 'kaluga'],
  })
})

it.each([0, 1, 2])('после перезагрузки с %i вариантами меняет только бюджет и использует свежую ревизию',
  async count => {
    const request = mockServer({ ...empty, offers: Array(count).fill({}) })
      .mockResolvedValueOnce(Response.json({
        ...empty, revision: 2, offers: [{}], search: { ...demoSearch, budgetRub: 6000 },
      }))
    const user = userEvent.setup()
    render(<SearchScreen />)
    await user.click(await screen.findByRole('button', { name: 'Изменить условия' }))
    expect(request).toHaveBeenCalledTimes(1)
    expect(budget()).toHaveValue('5999')
    await user.clear(budget())
    await user.type(budget(), '6000')
    await user.click(searchButton())
    expect(await screen.findByText('Найдено 1 направление')).toBeVisible()
    expect(JSON.parse(request.mock.calls[1]![1].body)).toEqual({ ...demoSearch, budgetRub: 6000, revision: 1 })
  })

it('при потере ответа восстанавливает состояние чтением без повтора записи', async () => {
  const request = mockServer().mockRejectedValueOnce(new TypeError('offline'))
    .mockResolvedValueOnce(Response.json(empty))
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
  mockServer(state).mockResolvedValueOnce(Response.json(form))
  render(<SearchScreen />)
  await screen.findByRole('alert')
  await user.click(screen.getByRole('button', { name: 'Обновить данные' }))
  expect(await screen.findByLabelText('Откуда')).toHaveValue('moscow')
})

it('не подтверждает поиск при пропуске ревизии и сохраняет ввод после чтения исходной версии', async () => {
  const request = mockServer()
    .mockResolvedValueOnce(Response.json({ ...empty, revision: 2 }))
    .mockResolvedValueOnce(Response.json(form))
  const user = await openDemo()
  await user.click(searchButton())
  expect(await screen.findByRole('alert')).toHaveTextContent('Не удалось подтвердить поиск')
  await user.click(screen.getByRole('button', { name: 'Обновить данные' }))
  await waitFor(() => expect(searchButton()).toBeEnabled())
  expect(budget()).toHaveValue('12000')
  expect(request.mock.calls.map(([, options]) => options.method ?? 'GET')).toEqual(['GET', 'PUT', 'GET'])
})

it('после смены каталога в новой сессии не оставляет выбор из прежнего каталога', async () => {
  const dictionaries = { ...form.dictionaries, catalogVersion: 'demo-v2',
    cities: [{ id: 'moscow', label: 'Москва' }] }
  mockServer().mockResolvedValueOnce(new Response(null, { status: 401 }))
    .mockResolvedValueOnce(Response.json({ ...form, dictionaries }))
  const user = await openDemo()
  const excluded = () => screen.getByText('Исключить города', { selector: 'summary' })
  expect(excluded()).toHaveTextContent('1')
  await user.click(searchButton())
  expect(await screen.findByRole('alert')).toHaveTextContent('Сессия завершилась')
  await user.click(screen.getByRole('button', { name: 'Обновить данные' }))
  await waitFor(() => expect(searchButton()).toBeEnabled())
  expect(excluded()).not.toHaveTextContent('1')
  expect(screen.queryByText('Заполнить демоанкету')).toBeNull()
})

it('при конфликте загружает новые условия и не повторяет поиск автоматически', async () => {
  const request = mockServer(empty)
    .mockResolvedValueOnce(new Response(null, { status: 409 }))
    .mockResolvedValueOnce(Response.json({ ...empty, revision: 2, offers: [{}],
      search: { ...demoSearch, budgetRub: 6000 } }))
  const user = userEvent.setup()
  render(<SearchScreen />)
  await user.click(await screen.findByRole('button', { name: 'Изменить условия' }))
  await user.click(searchButton())
  await user.click(await screen.findByRole('button', { name: 'Обновить данные' }))
  expect(await screen.findByText('Найдено 1 направление')).toBeVisible()
  await user.click(screen.getByRole('button', { name: 'Изменить условия' }))
  expect(budget()).toHaveValue('6000')
  expect(request).toHaveBeenCalledTimes(3)
})
