import { expect, it } from 'vitest'
import { layout, localGeometry } from './map'
import { routes } from '../../../../backend/internal/catalog/data/demo-v1.json'

it('подсвечивает путь до каждой из пяти остановок на одном отрезке', () => {
  const points = [1, 2, 3, 4, 5].map(i => ({ lat: 55 + i / 10, lon: 38 - i / 10, pointId: String(i) }))
  const map = layout({ points, line: [{ lat: 55, lon: 38 }, points[4]!] }, 360, 352)
  const start = map.route.split(' ')[0]
  expect(map.progress).toEqual(map.stops.map(stop => start + ' ' + stop.x + ',' + stop.y))
})

it('сохраняет промежуточные вершины и не возвращается к первому прохождению той же точки', () => {
  const line = [0, 1, 2, 1, 0].map(lon => ({ lat: 55, lon }))
  const points = [0.5, 1, 1.5, 1, 0].map((lon, i) => ({ lat: 55, lon, pointId: String(i) }))
  const map = layout({ points, line }, 360, 352)
  const vertices = map.route.split(' ')
  expect(map.progress[2]).toBe(vertices.slice(0, 2).join(' ') + ' ' + map.stops[2]!.x + ',' + map.stops[2]!.y)
  expect(map.progress[3]).toBe(vertices.slice(0, 4).join(' '))
  expect(map.progress[4]).toBe(map.route)
})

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
