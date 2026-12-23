import { locks } from 'node:worker_threads'
import '@testing-library/jest-dom/vitest'
import { cleanup } from '@testing-library/react'
import { afterEach, vi } from 'vitest'

// В jsdom нет Web Locks. Используем реализацию Node для запросов из анкеты.
Object.defineProperty(navigator, 'locks', { configurable: true, value: locks })

afterEach(() => {
  cleanup()
  vi.unstubAllGlobals()
  vi.useRealTimers()
})
