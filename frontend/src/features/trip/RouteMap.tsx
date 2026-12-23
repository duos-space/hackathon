import { useLayoutEffect, useRef, useState } from 'react'
import { Check, LockKeyhole } from 'lucide-react'
import type { Journey } from '@/api/adventure'
import train from './train.svg'
import { trainOffset } from './trainOffset'

type Props = {
  points: Journey['route']['points']
  position: number
  disabled: boolean
  onSelect: (pointId: string, trigger: HTMLElement) => void
}

function place({ x, y }: { x: number; y: number }) {
  return { left: x * 100 + '%', top: y * 100 + '%' }
}

export function RouteMap({ points, position, disabled, onSelect }: Props) {
  const [move, setMove] = useState({ position, animate: false })
  if (position !== move.position) {
    setMove({ position, animate: position === move.position + 1 })
  }

  // Позиция 0 обозначает подход к первой точке, отдельной станции в API нет.
  const first = points[0]!
  const start = { x: first.x < 0.5 ? 0 : 1, y: first.y }
  const path = [start, ...points].map(({ x, y }) => x * 100 + ',' + y * 100)
  const route = path.join(' ')
  const current = points[position - 1]
  const { x, y } = current ?? start
  const mapRef = useRef<HTMLDivElement>(null)
  const trainRef = useRef<HTMLImageElement>(null)
  useLayoutEffect(() => {
    const map = mapRef.current!
    const image = trainRef.current!
    const track = image.parentElement!
    function placeTrain() {
      const area = track.getBoundingClientRect()
      const pins = Array.from(track.querySelectorAll('button'), pin => pin.getBoundingClientRect())
      pins.push(map.querySelector('.route-simulation')!.getBoundingClientRect())
      const offset = trainOffset(area.left + area.width * x, area.top + area.height * y,
        image.getBoundingClientRect(), map.getBoundingClientRect(), pins)
      image.style.transform = `translate(${offset.x}px, ${offset.y}px)`
    }
    placeTrain()
    if (typeof ResizeObserver === 'undefined') return
    const observer = new ResizeObserver(placeTrain)
    observer.observe(track)
    observer.observe(image)
    return () => observer.disconnect()
  }, [points, x, y])

  return (
    <div ref={mapRef} className="route-map" role="group" aria-label="Карта маршрута">
      <span className="route-simulation">Симуляция</span>
      <div className="route-track">
        <svg className="route-rails" viewBox="0 0 100 100" preserveAspectRatio="none" aria-hidden="true">
          <polyline points={route} stroke="white" strokeWidth="14" />
          <polyline points={route} stroke="#526e90" strokeWidth="8" />
          <polyline points={route} stroke="#e5edf5" strokeWidth="4" strokeDasharray="4 4" />
          {position > 0 && <polyline points={path.slice(0, position + 1).join(' ')} stroke="#087862" strokeWidth="7" />}
        </svg>
        {points.map((point, i) => {
          const closed = i >= position
          const active = i === position - 1
          const label = closed ? 'закрыта' : active ? 'текущая' : 'пройдена'
          return (
            <button key={point.pointId} style={place(point)} type="button" className="route-pin"
              tabIndex={-1} disabled={closed || disabled} aria-current={active ? 'step' : undefined}
              aria-label={'На карте, ' + point.name + ', ' + label}
              onClick={event => onSelect(point.pointId, event.currentTarget)}>
              <span>{closed ? <LockKeyhole size={14} /> : active ? i + 1 : <Check size={17} strokeWidth={3} />}</span>
            </button>
          )
        })}
        <img ref={trainRef} className="route-train" src={train} style={place(current ?? start)} data-animate={move.animate}
          alt={current ? 'Поезд на остановке «' + current.name + '»' : 'Поезд в начале пути'} />
      </div>
    </div>
  )
}
