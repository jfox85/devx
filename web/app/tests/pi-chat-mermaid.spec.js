import { captureEvidence } from './evidence.js'
import { test, expect } from '@playwright/test'
import { resolve } from 'node:path'

const evidence = name => ({ path: resolve(process.cwd(), '../../.artifacts/mermaid', name) })
const SOURCE = `flowchart TD
    V[Voice input] --> M[Multimodal input coordinator]
    D[Drawing and gestures] --> M
    T[Text commands] --> M

    A[Accessibility service] --> S[Screen understanding]
    C[Screenshots] --> S
    O[OCR and visual detection] --> S

    S --> W[Current screen model]
    W --> M

    M --> R[Intent router]

    R --> L[Local commands]
    R --> K[Known workflow skills]
    R --> B[LLM agent]

    B --> P[Structured action proposal]
    K --> P
    L --> P

    P --> G[Safety and permission gate]

    G --> E[Native action executor]
    G --> H[User confirmation]

    H --> E

    E --> X[Android applications]
    X --> A

    E --> F[Visual and spoken feedback]
    F --> U[Floating companion]`
const fenced = source => '```mermaid\n' + source + '\n```'

async function open(page, text, { agent = 'pi', streaming = false } = {}) {
  const binding = { instance: 'launch-1', session_id: 'pi-1', pane_id: '%1', window_id: '@1' }
  const snapshot = { ...binding, agent, revision: 1, state: 'idle', capabilities: {}, model: 'devx-faux/faux-1', messages: [{ id: 'a1', role: 'assistant', text, streaming }] }
  await page.addInitScript(snapshot => {
    localStorage.setItem('devx_authed', '1')
    window.EventSource = class {
      addEventListener(type, callback) {
        if (type !== 'snapshot') return
        setTimeout(() => callback({ data: JSON.stringify(snapshot) }), 0)
        window.pushSnapshot = next => callback({ data: JSON.stringify({ ...snapshot, ...next }) })
      }
      close() {}
    }
  }, snapshot)
  await page.route('**/api/**', route => {
    const path = new URL(route.request().url()).pathname
    let json = {}
    if (path === '/api/sessions') json = { sessions: [{ name: 'chat-test', display_name: 'Chat test', project_alias: 'devx', branch: 'main', target_type: 'host', status: { priority: 5, color: 'green', badges: [] }, stale: {}, ports: {}, routes: {} }], stale_summary: { total: 1 } }
    if (path === '/api/asks/pending') json = { requests: [] }
    if (path === '/api/windows') json = { windows: [{ index: 0, name: agent, active: true }] }
    if (path === '/api/pi-chat') json = { available: true, binding, snapshot }
    if (path.includes('artifacts')) json = { artifacts: [] }
    return route.fulfill({ json })
  })
  await page.route(/^http:\/\/[^/]+\/terminal\//, route => route.fulfill({ contentType: 'text/html', body: '<html></html>' }))
  await page.goto('/')
  await page.getByRole('button', { name: /^Chat test/ }).click()
  return page.locator('[data-message-id="a1"]')
}

const loaded = image => expect.poll(() => image.evaluate(el => el.complete && el.naturalWidth > 0)).toBe(true)

for (const [agent, width] of [['pi', 1280], ['agy', 1280], ['pi', 390], ['agy', 390]]) {
  test(`draws a mermaid flowchart in ${agent} chat at ${width}px`, async ({ page }) => {
    await page.setViewportSize({ width, height: 900 })
    const message = await open(page, 'The architecture:\n\n' + fenced(SOURCE), { agent })
    const image = message.getByRole('img', { name: /Mermaid diagram/ })
    await expect(image).toBeVisible()
    await loaded(image)
    await expect(message.locator('pre')).toHaveCount(0)
    expect(await page.evaluate(() => document.documentElement.scrollWidth > innerWidth)).toBe(false)
    // The diagram arrives late, and the chat must still end at the bottom.
    await expect.poll(() => message.evaluate(el => {
      let list = el.parentElement
      while (list && !/auto|scroll/.test(getComputedStyle(list).overflowY)) list = list.parentElement
      return list.scrollHeight - list.scrollTop - list.clientHeight < 48
    })).toBe(true)
    await captureEvidence(page, evidence(`${agent}-${width}.png`))
    await captureEvidence(message, evidence(`${agent}-${width}-message.png`))

    if (width < 400) {
      const fitted = (await image.boundingBox()).width
      await message.getByRole('button', { name: 'Full size', exact: true }).click()
      expect((await image.boundingBox()).width).toBeGreaterThan(fitted * 1.5)
      const region = message.getByRole('region', { name: 'Diagram, scrolls sideways' })
      expect(await region.evaluate(el => el.scrollWidth > el.clientWidth)).toBe(true)
      expect(await page.evaluate(() => document.documentElement.scrollWidth > innerWidth)).toBe(false)
      await captureEvidence(page, evidence(`${agent}-${width}-full-size.png`))
      await message.getByRole('button', { name: 'Fit', exact: true }).click()
    }
    await message.getByRole('button', { name: 'Source', exact: true }).click()
    await expect(message.locator('pre')).toHaveText(SOURCE)
    await message.getByRole('button', { name: 'Diagram', exact: true }).click()
    await expect(image).toBeVisible()
  })
}

test('copies the diagram source', async ({ page }) => {
  await page.context().grantPermissions(['clipboard-read', 'clipboard-write'])
  const message = await open(page, fenced(SOURCE))
  await message.getByRole('button', { name: 'Copy diagram source' }).click()
  expect(await page.evaluate(() => navigator.clipboard.readText())).toBe(SOURCE)
})

test('shows the source while streaming, then draws once the fence closes', async ({ page }) => {
  const message = await open(page, '```mermaid\nflowchart TD\n  A --> B', { streaming: true })
  await expect(message.locator('pre')).toContainText('A --> B')
  await expect(message.locator('[data-mermaid]')).toHaveCount(0)
  await page.evaluate(text => window.pushSnapshot({ revision: 2, messages: [{ id: 'a1', role: 'assistant', text }] }), fenced('flowchart TD\n  A --> B'))
  await expect(message.getByRole('img', { name: /Mermaid diagram/ })).toBeVisible()
})

test('keeps the source view open while the rest of the reply streams', async ({ page }) => {
  const text = fenced('flowchart TD\n  A --> B') + '\n\nMore'
  const message = await open(page, text, { streaming: true })
  await message.getByRole('button', { name: 'Source', exact: true }).click()
  await page.evaluate(text => window.pushSnapshot({ revision: 2, messages: [{ id: 'a1', role: 'assistant', text, streaming: true }] }), text + ' text arrives.')
  await expect(message).toContainText('More text arrives.')
  await expect(message.getByRole('button', { name: 'Diagram', exact: true })).toBeVisible()
})

test('draws every diagram in a reply', async ({ page }) => {
  const message = await open(page, [1, 2, 3].map(n => fenced(`flowchart LR\n  A${n} --> B${n}`)).join('\n\n'))
  const images = message.getByRole('img', { name: /Mermaid diagram/ })
  await expect(images).toHaveCount(3)
  for (const image of await images.all()) await loaded(image)
  expect(new Set(await images.evaluateAll(all => all.map(image => image.src))).size).toBe(3)
})

test('offers another try when the diagram viewer does not load', async ({ page }) => {
  // Only the library, not this app's own mermaid.js.
  const library = /\/deps\/mermaid\.js/
  await page.route(library, route => route.abort())
  const message = await open(page, fenced('flowchart TD\n  A --> B'))
  await expect(message.getByRole('status').filter({ hasText: 'Couldn’t load the diagram viewer' })).toBeVisible()
  await expect(message.locator('pre')).toContainText('A --> B')
  await expect(message.getByRole('button', { name: 'Try again' })).toBeVisible()
  await captureEvidence(message, evidence('load-failed.png'))
  await page.unroute(library)
  await message.getByRole('button', { name: 'Try again' }).click()
  await expect(message.getByRole('img', { name: /Mermaid diagram/ })).toBeVisible()
})

test('an invalid diagram keeps its source readable', async ({ page }) => {
  const message = await open(page, fenced('flowchart TD\n  A[open -->') + '\n\nText after.')
  await expect(message.getByRole('status').filter({ hasText: 'Couldn’t draw this diagram' })).toBeVisible()
  await expect(message.locator('pre')).toContainText('A[open -->')
  await expect(message).toContainText('Text after.')
  await captureEvidence(message, evidence('invalid.png'))
})

test('diagram content cannot run scripts, add links or fetch remote files', async ({ page }) => {
  const remote = []
  page.on('request', request => { if (request.url().includes('evil.test')) remote.push(request.url()) })
  const message = await open(page, fenced('flowchart TD\n  A["<img src=https://evil.test/a.png onerror=window.__pwned=1>"] --> B\n  click B href "https://evil.test/b"'))
  const image = message.getByRole('img', { name: /Mermaid diagram/ })
  await expect(image).toBeVisible()
  await loaded(image)
  await expect(message.locator('a')).toHaveCount(0)
  expect(await page.evaluate(() => window.__pwned)).toBeUndefined()
  expect(remote).toEqual([])
})
