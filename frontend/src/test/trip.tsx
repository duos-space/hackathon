import { StrictMode } from 'react'
import { act, render } from '@testing-library/react'
import { vi } from 'vitest'
import { App } from '@/App'

// Снимки GET совместимы и с проверкой поколения сессии в API 0.3.
export function tripResponse(state: object) {
  return Response.json(state, { headers: { 'X-Adventure-Generation': 'a'.repeat(43) } })
}

export async function openTrip(state: object) {
  const request = vi.fn<typeof fetch>().mockResolvedValueOnce(tripResponse(state))
  vi.stubGlobal('fetch', request)
  window.history.replaceState(null, '', '/?search')
  await act(async () => { render(<StrictMode><App /></StrictMode>) })
  return request
}
