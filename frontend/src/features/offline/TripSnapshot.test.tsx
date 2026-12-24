import { render, screen } from '@testing-library/react'
import userEvent from '@testing-library/user-event'
import { expect, it } from 'vitest'
import { parseAdventure, type Journey } from '@/api/adventure'
import route from '../../../../docs/api/fixtures/mvp/trip.json'
import finished from '../../../../docs/api/fixtures/finished.json'
import { TripSnapshot } from './TripSnapshot'

it('показывает пять остановок и местное время без доступа к будущим историям', () => {
  const adventure = parseAdventure(route.adventure) as Journey
  render(<TripSnapshot trip={{ ...route, adventure, order: undefined }} />)
  expect(screen.getByRole('img', { name: 'Карта маршрута' }).querySelectorAll('circle')).toHaveLength(5)
  expect(screen.getByText(/© OpenStreetMap contributors/)).toBeVisible()
  expect(screen.getByText('Москва · 26.12.2026 в 08:00')).toBeVisible()
  expect(screen.getByText('С 26.12.2026 по 28.12.2026')).toBeVisible()
  expect(screen.getAllByLabelText('История закрыта')).toHaveLength(5)
  expect(screen.queryByRole('button')).toBeNull()
})

it('сохраняет итог с пропусками и открывает историю с заработанной открыткой только для чтения', async () => {
  const user = userEvent.setup()
  const imagePath = 'data:image/svg+xml;base64,PHN2Zy8+'
  const adventure = parseAdventure({
    ...finished, passport: finished.passport.map(card => ({ ...card, imagePath })),
  }) as Journey
  const order = {
    orderId: 'order-01', status: 'complete', totalKopecks: 240267, paidKopecks: 240267,
    balanceKopecks: 240267, refundedKopecks: 0, services: [{
      serviceId: 's1', label: 'Билет', status: 'issued', totalKopecks: 240267, tariff: 'Демо',
    }],
  }
  render(<TripSnapshot trip={{ ...route, adventure, order }} />)
  expect(screen.getByText('Выполнено заданий 2 · Открыток 2')).toBeVisible()
  expect(screen.getByText('Демо · Билет выписан')).toBeVisible()
  expect(screen.getByText('Итого за группу 2 402,67 ₽')).toBeVisible()
  await user.click(screen.getByText('1. Утренний перрон'))
  expect(screen.getByText(finished.route.points[0]!.story)).toBeVisible()
  expect(screen.queryByText('Какого цвета был фонарь?')).toBeNull()
  await user.click(screen.getByRole('button', { name: 'К заданию' }))
  expect(screen.queryByText(finished.route.points[0]!.story)).toBeNull()
  expect(screen.getByText('Какого цвета был фонарь?')).toBeVisible()
  expect(screen.getByText('Верно · Попыток 2')).toBeVisible()
  expect(screen.getByRole('img', { name: 'Утренний перрон' })).toHaveAttribute('src', imagePath)
  expect(screen.queryByRole('radio')).toBeNull()
  expect(screen.queryByText('Проверить ответ')).toBeNull()
})
