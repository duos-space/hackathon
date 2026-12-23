export class WebLocksUnavailable extends Error {}

const generationKey = 'tutu:adventure:generation'

export function sessionGeneration(): string | null {
  try {
    return localStorage.getItem(generationKey)
  } catch {
    // При запрете хранилища только заголовок сервера подтверждает смену сессии.
    return null
  }
}

// Все вкладки одного сайта используют один замок до получения заголовков
// и установки HttpOnly cookie. Сам токен клиенту не нужен.
export async function readAdventure(signal?: AbortSignal) {
  if (!navigator.locks) {
    throw new WebLocksUnavailable('Для безопасного открытия поездки нужен браузер с Web Locks на HTTPS или localhost.')
  }
  const get = () => fetch('/api/v1/adventure', { credentials: 'same-origin', cache: 'no-store', signal })
  return navigator.locks.request('tutu:adventure:read', { signal }, async () => {
    let response = await get()
    // При дубликатах cookie сервер удаляет лишние пути. Проверяем результат один раз.
    if (response.status === 401 && !signal?.aborted) response = await get()

    // Метка относится к cookie этого GET. Читаем и меняем ее до снятия блокировки.
    const created = response.status === 200 && response.headers.get('X-Adventure-Session-Created') === 'true'
    if (created) {
      try {
        localStorage.setItem(generationKey, crypto.randomUUID())
      } catch {
        // Запрет записи не должен мешать вкладке, которая получила заголовок.
      }
    }
    return { response, created, generation: sessionGeneration() }
  })
}
