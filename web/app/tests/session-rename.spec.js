import { test, expect } from '@playwright/test'

const base = { branch: 'main', pinned: false, target_type: 'host', stale: {}, ports: {}, routes: {}, status: { priority: 5, color: 'green', badges: [] } }
const fixtures = [
  { ...base, name: 'alpha', display_name: 'Alpha', project_alias: 'devx', activity_at: '2026-09-04T12:00:00Z' },
  { ...base, name: 'beta', display_name: 'Beta', project_alias: 'devx', activity_at: '2026-09-04T11:00:00Z' },
  { ...base, name: 'gamma', display_name: 'Gamma', project_alias: 'devx', activity_at: '2026-09-04T10:00:00Z' },
]

async function mockAPI(page) {
  let sessions = structuredClone(fixtures)
  const renames = []
  let failNext = false
  let hold = null
  await page.addInitScript(() => localStorage.setItem('devx_authed', '1'))
  await page.route('**/api/**', async route => {
    const url = new URL(route.request().url())
    let json = {}
    if (url.pathname === '/api/events') return route.abort()
    if (url.pathname === '/api/sessions/rename') {
      if (hold) await hold
      if (failNext) {
        failNext = false
        return route.fulfill({ status: 500, json: { error: 'could not save the name' } })
      }
      const name = url.searchParams.get('name')
      const displayName = url.searchParams.get('display_name')
      renames.push({ name, displayName })
      sessions = sessions.map(item => item.name === name ? { ...item, display_name: displayName || '' } : item)
      return route.fulfill({ status: 204 })
    }
    if (url.pathname === '/api/sessions') json = { sessions, stale_summary: { total: sessions.length, clean: 0, needs_review: 0, broken: 0 } }
    if (url.pathname === '/api/asks/pending') json = { requests: [] }
    if (url.pathname === '/api/settings') json = { artifact_trigger_key: 'Ctrl+Space', default_session_target: 'host', usage_enabled: false }
    if (url.pathname === '/api/windows') json = { windows: [{ index: 0, name: 'pi', active: true }, { index: 1, name: 'shell', active: false }] }
    if (url.pathname === '/api/pi-chat') json = { available: false }
    if (url.pathname.includes('artifacts')) json = { artifacts: [] }
    if (url.pathname === '/api/terminal/activity-receipt') json = { receipt: 'fixture-receipt' }
    if (url.pathname === '/api/terminal/prewarm') json = { ready: false }
    return route.fulfill({ json })
  })
  await page.route(/^https?:\/\/[^/]+\/terminal\//, route => route.fulfill({ contentType: 'text/html', body: '<html><body><textarea class="xterm-helper-textarea"></textarea></body></html>' }))
  return {
    renames,
    failNextRename: () => { failNext = true },
    holdRename: () => { let release; hold = new Promise(resolve => { release = resolve }); return release },
  }
}

test.describe('rename a session — mobile', () => {
  test.use({ viewport: { width: 390, height: 844 } })

  async function openBeta(page) {
    await page.goto('/')
    await page.locator('[data-session-row="beta"]').click()
    return page.getByRole('group', { name: 'Session header' })
  }

  test('the header names the open session and renames it', async ({ page }) => {
    const api = await mockAPI(page)
    const header = await openBeta(page)
    // The name shows even when tmux tabs fill the row below.
    await expect(page.getByRole('tab', { name: '0:pi' })).toBeVisible()
    await expect(header.getByText('Beta', { exact: true })).toBeVisible()
    for (const name of ['Back to session list', 'Rename Beta', 'Session actions']) {
      const box = await header.getByRole('button', { name }).boundingBox()
      expect(box.width).toBeGreaterThanOrEqual(44)
      expect(box.height).toBeGreaterThanOrEqual(44)
    }
    await header.getByRole('button', { name: 'Rename Beta' }).click()
    const input = header.getByRole('textbox', { name: 'Rename Beta' })
    await expect(input).toBeFocused()
    await page.waitForTimeout(900)
    await expect(input).toBeFocused()
    const long = 'Search page with a name much too long to fit across a phone screen'
    await page.keyboard.type(long)
    await header.getByRole('button', { name: 'Save' }).click()
    await expect(header.getByText(long)).toBeVisible()
    expect(await page.evaluate(() => document.documentElement.scrollWidth > innerWidth)).toBe(false)
    expect(api.renames).toEqual([{ name: 'beta', displayName: long }])
    await header.getByRole('button', { name: 'Back to session list' }).click()
    await expect(page.locator('[data-session-row="beta"]')).toHaveText(long)
  })

  test('the actions menu can start a rename', async ({ page }) => {
    await mockAPI(page)
    const header = await openBeta(page)
    await header.getByRole('button', { name: 'Session actions' }).click()
    await header.getByRole('menuitem', { name: 'Rename session' }).click()
    await expect(header.getByRole('textbox', { name: 'Rename Beta' })).toBeFocused()
    await expect(page.getByRole('menu')).toHaveCount(0)
  })

  test('the name cannot be changed or cancelled while it is being saved', async ({ page }) => {
    const api = await mockAPI(page)
    const header = await openBeta(page)
    await header.getByRole('button', { name: 'Rename Beta' }).click()
    const input = header.getByRole('textbox', { name: 'Rename Beta' })
    await input.fill('Search page')
    const release = api.holdRename()
    await input.press('Enter')
    await expect(header.getByRole('button', { name: 'Saving…' })).toBeDisabled()
    await page.keyboard.type(' lost')
    await page.keyboard.press('Escape')
    await expect(input).toHaveValue('Search page')
    release()
    await expect(header.getByText('Search page', { exact: true })).toBeVisible()
    expect(api.renames).toEqual([{ name: 'beta', displayName: 'Search page' }])
  })

  test('a failed rename keeps what was typed, and cancel restores the name', async ({ page }) => {
    const api = await mockAPI(page)
    const header = await openBeta(page)
    await header.getByRole('button', { name: 'Rename Beta' }).click()
    const input = header.getByRole('textbox', { name: 'Rename Beta' })
    await input.fill('Search page')
    api.failNextRename()
    await input.press('Enter')
    await expect(header.getByRole('alert')).toHaveText('could not save the name')
    await expect(input).toHaveValue('Search page')
    await header.getByRole('button', { name: 'Cancel rename' }).click()
    await expect(header.getByText('Beta', { exact: true })).toBeVisible()
    expect(api.renames).toEqual([])
  })
})

test.describe('rename a session — desktop', () => {
  test.use({ viewport: { width: 1280, height: 800 } })

  test('double-clicking a name renames that session, even though opening it moves its row', async ({ page }) => {
    const api = await mockAPI(page)
    await page.goto('/')
    const box = await page.locator('[data-session-row="gamma"]').boundingBox()
    // Real clicks at one spot, as a person makes them: the list moves between.
    const x = box.x + 20, y = box.y + box.height / 2
    await page.mouse.click(x, y)
    await page.waitForTimeout(120)
    // mouse.click with clickCount 2 would send a whole extra click first.
    await page.mouse.down({ clickCount: 2 })
    await page.mouse.up({ clickCount: 2 })
    const input = page.getByRole('textbox', { name: 'Rename Gamma' })
    await expect(input).toBeFocused()
    // Opening the session retries terminal focus for a while; the box keeps it.
    await page.waitForTimeout(900)
    await expect(input).toBeFocused()
    await page.keyboard.press('ControlOrMeta+a')
    await page.keyboard.type('Billing fix')
    await page.keyboard.press('Enter')
    await expect(page.locator('[data-session-row="gamma"]')).toHaveText('Billing fix')
    expect(api.renames).toEqual([{ name: 'gamma', displayName: 'Billing fix' }])
  })

  test('scrolling between two clicks makes them separate clicks', async ({ page }) => {
    await mockAPI(page)
    await page.goto('/')
    const box = await page.locator('[data-session-row="gamma"]').boundingBox()
    await page.mouse.click(box.x + 20, box.y + box.height / 2)
    await page.mouse.wheel(0, 40)
    await page.mouse.down({ clickCount: 2 })
    await page.mouse.up({ clickCount: 2 })
    await page.waitForTimeout(200)
    await expect(page.getByRole('textbox', { name: /^Rename/ })).toHaveCount(0)
  })

  test('the rename button edits the name without opening the session', async ({ page }) => {
    const api = await mockAPI(page)
    await page.goto('/')
    const row = page.getByRole('listitem').filter({ hasText: 'Beta' })
    await row.hover()
    await row.getByRole('button', { name: 'Rename Beta' }).click()
    const input = page.getByRole('textbox', { name: 'Rename Beta' })
    await expect(input).toBeFocused()
    // The old name is selected, so typing replaces it.
    await page.keyboard.type('Search page')
    await page.keyboard.press('Enter')
    await expect(page.locator('[data-session-row="beta"]')).toHaveText('Search page')
    await expect(page.locator('[aria-current="true"]')).toHaveCount(0)
    expect(api.renames).toEqual([{ name: 'beta', displayName: 'Search page' }])
  })

  test('Escape leaves the name alone', async ({ page }) => {
    const api = await mockAPI(page)
    await page.goto('/')
    const row = page.getByRole('listitem').filter({ hasText: 'Beta' })
    await row.hover()
    await row.getByRole('button', { name: 'Rename Beta' }).click()
    await expect(page.getByRole('textbox', { name: 'Rename Beta' })).toBeFocused()
    await page.keyboard.type('Nope')
    await page.keyboard.press('Escape')
    await expect(page.locator('[data-session-row="beta"]')).toHaveText('Beta')
    expect(api.renames).toEqual([])
  })
})
