import { Check, LockKeyhole } from 'lucide-react'
import { useLayoutEffect, useMemo, useRef, useState } from 'react'
import type { Journey } from '@/api/adventure'
import type { Geometry } from '@/api/tripEvents'
import { layout, localGeometry } from './map'
import { trainOffset } from './trainOffset'
import train from './train.svg'

type Props = {
  geometry?: Geometry
  points: Journey['route']['points']
  position: number
  disabled: boolean
  onSelect: (pointId: string, trigger: HTMLElement) => void
}

function place({ x, y }: { x: number; y: number }) {
  return { left: x * 100 + '%', top: y * 100 + '%' }
}

export function RouteMap({ points, geometry, position, disabled, onSelect }: Props) {
  const [move, setMove] = useState({ position, animate: false })
  if (position !== move.position) {
    setMove({ position, animate: position === move.position + 1 })
  }

  const board = useRef<HTMLDivElement>(null)
  const [size, setSize] = useState({ width: 600, height: 400 })
  useLayoutEffect(() => {
    if (!window.ResizeObserver) return
    const observer = new ResizeObserver(([entry]) => {
      if (entry && entry.contentRect.width && entry.contentRect.height) setSize(entry.contentRect)
    })
    observer.observe(board.current!)
    return () => observer.disconnect()
  }, [])
  const map = useMemo(() => {
    const data = geometry ?? localGeometry(points)
    return data && layout(data, size.width, size.height)
  }, [geometry, points, size])
  // Позиция 0 обозначает подход к первой точке, отдельной станции в API нет.
  const first = points[0]!
  const start = { x: first.x < 0.5 ? 0 : 1, y: first.y }
  const path = [start, ...points].map(({ x, y }) => x * 100 + ',' + y * 100)
  const route = map?.route ?? path.join(' ')
  const progress = map ? map.progress[position - 1] : path.slice(0, position + 1).join(' ')
  const current = points[position - 1]
  const { x, y } = map ? map.stops[position - 1] ?? map.start : current ?? start
  const trainRef = useRef<HTMLImageElement>(null)
  useLayoutEffect(() => {
    const container = board.current!
    const image = trainRef.current!
    const track = image.parentElement!
    function placeTrain() {
      const area = track.getBoundingClientRect()
      const pins = Array.from(track.querySelectorAll('button'), pin => pin.getBoundingClientRect())
      for (const label of container.querySelectorAll('.route-simulation, .route-credit')) pins.push(label.getBoundingClientRect())
      const offset = trainOffset(area.left + (map ? x : area.width * x), area.top + (map ? y : area.height * y),
        image.getBoundingClientRect(), container.getBoundingClientRect(), pins)
      image.style.transform = `translate(${offset.x}px, ${offset.y}px)`
    }
    placeTrain()
    if (typeof ResizeObserver === 'undefined') return
    const observer = new ResizeObserver(placeTrain)
    observer.observe(track)
    observer.observe(image)
    return () => observer.disconnect()
  }, [points, map, x, y])

  return (
    <div ref={board} className={'route-map' + (map ? ' route-geographic' : '')} role="group" aria-label="Карта маршрута">
      <span className="route-simulation">Симуляция</span>
      <div className="route-track">
        <svg className="route-rails" viewBox={map ? undefined : '0 0 100 100'} preserveAspectRatio="none" aria-hidden="true">
          {map && <>
            {map.roads.map((line, i) => <polyline key={i} points={line} stroke="#fff" strokeWidth="3" />)}
            {map.rivers.map((line, i) => <polyline key={i} points={line} stroke="#91cce7" strokeWidth="3" />)}
            {map.labels.map(({ x, y, name }) => (
              <g key={name} fill="#50698a">
                <circle cx={x} cy={y} r="3" />
                <text x={x} y={y + 16} textAnchor="middle">{name}</text>
              </g>
            ))}
          </>}
          <polyline points={route} stroke="white" strokeWidth="14" />
          <polyline points={route} stroke="#526e90" strokeWidth="8" />
          <polyline points={route} stroke="#e5edf5" strokeWidth="4" strokeDasharray="4 4" />
          {position > 0 && progress && <polyline points={progress} stroke="#087862" strokeWidth="7" />}
          {map && <>
            <circle cx={map.start.x} cy={map.start.y} r="7" fill="#102759" stroke="white" strokeWidth="3" />
            <text x={map.start.x} y={map.start.y + (map.start.y < size.height / 2 ? -15 : 22)}
              textAnchor="middle" fill="#183467">{map.originName}</text>
            {map.stops.map(({ x, y }, i) => (
              <g key={i} stroke="#344e76" strokeWidth="2">
                <line x1={x} y1={y} x2={map.pins[i]!.x} y2={map.pins[i]!.y} />
                <circle cx={x} cy={y} r="4" fill="white" />
              </g>
            ))}
          </>}
        </svg>
        {points.map((point, i) => {
          const closed = i >= position
          const active = i === position - 1
          const label = closed ? 'закрыта' : active ? 'текущая' : 'пройдена'
          return (
            <button key={point.pointId} style={map ? { left: map.pins[i]!.x, top: map.pins[i]!.y } : place(point)} type="button" className="route-pin"
              tabIndex={-1} disabled={closed || disabled} aria-current={active ? 'step' : undefined}
              aria-label={'На карте, ' + point.name + ', ' + label}
              onClick={event => onSelect(point.pointId, event.currentTarget)}>
              <span>{closed ? <LockKeyhole size={14} /> : active ? i + 1 : <Check size={17} strokeWidth={3} />}</span>
            </button>
          )
        })}
        <img ref={trainRef} className="route-train" src={train} style={map ? { left: x, top: y } : place(current ?? start)}
          data-animate={move.animate}
          alt={current ? 'Поезд на остановке «' + current.name + '»' : 'Поезд в начале пути'} />
      </div>
      {map && <a className="route-credit" href="https://www.openstreetmap.org/copyright"
        target="_blank" rel="noreferrer">© OpenStreetMap contributors</a>}
    </div>
  )
}
