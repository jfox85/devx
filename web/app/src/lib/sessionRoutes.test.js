import assert from 'node:assert/strict'
import test from 'node:test'
import { allRoutes } from './sessionRoutes.js'

test('tunnels take precedence per service and local Caddy uses HTTP', () => {
  const routes = allRoutes({
    external_routes: { api: 'api.example.org', ui: '' },
    routes: { api: 'api.localhost', ui: 'ui.localhost', httpbin: 'httpbin.localhost', db: '' },
  })
  assert.deepEqual({ ...routes }, {
    api: 'https://api.example.org',
    ui: 'http://ui.localhost',
    httpbin: 'http://httpbin.localhost',
  })
})

test('explicit schemes survive and sessions without routes have no links', () => {
  const routes = allRoutes({
    external_routes: { demo: 'http://demo.example.org' },
    routes: { custom: 'https://custom.localhost:8080' },
  })
  assert.equal(routes.demo, 'http://demo.example.org')
  assert.equal(routes.custom, 'https://custom.localhost:8080')
  assert.deepEqual(Object.keys(allRoutes({})), [])
})
