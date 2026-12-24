import type { Geometry } from './tripEvents'

// Допуск в градусах для округленных координат одинаков при любом размере карты.
const tolerance = 1e-7

// Индексы отрезков, на которых поезд последовательно достигает остановок.
export function stopSegments({ line, points }: Geometry): number[] | undefined {
  const segments: number[] = []
  let cursor = 0
  for (const point of points) {
    // Остановки могут делить один отрезок, а обратный путь повторять часть линии.
    let i = Math.floor(cursor)
    for (; i < line.length - 1; i++) {
      const a = line[i]!
      const b = line[i + 1]!
      const dx = b.lon - a.lon
      const dy = b.lat - a.lat
      const lengthSquared = dx * dx + dy * dy
      if (!lengthSquared) continue
      const dot = (point.lon - a.lon) * dx + (point.lat - a.lat) * dy
      const t = Math.max(0, Math.min(1, dot / lengthSquared))
      if (i + t <= cursor) continue
      if (Math.hypot(a.lon + t * dx - point.lon, a.lat + t * dy - point.lat) > tolerance) continue
      cursor = i + t
      segments.push(i)
      break
    }
    if (i === line.length - 1) return
  }
  return segments
}
