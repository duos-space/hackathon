export async function ensureOfflineShell(): Promise<void> {
  if (!navigator.serviceWorker) throw new Error('Для сохранения нужен браузер с поддержкой Service Worker и HTTPS')
  const registration = await navigator.serviceWorker.register('/offline-sw.js', { updateViaCache: 'none' })
  const worker = registration.installing ?? registration.waiting ?? registration.active
  if (!worker) throw new Error('Не удалось установить автономную оболочку')
  return waitForActivation(worker)
}

function waitForActivation(worker: ServiceWorker) {
  // ready может вернуть прежнюю версию, пока новая сборка еще загружается.
  return new Promise<void>((resolve, reject) => {
    const timeout = setTimeout(() => finish(false), 30_000)
    function finish(ok: boolean) {
      clearTimeout(timeout)
      worker.removeEventListener('statechange', check)
      if (ok) resolve()
      else reject(new Error('Не удалось загрузить автономную оболочку'))
    }
    function check() {
      if (worker.state === 'activated') finish(true)
      if (worker.state === 'redundant') finish(false)
    }
    worker.addEventListener('statechange', check)
    check()
  })
}
