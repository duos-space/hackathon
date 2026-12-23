import type { Coordinate, Geometry } from '@/api/tripEvents'
import { places, rivers, roads } from './osm.json'

type Point = { x: number; y: number }
const byId = new Map(places.map(place => [place.pointId, place]))
const origin = byId.get('start')!

export function localGeometry(stops: { pointId: string }[]): Geometry | undefined {
  const points = []
  for (const { pointId } of stops) {
    const place = byId.get(pointId)
    if (!place) return
    points.push({ ...place, pointId })
  }
  return { points, line: [origin, ...points], originName: origin.name }
}

export function layout(map: Geometry, width: number, height: number) {
  // Равнопромежуточная проекция с общей шкалой для линии, подложки и остановок.
  const bounds = [...map.line, ...map.points]
  const west = Math.min(...bounds.map(p => p.lon))
  const east = Math.max(...bounds.map(p => p.lon))
  const north = Math.max(...bounds.map(p => p.lat))
  const south = Math.min(...bounds.map(p => p.lat))
  const center = { lat: (north + south) / 2, lon: (west + east) / 2 }
  const ratio = Math.cos(center.lat * Math.PI / 180)
  const scale = Math.min((width - 92) / Math.max(.001, (east - west) * ratio),
    (height - 124) / Math.max(.001, north - south))
  const project = ({ lat, lon }: Coordinate) => ({
    x: width / 2 + (lon - center.lon) * ratio * scale,
    y: height / 2 + 12 + (center.lat - lat) * scale,
  })
  const path = (line: Coordinate[]) => line.map(project).map(p => p.x + ',' + p.y).join(' ')
  const stops = map.points.map(project)
  const start = project(map.line[0]!)
  const pins: Point[] = []
  // У близких остановок сдвигаем только кнопку, сохраняя привязку к линии.
  for (const stop of stops) {
    const offsets = [[0, 0], [46, 0], [-46, 0], [0, -46], [0, 46],
      [46, -46], [-46, -46], [46, 46], [-46, 46]] as const
    const pin = offsets.map(([dx, dy]) => ({ x: stop.x + dx, y: stop.y + dy }))
      .find(({ x, y }) => x >= 22 && x <= width - 22 && y >= 64 && y <= height - 50 &&
        pins.every(p => Math.abs(p.x - x) >= 44 || Math.abs(p.y - y) >= 44))
    pins.push(pin ?? stop)
  }
  const labels: (Point & { name: string })[] = []
  for (const place of places) {
    if (place.pointId) continue
    const { x, y } = project(place)
    const radius = place.name.length * 3.7 + 8
    if (x < radius || width - x < radius || y < 55 || height - y < 38 ||
        [...pins, ...stops, start].some(p => Math.abs(p.x - x) < radius + 30 && Math.abs(p.y - y) < 62) ||
        labels.some(p => Math.abs(p.x - x) < radius + p.name.length * 4 && Math.abs(p.y - y) < 32)) continue
    labels.push({ x, y, name: place.name })
  }
  // На обратном пути та же точка может встретиться снова. Ищем только вперед
  // от предыдущей остановки, включая остаток ее отрезка.
  const line = map.line.map(project)
  let cursor = 0
  const progress = stops.map((stop, index) => {
    for (let i = Math.floor(cursor); i < line.length - 1; i++) {
      const a = line[i]!
      const b = line[i + 1]!
      const dx = b.x - a.x
      const dy = b.y - a.y
      if (!dx && !dy) continue
      const t = Math.abs(dx) > Math.abs(dy) ? (stop.x - a.x) / dx : (stop.y - a.y) / dy
      if (t < 0 || t > 1 || i + t < cursor) continue
      // Учитываем погрешность проекции в пикселях.
      if (Math.hypot(a.x + t * dx - stop.x, a.y + t * dy - stop.y) > 1e-6) continue
      cursor = i + t
      const prefix = map.line.slice(0, i + 1)
      return path(t === 0 ? prefix : [...prefix, map.points[index]!])
    }
    return undefined
  })
  return { stops, pins, start, originName: map.originName, labels, progress,
    route: path(map.line), roads: roads.map(path), rivers: rivers.map(path) }
}
