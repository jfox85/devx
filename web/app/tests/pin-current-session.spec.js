import { test, expect } from '@playwright/test'

const fixtures = [
  { name: 'alpha', display_name: 'Alpha', project_alias: 'alpha', branch: 'main', pinned: false, activity_at: '2026-09-04T12:00:00Z', last_opened_at: '2026-09-04T12:00:00Z', target_type: 'host', status: { priority: 5, color: 'green', badges: [] }, stale: {}, ports: {}, routes: {} },
  { name: 'beta', display_name: 'Beta', project_alias: 'beta', branch: 'main', pinned: false, activity_at: '2026-09-04T11:00:00Z', last_opened_at: '2026-09-04T11:00:00Z', target_type: 'host', status: { priority: 5, color: 'green', badges: [] }, stale: {}, ports: {}, routes: {} },
]

async function mockAPI(page) {
  let sessions = structuredClone(fixtures)
  const pinWrites = []
  let failNextPin = false
  await page.addInitScript(() => localStorage.setItem('devx_authed', '1'))
  await page.route('**/api/sessions', route => {
    if (route.request().method() !== 'GET') return route.continue()
    return route.fulfill({ json: { sessions, stale_summary: { total: sessions.length, clean: 0, needs_review: 0, broken: 0 } } })
  })
  await page.route(/\/api\/sessions\/pin\?name=.+$/, async route => {
    if (failNextPin) {
      failNextPin = false
      return route.fulfill({ status: 500, json: { error: 'pin failed' } })
    }
    const name = new URL(route.request().url()).searchParams.get('name')
    const pinned = route.request().method() === 'POST'
    sessions = sessions.map(s => s.name === name ? { ...s, pinned } : s)
    pinWrites.push({ name, pinned })
    return route.fulfill({ status: 204 })
  })
  await page.route('**/api/asks/pending', route => route.fulfill({ json: { requests: [] } }))
  await page.route('**/api/settings', route => route.fulfill({ json: { artifact_trigger_key: 'Ctrl+Space', default_session_target: 'host', usage_enabled: false } }))
  await page.route('**/api/usage', route => route.fulfill({ json: { state: 'disabled', message: '', updated_at: '', providers: [] } }))
  await page.route('**/api/events', route => route.abort())
  await page.route('**/api/windows*', route => route.fulfill({ json: { windows: [] } }))
  await page.route('**/api/active-pane*', route => route.fulfill({ json: { pane: null } }))
  await page.route('**/api/terminal/activity-receipt', route => route.fulfill({ json: { receipt: 'test-receipt' } }))
  await page.route('**/api/sessions/activity', route => route.fulfill({ status: 204 }))
  await page.route('**/api/refresh*', route => route.fulfill({ status: 200, json: {} }))
  await page.route('**/api/terminal/prewarm', route => route.fulfill({ json: { ready: false } }))
  await page.route(/^https?:\/\/[^/]+\/terminal\//, route => route.fulfill({ contentType: 'text/html', body: '<html><body></body></html>' }))
  return { pinWrites, failNextPin: () => { failNextPin = true } }
}

test.describe('pin current session — mobile', () => {
  test.use({ viewport: { width: 390, height: 844 } })

  test('pin toggle in the terminal bar pins/unpins the open session', async ({ page }) => {
    const api = await mockAPI(page)
    await page.goto('/')
    await page.getByRole('button', { name: /^Beta/ }).click()

    const pin = page.getByRole('button', { name: 'Pin Beta' }).filter({ visible: true })
    await expect(pin).toHaveCount(1)
    await expect(pin).toHaveAttribute('aria-pressed', 'false')
    const box = await pin.boundingBox()
    expect(box.width).toBeGreaterThanOrEqual(44)

    await pin.click()
    const unpin = page.getByRole('button', { name: 'Unpin Beta' }).filter({ visible: true })
    await expect(unpin).toHaveAttribute('aria-pressed', 'true')
    expect(api.pinWrites).toEqual([{ name: 'beta', pinned: true }])

    // Back on the list, Beta now leads the Pinned section.
    await page.getByRole('button', { name: 'Back to session list' }).click()
    await expect(page.getByRole('list', { name: 'Pinned' })).toContainText('Beta')

    await page.getByRole('button', { name: /^Beta/ }).click()
    await page.getByRole('button', { name: 'Unpin Beta' }).filter({ visible: true }).click()
    await expect(page.getByRole('button', { name: 'Pin Beta' }).filter({ visible: true })).toHaveAttribute('aria-pressed', 'false')
    expect(api.pinWrites).toEqual([{ name: 'beta', pinned: true }, { name: 'beta', pinned: false }])
  })

  test('failed pin rolls back and surfaces an error', async ({ page }) => {
    const api = await mockAPI(page)
    await page.goto('/')
    await page.getByRole('button', { name: /^Alpha/ }).click()
    api.failNextPin()
    await page.getByRole('button', { name: 'Pin Alpha' }).filter({ visible: true }).click()
    await expect(page.getByRole('alert').filter({ hasText: 'pin' })).toBeVisible()
    await expect(page.getByRole('button', { name: 'Pin Alpha' }).filter({ visible: true })).toHaveAttribute('aria-pressed', 'false')
  })
})

test.describe('pin current session — desktop', () => {
  test.use({ viewport: { width: 1280, height: 800 } })

  test('header pin toggle syncs with the sidebar row', async ({ page }) => {
    await mockAPI(page)
    await page.goto('/')
    await page.getByRole('button', { name: /^Alpha/ }).click()
    const headerPin = page.getByLabel('Session facts').locator('..').getByRole('button', { name: 'Pin Alpha' })
    await headerPin.click()
    // The open session stays on top in Open; its row shows the pin.
    await expect(page.getByRole('list', { name: 'Open' })).toContainText('Alpha')
    await expect(page.getByRole('button', { name: 'Unpin Alpha' }).filter({ visible: true })).toHaveCount(2)
  })
})
