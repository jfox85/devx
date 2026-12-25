// Prefer external tunnel links, with local Caddy routes as a per-service fallback.
export function allRoutes(session) {
  const routes = Object.create(null)
  for (const [hosts, scheme] of [[session.external_routes, 'https'], [session.routes, 'http']]) {
    for (const [service, host] of Object.entries(hosts || {})) {
      if (!host || routes[service]) continue
      routes[service] = /^https?:\/\//i.test(host) ? host : scheme + '://' + host
    }
  }
  return routes
}
