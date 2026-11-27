import { test, expect } from '@playwright/test'

const binding = { instance: 'launch-1', session_id: 'pi-1', pane_id: '%1', window_id: '@1' }
const snapshot = { ...binding, revision: 1, state: 'idle', model: 'devx-faux/faux-1', messages: [
  { id: 'u1', role: 'user', text: 'A message from the terminal' },
  { id: 'a1', role: 'assistant', text: 'The same conversation in Chat.' },
] }

async function setup(page, { available = true } = {}) {
  let active = 0
  const terminalRequests = []
  await page.addInitScript(() => localStorage.setItem('devx_authed', '1'))
  await page.route('**/api/**', route => {
    const url = new URL(route.request().url())
    let json = {}
    if (url.pathname === '/api/sessions') json = { sessions: [{ name: 'chat-test', display_name: 'Chat test', project_alias: 'devx', branch: 'main', target_type: 'host', status: { priority: 5, color: 'green', badges: [] }, stale: {}, ports: {}, routes: {} }], stale_summary: { total: 1 } }
    if (url.pathname === '/api/asks/pending') json = { requests: [] }
    if (url.pathname === '/api/settings') json = { usage_enabled: false }
    if (url.pathname === '/api/windows') json = { windows: [{ index: 0, name: 'pi', active: active === 0 }, { index: 1, name: 'shell', active: active === 1 }] }
    if (url.pathname === '/api/switch-window') active = Number(url.searchParams.get('window'))
    if (url.pathname === '/api/pi-chat') json = available && url.searchParams.get('window') === '0' ? { available: true, binding, snapshot } : { available: false }
    if (url.pathname === '/api/pi-chat/events') return route.fulfill({ contentType: 'text/event-stream', body: 'event: snapshot\ndata: ' + JSON.stringify(snapshot) + '\n\n' })
    if (url.pathname === '/api/events') return route.abort()
    if (url.pathname.includes('artifacts')) json = { artifacts: [] }
    if (url.pathname === '/api/terminal/activity-receipt') json = { receipt: 'fixture-receipt' }
    return route.fulfill({ json })
  })
  await page.route(/^http:\/\/[^/]+\/terminal\//, route => {
    terminalRequests.push(route.request().url())
    return route.fulfill({ contentType: 'text/html', body: '<html><body>Terminal fixture</body></html>' })
  })
  await page.goto('/')
  await page.getByRole('button', { name: /^Chat test/ }).click()
  terminalRequests.activateWindow = index => { active = index }
  return terminalRequests
}

test.use({ viewport: { width: 390, height: 844 } })

test('Pi opens Chat without attaching a terminal; switching views preserves shared history', async ({ page }) => {
  const requests = await setup(page)
  await expect(page.getByText('A message from the terminal', { exact: true })).toBeVisible()
  await expect(page.getByLabel('Message Pi')).toBeVisible()
  expect(requests).toHaveLength(0)
  await page.getByRole('group', { name: 'Workspace view' }).getByRole('button', { name: 'Terminal', exact: true }).click()
  await expect(page.getByTitle('Terminal — chat-test')).toBeVisible()
  await page.getByRole('button', { name: 'Chat', exact: true }).click()
  await expect(page.getByText('The same conversation in Chat.', { exact: true })).toBeVisible()
  expect(await page.evaluate(() => document.documentElement.scrollWidth > innerWidth)).toBe(false)
})

test('shell tab retains the terminal and hides the Pi view toggle', async ({ page }) => {
  await setup(page)
  await expect(page.getByLabel('Message Pi')).toBeVisible()
  await page.getByRole('tab', { name: '1:shell', exact: true }).click()
  await expect(page.getByTitle('Terminal — chat-test')).toBeVisible()
  await expect(page.getByRole('button', { name: 'Chat', exact: true })).toHaveCount(0)
  await expect(page.getByLabel('terminal input composer')).toBeVisible()
})

test('explicit Terminal preference survives reopening the Pi tab', async ({ page }) => {
  await setup(page)
  await page.getByRole('group', { name: 'Workspace view' }).getByRole('button', { name: 'Terminal', exact: true }).click()
  await expect(page.getByTitle('Terminal — chat-test')).toBeVisible()
  await page.reload()
  await page.getByRole('button', { name: /^Chat test/ }).click()
  await expect(page.getByTitle('Terminal — chat-test')).toBeVisible()
  await expect(page.getByRole('button', { name: 'Chat', exact: true })).toBeVisible()
})

test('non-Pi session keeps existing terminal experience', async ({ page }) => {
  await setup(page, { available: false })
  await expect(page.getByLabel('terminal input composer')).toBeVisible()
  await expect(page.getByRole('button', { name: 'Chat', exact: true })).toHaveCount(0)
})

test('external window selection disables the old Pi composer even if new discovery fails', async ({ page }) => {
  const requests = await setup(page)
  await expect(page.getByLabel('Message Pi')).toBeVisible()
  await page.route('**/api/pi-chat?**', route => {
    if (new URL(route.request().url()).searchParams.get('window') === '1') return route.abort('timedout')
    return route.fallback()
  })
  requests.activateWindow(1)
  await expect(page.getByRole('tab', { name: '1:shell', exact: true })).toHaveAttribute('aria-selected', 'true', { timeout: 10000 })
  await expect(page.getByLabel('Message Pi')).toHaveCount(0)
  await expect(page.getByLabel('terminal input composer')).toBeVisible()
})
