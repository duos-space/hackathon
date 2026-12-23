/* global files, version, self, caches, Request, URL, fetch */
// Vite добавляет список путей с контрольными суммами и версию перед этим кодом.
const prefix = 'tutu-shell-'
const cacheName = prefix + version

self.addEventListener('install', event => {
  event.waitUntil((async () => {
    const cache = await caches.open(cacheName)
    const requests = Object.entries(files).map(([path, integrity]) => new Request(path, {
      credentials: 'omit', redirect: 'error', cache: 'no-store', integrity,
    }))
    // При сбое addAll не публикует частичную сборку. Прежний worker остается активным.
    await cache.addAll(requests)
    await self.skipWaiting()
  })())
})

self.addEventListener('activate', event => {
  event.waitUntil((async () => {
    await self.clients.claim()
    const old = (await caches.keys()).filter(name => name.startsWith(prefix) && name !== cacheName)
    await Promise.all(old.map(name => caches.delete(name)))
  })())
})

self.addEventListener('fetch', event => {
  const { request } = event
  const url = new URL(request.url)
  if (request.method !== 'GET' || url.origin !== self.location.origin) return
  if (request.mode === 'navigate' && url.pathname === '/') {
    event.respondWith(fetch(request).catch(() => caches.match('/', { cacheName })))
  } else if (!url.search && url.pathname !== '/' && Object.hasOwn(files, url.pathname)) {
    event.respondWith(caches.match(request, { cacheName }).then(hit => hit ?? fetch(request)))
  }
})
