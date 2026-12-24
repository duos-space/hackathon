// Публичная метка меняется при каждом входе. Она не дает доступа к API.
// Пустая строка отличает отзыв от первого открытия без сохраненной метки.
const key = 'tutu:account:binding'

export function accountBinding() {
  try { return localStorage.getItem(key) } catch { return null }
}

export function rememberBinding(before: string | null, next: string) {
  const current = accountBinding()
  if (current === next) return true
  // За время запроса другая вкладка уже могла подтвердить новый вход.
  if (current !== before) return false
  try {
    localStorage.setItem(key, next)
  } catch {
    if (typeof BroadcastChannel === 'function') {
      const channel = new BroadcastChannel(key)
      channel.postMessage(next)
      channel.close()
    }
  }
  return true
}

export function watchBinding(onChange: (value: string | null) => void) {
  function changed(event: StorageEvent) {
    if (event.key === null || (event.key === key && event.newValue === accountBinding())) {
      onChange(event.newValue)
    }
  }
  const channel = typeof BroadcastChannel === 'function' ? new BroadcastChannel(key) : null
  if (channel) channel.onmessage = event => onChange(event.data)
  window.addEventListener('storage', changed)
  return () => {
    channel?.close()
    window.removeEventListener('storage', changed)
  }
}
