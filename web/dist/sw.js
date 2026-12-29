const CACHE = 'devx-static-v1'

self.addEventListener('install', () => {
  self.skipWaiting()
})

self.addEventListener('activate', (event) => {
  event.waitUntil(
    caches.keys()
      .then((keys) => Promise.all(keys.filter((k) => k !== CACHE).map((k) => caches.delete(k))))
      .then(() => self.clients.claim())
  )
})

function isCacheableStatic(url) {
  if (url.origin !== self.location.origin) return false
  const p = url.pathname
  if (p.startsWith('/assets/')) return true
  if (p.startsWith('/service-icons/')) return true
  return (
    p === '/HackNerdFontMono-Regular.ttf' ||
    p === '/nerd-font.css' ||
    p === '/devx.svg' ||
    /^\/devx-icon-\d+\.png$/.test(p)
  )
}

self.addEventListener('fetch', (event) => {
  if (event.request.method !== 'GET') return
  const url = new URL(event.request.url)
  if (!isCacheableStatic(url)) return

  event.respondWith(
    caches.open(CACHE).then(async (cache) => {
      const cached = await cache.match(event.request)
      if (cached) return cached
      const res = await fetch(event.request)
      if (res.ok) cache.put(event.request, res.clone())
      return res
    })
  )
})
