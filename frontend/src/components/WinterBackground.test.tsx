import { guestFetch } from '@/test/guest'
import { act, fireEvent, render, screen } from '@testing-library/react'
import { expect, it, vi } from 'vitest'
import { App } from '@/App'
import { form, journey, readResponse } from '@/test/adventure'
import { WinterBackground } from './WinterBackground'

function start(reduced = false) {
  vi.useFakeTimers()
  const motion = Object.assign(new EventTarget(), { matches: reduced })
  vi.stubGlobal('matchMedia', () => motion)
  const { container, unmount } = render(<WinterBackground>{controls => controls}</WinterBackground>)
  const images = () => Array.from(container.querySelectorAll('img'))
  const current = () => container.querySelector('img.is-current')?.getAttribute('src')
  const tick = (ms = 8000) => act(() => vi.advanceTimersByTime(ms))
  return { images, current, tick, motion, unmount }
}

it('показывает загруженные сцены в заданном порядке и останавливает таймер при уходе', () => {
  const { images, current, tick, unmount } = start()
  for (const image of images().reverse()) fireEvent.load(image)
  expect(screen.queryByRole('img')).toBeNull()
  expect(current()).toContain('winter-railway')
  tick(7999)
  expect(current()).toContain('winter-railway')
  tick(1)
  expect(current()).toContain('winter-airplane')
  tick()
  expect(current()).toContain('winter-hotel')
  tick()
  expect(current()).toContain('winter-railway')
  unmount()
  expect(vi.getTimerCount()).toBe(0)
})

it('не показывает недоступную сцену и сохраняет единственный загруженный кадр', () => {
  const { images, current, tick } = start()
  const [train, plane, hotel] = images()
  fireEvent.error(train!)
  fireEvent.load(plane!)
  tick(16000)
  expect(current()).toContain('winter-airplane')
  expect(screen.queryByRole('button')).toBeNull()
  fireEvent.load(hotel!)
  tick()
  expect(current()).toContain('winter-hotel')
  tick()
  expect(current()).toContain('winter-airplane')
})

it('при задержке поезда показывает готовую сцену и сохраняет ее на паузе', () => {
  const { images, current, tick } = start()
  const [train, plane, hotel] = images()
  fireEvent.load(plane!)
  tick(100)
  expect(current()).toContain('winter-airplane')
  fireEvent.load(hotel!)
  fireEvent.click(screen.getByRole('button', { name: 'Остановить смену фона' }))
  fireEvent.load(train!)
  tick(16000)
  expect(current()).toContain('winter-airplane')
  fireEvent.click(screen.getByRole('button', { name: 'Возобновить смену фона' }))
  tick()
  expect(current()).toContain('winter-hotel')
  tick()
  expect(current()).toContain('winter-railway')
})

it('учитывает поздно загруженную сцену без перезапуска интервала', () => {
  const { images, current, tick } = start()
  const [train, plane, hotel] = images()
  fireEvent.load(train!)
  fireEvent.load(hotel!)
  tick(7500)
  fireEvent.load(plane!)
  expect(current()).toContain('winter-railway')
  tick(500)
  expect(current()).toContain('winter-airplane')
})

it('оставляет базовый фон при ошибке загрузки всех сцен', () => {
  const { images, current, tick } = start()
  for (const image of images()) fireEvent.error(image)
  tick()
  expect(current()).toBeUndefined()
  expect(screen.queryByRole('button')).toBeNull()
})

it('держит паузу до возобновления и реагирует на изменение системной настройки', () => {
  const { images, current, tick, motion } = start()
  for (const image of images()) fireEvent.load(image)
  fireEvent.click(screen.getByRole('button', { name: 'Остановить смену фона' }))
  tick(16000)
  expect(current()).toContain('winter-railway')
  fireEvent.click(screen.getByRole('button', { name: 'Возобновить смену фона' }))
  tick()
  expect(current()).toContain('winter-airplane')
  motion.matches = true
  act(() => { motion.dispatchEvent(new Event('change')) })
  const frozen = current()
  expect(screen.queryByRole('button')).toBeNull()
  tick(16000)
  expect(current()).toBe(frozen)
})

it('останавливает и продолжает оба перехода при паузе во время смены фона', () => {
  const { images, current, tick } = start()
  for (const image of images()) fireEvent.load(image)
  tick()
  expect(current()).toContain('winter-airplane')
  const transitions = [0, 1].map(() => ({ pause: vi.fn(), play: vi.fn() }))
  const getAnimations = vi.fn(() => transitions)
  Object.assign(images()[0]!.parentElement!, { getAnimations })

  fireEvent.click(screen.getByRole('button', { name: 'Остановить смену фона' }))
  expect(getAnimations).toHaveBeenCalledWith({ subtree: true })
  for (const transition of transitions) expect(transition.pause).toHaveBeenCalledOnce()
  tick(16000)
  expect(current()).toContain('winter-airplane')
  fireEvent.click(screen.getByRole('button', { name: 'Возобновить смену фона' }))
  for (const transition of transitions) expect(transition.play).toHaveBeenCalledOnce()
  tick()
  expect(current()).toContain('winter-hotel')
})

it('при сокращении движения загружает только один фон и заменяет его при ошибке', () => {
  const { images, current, tick } = start(true)
  expect(images()).toHaveLength(1)
  fireEvent.error(images()[0]!)
  fireEvent.load(images()[0]!)
  tick(16000)
  expect(current()).toContain('winter-airplane')
  expect(images()).toHaveLength(1)
  expect(screen.queryByRole('button')).toBeNull()
})

it('сохраняет фокус, бюджет и состояние анкеты при смене фона', async () => {
  vi.useFakeTimers()
  const request = vi.fn().mockResolvedValueOnce(readResponse(form))
  guestFetch(request)
  window.history.replaceState(null, '', '/?search')
  try {
    await act(async () => { render(<App />) })
    const budget = screen.getByLabelText('Бюджет на всех, ₽')
    fireEvent.change(budget, { target: { value: '45678' } })
    budget.focus()
    const images = document.querySelectorAll('.winter-background img')
    expect(images).toHaveLength(3)
    images.forEach(image => fireEvent.load(image))
    await act(() => vi.advanceTimersByTimeAsync(8000))
    expect(images[1]).toHaveClass('is-current')
    expect(budget).toHaveFocus()
    expect(budget).toHaveDisplayValue('45678')
    expect(request).toHaveBeenCalledTimes(1)
  } finally {
    window.history.replaceState(null, '', '/')
  }
})

it.each(['travelling', 'finished'] as const)('оставляет статичный фон на этапе %s', async stage => {
  const snapshot = readResponse(journey(stage, 5))
  snapshot.headers.set('X-Adventure-Trip', 'guest')
  guestFetch(vi.fn().mockResolvedValueOnce(snapshot))
  window.history.replaceState(null, '', '/?search')
  try {
    await act(async () => { render(<App />) })
    expect(document.querySelector('.journey')).toBeInTheDocument()
    expect(document.querySelector('.winter-background')).toBeNull()
    expect(screen.queryByRole('button', { name: /смену фона/ })).toBeNull()
  } finally {
    window.history.replaceState(null, '', '/')
  }
})
