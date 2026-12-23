// Все вкладки одного сайта используют один замок до получения заголовков
// и установки HttpOnly cookie. Сам токен клиенту не нужен.
export async function readAdventure(signal?: AbortSignal): Promise<Response> {
  if (!navigator.locks) {
    throw new Error('Для безопасного открытия поездки нужен браузер с Web Locks на HTTPS или localhost.')
  }
  return navigator.locks.request('tutu:adventure:read', { signal }, () =>
    fetch('/api/v1/adventure', { credentials: 'same-origin', cache: 'no-store', signal }),
  )
}
