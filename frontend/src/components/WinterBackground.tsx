import { useEffect, useEffectEvent, useRef, useState } from 'react'
import { Pause, Play } from 'lucide-react'
import { Button } from '@/components/ui/button'
import railway from '@/styles/winter-railway.webp'
import airplane from '@/styles/winter-airplane.webp'
import hotel from '@/styles/winter-hotel.webp'

const scenes = [railway, airplane, hotel]
const intervalMs = 8000

export function WinterBackground() {
  const background = useRef<HTMLDivElement>(null)
  const [motion] = useState(() => window.matchMedia?.('(prefers-reduced-motion: reduce)'))
  const [reduced, setReduced] = useState(motion?.matches ?? false)
  const [paused, setPaused] = useState(false)
  const [status, setStatus] = useState<Record<string, 'loaded' | 'failed'>>({})
  const [current, setCurrent] = useState<string>()

  const available = scenes.filter(src => status[src] !== 'failed')
  const active = current ?? available[0]
  const loaded = available.filter(src => status[src] === 'loaded')
  const sources = reduced ? available.filter(src => src === active || status[src] === 'loaded') : available
  const index = loaded.findIndex(src => src === active)
  const fallback = index < 0 ? loaded[0] : undefined
  const canRotate = !reduced && index >= 0 && loaded.length > 1

  useEffect(() => {
    if (!motion) return
    const update = () => setReduced(motion.matches)
    motion.addEventListener('change', update)
    return () => motion.removeEventListener('change', update)
  }, [motion])

  useEffect(() => {
    // Если поезд не успел загрузиться к отрисовке, начинаем с готовой сцены.
    if (!fallback) return
    const frame = window.requestAnimationFrame(() => setCurrent(fallback))
    return () => window.cancelAnimationFrame(frame)
  }, [fallback])

  const advance = useEffectEvent(() => {
    setCurrent(loaded[(index + 1) % loaded.length])
  })

  useEffect(() => {
    if (!canRotate || paused) return
    const timer = window.setInterval(() => advance(), intervalMs)
    return () => window.clearInterval(timer)
  }, [canRotate, paused])

  function togglePause() {
    // Вместе с проявлением новой сцены останавливаем отложенное скрытие предыдущей.
    for (const transition of background.current?.getAnimations?.({ subtree: true }) ?? []) {
      if (paused) transition.play()
      else transition.pause()
    }
    setPaused(!paused)
  }

  const Icon = paused ? Play : Pause
  const label = paused ? 'Возобновить смену фона' : 'Остановить смену фона'
  return (
    <>
      <div ref={background} className="winter-background" aria-hidden="true">
        {sources.map(src => (
          <img key={src} src={src} alt="" className={active === src ? 'is-current' : undefined}
            fetchPriority={src === railway ? 'high' : 'low'}
            onLoad={() => setStatus(prev => ({ ...prev, [src]: 'loaded' }))}
            onError={() => setStatus(prev => ({ ...prev, [src]: 'failed' }))} />
        ))}
      </div>
      {!reduced && available.length > 1 && (
        <Button variant="outline" size="icon" title={label} aria-label={label}
          className={canRotate ? 'bg-[#142451]' : 'invisible'} disabled={!canRotate}
          onClick={togglePause}>
          <Icon size={18} aria-hidden="true" />
        </Button>
      )}
    </>
  )
}
