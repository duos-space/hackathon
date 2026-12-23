import { expect, it } from 'vitest'
import { layout, localGeometry } from './map'
import { routes } from '../../../../backend/internal/catalog/data/demo-v1.json'

it.each(routes)('совмещает остановки $id с данными OSM на телефоне и компьютере', ({ points }) => {
  const geometry = localGeometry(points)!
  expect(geometry.line[0]).toMatchObject({ name: 'Москва' })
  expect(geometry.points.map(({ pointId }) => pointId)).toEqual(points.map(p => p.pointId))
  expect(geometry.points.map(p => 'name' in p && p.name)).toEqual(points.map(p => p.name))
  for (const [width, height] of [[298, 352], [368, 352], [820, 390]] as const) {
    const map = layout(geometry, width, height)
    expect(map.progress[4]).toEqual(map.route)
    for (const [i, pin] of map.pins.entries()) {
      const stop = map.stops[i]!
      expect(map.progress[i]?.endsWith(stop.x + ',' + stop.y)).toBe(true)
      expect(pin.x).toBeGreaterThanOrEqual(22)
      expect(pin.x).toBeLessThanOrEqual(width - 22)
      expect(pin.y).toBeGreaterThanOrEqual(22)
      expect(pin.y).toBeLessThanOrEqual(height - 22)
      for (const p of map.pins.slice(0, i)) {
        expect(Math.max(Math.abs(pin.x - p.x), Math.abs(pin.y - p.y))).toBeGreaterThanOrEqual(44)
      }
    }
  }
})
