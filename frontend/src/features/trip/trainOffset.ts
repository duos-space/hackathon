type Box = { left: number; top: number; right: number; bottom: number }
type Size = { width: number; height: number }

// Смещение от центра остановки до левого верхнего угла поезда в пикселях.
export function trainOffset(x: number, y: number, { width, height }: Size, map: Box, pins: Box[]) {
  const gap = 2
  const pin = pins[0]!
  const dx = (pin.right - pin.left + width) / 2 + gap
  const dy = (pin.bottom - pin.top + height) / 2 + gap
  const candidates = [
    [0, -dy], [dx, 0], [-dx, 0], [0, dy],
    [dx, -dy], [-dx, -dy], [dx, dy], [-dx, dy],
  ] as const
  for (const [shiftX, shiftY] of candidates) {
    const left = Math.max(map.left, Math.min(x + shiftX - width / 2, map.right - width))
    const top = Math.max(map.top, Math.min(y + shiftY - height / 2, map.bottom - height))
    if (pins.every(box => left + width <= box.left || left >= box.right ||
        top + height <= box.top || top >= box.bottom)) {
      return { x: left - x, y: top - y }
    }
  }
  return { x: -width / 2, y: -dy - height / 2 }
}
