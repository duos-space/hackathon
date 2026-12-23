import { expect, it } from 'vitest'
import { routes } from '../../../../backend/internal/catalog/data/demo-v2.json'
import { trainOffset } from './trainOffset'

it.each([320, 360, 390])('оставляет открытыми все кнопки на маршрутах демокаталога при ширине %i', viewport => {
  const width = viewport - 22
  const height = width / 1.45
  const map = { left: 0, top: 0, right: width, bottom: height }
  const train = { width: 56, height: 56 * 65 / 102 }
  const badge = { left: 10, top: 10, right: 118, bottom: 36 }
  for (const route of routes) {
    const stops = route.points.map(({ x, y }) => ({
      x: 28.8 + x * (width - 57.6),
      y: 59.2 + y * (height - 85.6),
    }))
    const pins = stops.map(({ x, y }) => ({ left: x - 22, top: y - 22, right: x + 22, bottom: y + 22 }))
    const obstacles = [...pins, badge]
    for (const [i, { x, y }] of stops.entries()) {
      const offset = trainOffset(x, y, train, map, obstacles)
      const left = x + offset.x
      const top = y + offset.y
      const right = left + train.width
      const bottom = top + train.height
      const label = route.id + ' - ' + route.points[i]!.name
      expect(left >= 0 && top >= 0 && right <= width && bottom <= height, label).toBe(true)
      for (const box of obstacles) {
        expect(right <= box.left || left >= box.right || bottom <= box.top || top >= box.bottom, label).toBe(true)
      }
    }
  }
})
