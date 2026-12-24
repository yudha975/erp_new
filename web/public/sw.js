// Service worker for the attendance station.
//
// Scope is /static/ (its own directory), which is all it needs: it keeps the
// CSS/JS available so the clock station still renders after the phone loses
// signal. Captured selfies are queued in IndexedDB by the page itself, not here.
const CACHE = 'ax-erp-shell-v1'
const ASSETS = ['/static/assets/app.css', '/static/assets/app.js']

self.addEventListener('install', (event) => {
  event.waitUntil(
    caches
      .open(CACHE)
      .then((cache) => cache.addAll(ASSETS))
      .then(() => self.skipWaiting()),
  )
})

self.addEventListener('activate', (event) => {
  event.waitUntil(
    caches
      .keys()
      .then((keys) => Promise.all(keys.filter((key) => key !== CACHE).map((key) => caches.delete(key))))
      .then(() => self.clients.claim()),
  )
})

self.addEventListener('fetch', (event) => {
  const request = event.request
  if (request.method !== 'GET') {
    return
  }

  const url = new URL(request.url)
  if (url.origin !== self.location.origin || !url.pathname.startsWith('/static/')) {
    return
  }

  // Stale-while-revalidate: cached asset first, refreshed in the background.
  event.respondWith(
    caches.match(request).then((hit) => {
      const network = fetch(request)
        .then((response) => {
          if (response && response.ok) {
            const copy = response.clone()
            caches.open(CACHE).then((cache) => cache.put(request, copy))
          }
          return response
        })
        .catch(() => hit)
      return hit || network
    }),
  )
})
