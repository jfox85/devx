import { test, expect } from '@playwright/test'

// The open session is removed outside this page (its agent closed it).
const base = { branch: 'main', pinned: false, target_type: 'host', stale: {}, ports: {}, routes: {}, status: { priority: 5, color: 'green', badges: [], tmux_status: 'detached' }, project_alias: 'devx' }
const quiet = (name, title, hour) => ({ ...base, name, display_name: title, activity_at: `2026-09-04T${hour}:00:00Z` })
const waiting = (name, title, hour) => ({ ...quiet(name, title, hour), attention_flag: true, attention_kind: 'question', attention_reason: `${title}?`, attention_at: `2026-09-04T${hour}:30:00Z` })

async function mockAPI(page, sessions) {
  const state = { sessions, seen: [], holdDelete: null, holdList: null, deleteStatus: 204 }
  await page.addInitScript(() => localStorage.setItem('devx_authed', '1'))
  await page.route('**/api/**', async route => {
    const url = new URL(route.request().url())
    const method = route.request().method()
    let json = {}
    if (url.pathname === '/api/sessions' && method === 'DELETE') {
      await state.holdDelete
      return state.deleteStatus === 204 ? route.fulfill({ status: 204 }) : route.fulfill({ status: state.deleteStatus, json: { error: 'route sync failed' } })
    }
    if (url.pathname === '/api/sessions') {
      json = { sessions: state.sessions, stale_summary: { total: 0, clean: 0, needs_review: 0, broken: 0 } }
      await state.holdList
    }
    if (url.pathname === '/api/asks/pending') json = { requests: [] }
    if (url.pathname === '/api/settings') json = { artifact_trigger_key: 'Ctrl+Space', default_session_target: 'host', usage_enabled: false }
    if (url.pathname === '/api/sessions/seen') { state.seen.push(url.searchParams.get('name')); json = { still_flagged: true } }
    if (url.pathname === '/api/windows') json = { windows: [] }
    if (url.pathname === '/api/pi-chat') json = { available: false }
    if (url.pathname === '/api/events') return route.abort()
    if (url.pathname.includes('artifacts')) json = { artifacts: [] }
    if (url.pathname === '/api/terminal/activity-receipt') json = { receipt: 'fixture-receipt' }
    return route.fulfill({ json })
  })
  await page.route(/^https?:\/\/[^/]+\/terminal\//, route => route.fulfill({ contentType: 'text/html', body: '<html><body></body></html>' }))
  return state
}

const row = (page, title) => page.getByRole('listitem').filter({ hasText: title })
const notice = page => page.getByTestId('closed-notice')

test.describe('the open session is closed elsewhere', () => {
  test.use({ viewport: { width: 1280, height: 800 } })

  test('opens the top of Needs you and drops the dead terminal', async ({ page }) => {
    const api = await mockAPI(page, [quiet('alpha', 'Alpha', '12'), waiting('beta', 'Beta', '10'), waiting('gamma', 'Gamma', '11')])
    await page.goto('/')
    await page.getByRole('button', { name: /^Alpha/ }).click()
    await expect(page.locator('iframe[title="Terminal — alpha"]')).toHaveCount(1)
    api.sessions = api.sessions.filter(s => s.name !== 'alpha')
    await expect(row(page, 'Gamma')).toHaveAttribute('aria-current', 'true', { timeout: 10_000 })
    await expect(notice(page)).toHaveText('Alpha was closed. Opened Gamma.')
    await expect(page.locator('iframe[title="Terminal — alpha"]')).toHaveCount(0)
    await expect(page.locator('iframe[title="Terminal — gamma"]')).toHaveCount(1)
  })

  test('with nothing waiting it goes back to the empty view', async ({ page }) => {
    const api = await mockAPI(page, [quiet('alpha', 'Alpha', '12'), quiet('beta', 'Beta', '10')])
    await page.goto('/')
    await page.getByRole('button', { name: /^Alpha/ }).click()
    api.sessions = api.sessions.filter(s => s.name !== 'alpha')
    await expect(page.getByText('select a session')).toBeVisible({ timeout: 10_000 })
    await expect(notice(page)).toHaveText('Alpha was closed.')
    await expect(page.locator('iframe')).toHaveCount(0)
  })

  test('in a hidden tab it waits, so the next session is not marked seen', async ({ page }) => {
    const api = await mockAPI(page, [quiet('alpha', 'Alpha', '12'), waiting('beta', 'Beta', '10')])
    await page.goto('/')
    await page.getByRole('button', { name: /^Alpha/ }).click()
    api.sessions = api.sessions.filter(s => s.name !== 'alpha')
    // Start a reload, then hide the tab before its answer arrives.
    await page.evaluate(() => {
      Object.defineProperty(document, 'hidden', { configurable: true, get: () => window.testHidden })
      window.testHidden = false
      document.dispatchEvent(new Event('visibilitychange'))
      window.testHidden = true
    })
    await expect(row(page, 'Alpha')).toHaveCount(0)
    expect(api.seen).toEqual([])
    await page.evaluate(() => {
      window.testHidden = false
      document.dispatchEvent(new Event('visibilitychange'))
    })
    await expect(row(page, 'Beta')).toHaveAttribute('aria-current', 'true')
    await expect.poll(() => api.seen).toEqual(['beta'])
  })

  test('a list requested before the session was opened does not close it', async ({ page }) => {
    const alpha = quiet('alpha', 'Alpha', '12'), beta = quiet('beta', 'Beta', '10')
    const api = await mockAPI(page, [alpha, beta])
    await page.goto('/')
    await expect(row(page, 'Beta')).toBeVisible()
    // This answer was read before Beta existed, and arrives after it is opened.
    let release
    api.holdList = new Promise(resolve => { release = resolve })
    api.sessions = [alpha]
    const isList = r => new URL(r.url()).pathname === '/api/sessions'
    const asked = page.waitForRequest(isList)
    await page.evaluate(() => document.dispatchEvent(new Event('visibilitychange')))
    await asked
    await page.getByRole('button', { name: /^Beta/ }).click()
    const answered = page.waitForResponse(isList)
    api.sessions = [alpha, beta]
    api.holdList = null
    release()
    await answered
    await page.waitForTimeout(300)
    await expect(notice(page)).toHaveCount(0)
    await expect(page.locator('iframe[title="Terminal — beta"]')).toHaveCount(1)
  })

  test('a sidebar delete that fails after removing it still moves on', async ({ page }) => {
    const api = await mockAPI(page, [quiet('alpha', 'Alpha', '12'), waiting('beta', 'Beta', '10')])
    api.deleteStatus = 500
    await page.goto('/')
    await page.getByRole('button', { name: /^Alpha/ }).click()
    let release
    api.holdDelete = new Promise(resolve => { release = resolve })
    await row(page, 'Alpha').hover()
    const remove = row(page, 'Alpha').getByRole('button', { name: /delete/i })
    await remove.click()
    await remove.click()
    api.sessions = api.sessions.filter(s => s.name !== 'alpha')
    await expect(row(page, 'Alpha')).toHaveCount(0, { timeout: 10_000 })
    expect(api.seen).toEqual([])
    release()
    await expect(row(page, 'Beta')).toHaveAttribute('aria-current', 'true', { timeout: 10_000 })
  })

  test('deleting it from the sidebar does not jump to another session', async ({ page }) => {
    const api = await mockAPI(page, [quiet('alpha', 'Alpha', '12'), waiting('beta', 'Beta', '10')])
    await page.goto('/')
    await page.getByRole('button', { name: /^Alpha/ }).click()
    let release
    api.holdDelete = new Promise(resolve => { release = resolve })
    await row(page, 'Alpha').hover()
    const remove = row(page, 'Alpha').getByRole('button', { name: /delete/i })
    await remove.click()
    await remove.click()
    // A poll sees it gone before the delete request answers.
    api.sessions = api.sessions.filter(s => s.name !== 'alpha')
    await expect(row(page, 'Alpha')).toHaveCount(0, { timeout: 10_000 })
    release()
    await expect(page.getByText('select a session')).toBeVisible()
    await expect(notice(page)).toHaveCount(0)
    expect(api.seen).toEqual([])
  })
})

test.describe('the open session is closed elsewhere, on a phone', () => {
  test.use({ viewport: { width: 390, height: 844 } })

  test('with nothing waiting it returns to the session list', async ({ page }) => {
    const api = await mockAPI(page, [quiet('alpha', 'Alpha', '12'), quiet('beta', 'Beta', '10')])
    await page.goto('/')
    await page.getByRole('button', { name: /^Alpha/ }).click()
    await expect(row(page, 'Beta')).toBeHidden()
    api.sessions = api.sessions.filter(s => s.name !== 'alpha')
    await expect(row(page, 'Beta')).toBeVisible({ timeout: 10_000 })
    await expect(notice(page)).toHaveText('Alpha was closed.')
  })
})
