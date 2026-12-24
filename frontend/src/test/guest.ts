import { vi } from 'vitest'

// Счетчики игровых тестов относятся только к игре и проверке готовности.
export function guestFetch(request: typeof fetch) {
  vi.stubGlobal('fetch', (url: RequestInfo | URL, options?: RequestInit) =>
    url === '/api/v1/session' && !options?.method
      ? Promise.resolve(new Response(null, { status: 401 }))
      : request(url, options))
}
