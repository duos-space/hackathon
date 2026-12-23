import { StrictMode } from 'react'
import { act, render } from '@testing-library/react'
import { vi } from 'vitest'
import { App } from '@/App'
import { guestApi, readResponse } from './adventure'

export const tripResponse = readResponse

export async function openTrip(state: object) {
  const request = vi.fn<typeof fetch>().mockResolvedValueOnce(tripResponse(state))
  vi.stubGlobal('fetch', guestApi(request))
  window.history.replaceState(null, '', '/?search')
  await act(async () => { render(<StrictMode><App /></StrictMode>) })
  return request
}
