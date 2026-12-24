type Box = { left: number; top: number; right: number; bottom: number }
type Size = { width: number; height: number }

// Смещение от центра остановки до левого верхнего угла поезда в пикселях.
export function trainOffset(x: number, y: number, { width, height }: Size, map: Box, pins: Box[]) {
  const gap = 2
  const centerLeft = x - width / 2
  const centerTop = y - height / 2
  // Сохраняем видимой точку на линии, даже если кнопка сдвинута или это старт.
  const obstacles = [{ left: x - 8, right: x + 8, top: y - 8, bottom: y + 8 }, ...pins]
  // Ближайшее свободное место может быть у границ двух разных кнопок.
  const columns = [centerLeft, ...obstacles.flatMap(box => [box.left - width - gap, box.right + gap])]
  const rows = [centerTop, ...obstacles.flatMap(box => [box.top - height - gap, box.bottom + gap])]
  let best = { x: -width / 2, y: -height / 2 }
  let distance = Infinity
  for (const left of columns) {
    if (left < map.left || left + width > map.right) continue
    for (const top of rows) {
      if (top < map.top || top + height > map.bottom) continue
      const d = Math.hypot(left - centerLeft, top - centerTop)
      if (d >= distance || obstacles.some(box => left < box.right && left + width > box.left &&
          top < box.bottom && top + height > box.top)) continue
      best = { x: left - x, y: top - y }
      distance = d
    }
  }
  return best
}
