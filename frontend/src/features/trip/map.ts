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
  // Подсвечиваем именно пройденную часть серверной линии, включая промежуточные вершины.
  const progress = map.points.map(stop => {
    const index = map.line.findIndex(p => p.lat === stop.lat && p.lon === stop.lon)
    return index >= 0 ? path(map.line.slice(0, index + 1)) : undefined
  })
  return { stops, pins, start, originName: map.originName, labels, progress,
    route: path(map.line), roads: roads.map(path), rivers: rivers.map(path) }
}
