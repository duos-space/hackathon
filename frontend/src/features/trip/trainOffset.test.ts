import { expect, it } from 'vitest'
import { routes } from '../../../../backend/internal/catalog/data/demo-v2.json'
import { layout, localGeometry } from './map'
import { trainOffset } from './trainOffset'

it.each(routes)('поезд не перекрывает кнопки $id на экране 1440x720', route => {
  // Размеры карты и поезда на экране презентации.
  const map = { left: 0, top: 0, right: 826, bottom: 320.375 }
  const train = { width: 84.8, height: 84.8 * 65 / 102 }
  const points = route.points.map(({ pointId, coordinates }) => ({ pointId, ...coordinates }))
  const owner = { points, line: [route.origin, ...points] }
  for (const geometry of [owner, localGeometry(route.points)!]) {
    const { start, pins, stops } = layout(geometry, map.right, map.bottom)
    const obstacles = pins.map(({ x, y }) => ({ left: x - 22, top: y - 22, right: x + 22, bottom: y + 22 }))
    obstacles.push({ left: 16, top: 16, right: 139, bottom: 49 }, { left: 610, top: 292, right: 826, bottom: map.bottom })
    for (const [step, { x, y }] of [start, ...stops].entries()) {
      const offset = trainOffset(x, y, train, map, obstacles)
      const left = x + offset.x
      const top = y + offset.y
      expect(left >= 0 && top >= 0 && left + train.width <= map.right && top + train.height <= map.bottom).toBe(true)
      const blocked = obstacles.filter(box => left < box.right && left + train.width > box.left &&
        top < box.bottom && top + train.height > box.top)
      expect(blocked, 'Шаг ' + step).toEqual([])
    }
  }
})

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
