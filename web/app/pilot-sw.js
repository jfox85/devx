const CACHE = 'devx-pilot-static-v1'
const PILOT_PREFIX = '/pilot/'

self.addEventListener('install', () => {
  self.skipWaiting()
})

self.addEventListener('activate', (event) => {
  event.waitUntil(
    caches.keys()
      .then((keys) => Promise.all(keys.filter((k) => k.startsWith('devx-pilot-') && k !== CACHE).map((k) => caches.delete(k))))
      .then(() => self.clients.claim())
  )
})

function isPilotStaticPath(url) {
  if (url.origin !== self.location.origin) return false
  const p = url.pathname
  if (!p.startsWith(PILOT_PREFIX)) return false
  if (p.startsWith('/pilot/api/') || p.startsWith('/pilot/relay/') || p === '/pilot/heartbeat') return false
  return true
}

function isImmutableAsset(url) {
  if (!isPilotStaticPath(url)) return false
  return url.pathname.startsWith('/pilot/assets/') || url.pathname.startsWith('/pilot/fonts/')
}

function isRevalidatedStatic(url) {
  if (!isPilotStaticPath(url)) return false
  const p = url.pathname
  if (p.startsWith('/pilot/service-icons/')) return true
  return (
    p === '/pilot/nerd-font.css' ||
    p === '/pilot/devx.svg' ||
    /^\/pilot\/devx-icon-\d+\.png$/.test(p)
  )
}

function isCacheableResponse(url, res) {
  if (!res || !res.ok || res.type !== 'basic') return false
  const cacheControl = (res.headers.get('cache-control') || '').toLowerCase()
  if (cacheControl.includes('no-store')) return false
  const contentType = (res.headers.get('content-type') || '').split(';', 1)[0].trim().toLowerCase()
  if (!contentType || contentType === 'text/html') return false

  const p = url.pathname.toLowerCase()
  if (p.endsWith('.js') || p.endsWith('.mjs')) return contentType.includes('javascript')
  if (p.endsWith('.css')) return contentType === 'text/css'
  if (p.endsWith('.svg')) return contentType === 'image/svg+xml'
  if (p.endsWith('.png')) return contentType === 'image/png'
  if (p.endsWith('.ttf') || p.endsWith('.woff2')) {
    return contentType.startsWith('font/') || contentType === 'application/octet-stream'
  }
  return true
}

function shouldEvictResponse(res) {
  if (!res) return false
  if (res.status === 404 || res.status === 410) return true
  const contentType = (res.headers.get('content-type') || '').toLowerCase()
  return contentType.includes('text/html')
}

async function putBestEffort(cache, request, response) {
  try {
    await cache.put(request, response)
  } catch { /* quota or storage errors must not break network asset loads */ }
}

self.addEventListener('fetch', (event) => {
  if (event.request.method !== 'GET') return
  const url = new URL(event.request.url)

  if (isImmutableAsset(url)) {
    event.respondWith(
      caches.open(CACHE).then(async (cache) => {
        const cached = await cache.match(event.request)
        if (cached) return cached
        const res = await fetch(event.request)
        if (isCacheableResponse(url, res)) {
          event.waitUntil(putBestEffort(cache, event.request, res.clone()))
        }
        return res
      })
    )
    return
  }

  if (isRevalidatedStatic(url)) {
    event.respondWith(
      caches.open(CACHE).then(async (cache) => {
        const cached = await cache.match(event.request)
        if (cached) {
          const revalidate = fetch(event.request, { cache: 'no-cache' })
            .then(async (fresh) => {
              if (isCacheableResponse(url, fresh)) {
                await putBestEffort(cache, event.request, fresh.clone())
              } else if (shouldEvictResponse(fresh)) {
                try { await cache.delete(event.request) } catch {}
              }
            })
            .catch(() => {})
          event.waitUntil(revalidate)
          return cached
        }
        const res = await fetch(event.request)
        if (isCacheableResponse(url, res)) {
          event.waitUntil(putBestEffort(cache, event.request, res.clone()))
        }
        return res
      })
    )
  }
})
