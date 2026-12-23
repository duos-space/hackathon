export class WebLocksUnavailable extends Error {}

// Все вкладки одного сайта используют один замок до получения заголовков
// и установки HttpOnly cookie. Сам токен клиенту не нужен.
export async function readAdventure(signal?: AbortSignal): Promise<Response> {
  if (!navigator.locks) {
    throw new WebLocksUnavailable('Для безопасного открытия поездки нужен браузер с Web Locks на HTTPS или localhost.')
  }
  const get = () => fetch('/api/v1/adventure', { credentials: 'same-origin', cache: 'no-store', signal })
  return navigator.locks.request('tutu:adventure:read', { signal }, async () => {
    const response = await get()
    // При дубликатах cookie сервер удаляет лишние пути. Проверяем результат один раз.
    return response.status === 401 && !signal?.aborted ? get() : response
  })
}
