export class WebLocksUnavailable extends Error {}

// Длинные сессии могут превышать максимальную задержку таймера браузера.
export function atDeadline(deadline: number, expire: () => void) {
  let timer: number
  function schedule() {
    const remaining = deadline - Date.now()
    if (remaining <= 0) return expire()
    timer = window.setTimeout(schedule, Math.min(remaining, 2147483647))
  }
  schedule()
  return () => window.clearTimeout(timer)
}

export const generationKey = 'tutu:adventure:generation'

export function sessionMarker(): string | null {
  try {
    return localStorage.getItem(generationKey)
  } catch {
    // При запрете хранилища только заголовок сервера подтверждает смену сессии.
    return null
  }
}

// Чтение может заменить HttpOnly cookie. Команды ждут, пока вкладка запишет метку.
export async function withSessionLock<T>(signal: AbortSignal | undefined, run: () => Promise<T>) {
  if (!navigator.locks) {
    throw new WebLocksUnavailable('Для безопасного открытия поездки нужен браузер с Web Locks на HTTPS или localhost.')
  }
  return navigator.locks.request('tutu:adventure:read', { signal }, run)
}

export async function readAdventure(signal?: AbortSignal) {
  const get = () => fetch('/api/v1/adventure', { credentials: 'same-origin', cache: 'no-store', signal })
  return withSessionLock(signal, async () => {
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
    return { response, marker: sessionMarker() }
  })
}
