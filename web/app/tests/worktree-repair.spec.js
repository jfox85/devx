import { test, expect } from '@playwright/test'

const base = { project_alias: 'redline', branch: 'main', pinned: false, activity_at: '2026-09-04T12:00:00Z', last_opened_at: '2026-09-04T12:00:00Z', target_type: 'host', status: { priority: 5, color: 'green', badges: [] }, stale: {}, ports: {}, routes: {} }
const fixtures = [
  { ...base, name: 'gone-empty', display_name: 'Gone empty' },
  { ...base, name: 'gone-work', display_name: 'Gone with work' },
  { ...base, name: 'healthy', display_name: 'Healthy' },
]
const diagnoses = {
  'gone-empty': { kind: 'nothing_left', local_branch: false },
  'gone-work': { kind: 'unmerged_branch', local_branch: true, ahead: 3, main_branch: 'origin/main' },
}

async function mockAPI(page) {
  let sessions = structuredClone(fixtures)
  const calls = []
  let terminalLoads = 0
  const goneLater = new Set()
  await page.addInitScript(() => localStorage.setItem('devx_authed', '1'))
  await page.route('**/api/sessions', route => route.request().method() === 'GET'
    ? route.fulfill({ json: { sessions, stale_summary: { total: sessions.length, clean: 0, needs_review: 0, broken: 0 } } })
    : route.continue())
  await page.route(/\/api\/sessions\/repair\?/, route => {
    const url = new URL(route.request().url())
    const name = url.searchParams.get('name')
    const method = route.request().method()
    if (method === 'GET') {
      return diagnoses[name] ? route.fulfill({ json: diagnoses[name] }) : route.fulfill({ status: 404, json: { error: 'nothing to repair' } })
    }
    const action = url.searchParams.get('action')
    calls.push(`${action} ${name}${url.searchParams.get('discard') ? ' discard' : ''}`)
    if (action === 'remove') {
      sessions = sessions.filter(s => s.name !== name)
      return route.fulfill({ status: 204 })
    }
    delete diagnoses[name]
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
  await page.route('**/api/sessions/seen*', route => route.fulfill({ json: { flagged: false } }))
  await page.route('**/api/refresh*', route => route.fulfill({ status: 200, json: {} }))
  await page.route('**/api/terminal/prewarm', route => route.fulfill({ json: { ready: false } }))
  await page.route(/^https?:\/\/[^/]+\/terminal\//, route => {
    terminalLoads++
    const name = decodeURIComponent(new URL(route.request().url()).pathname.split('/')[2] || '')
    if (goneLater.has(name)) return route.fulfill({ status: 409, contentType: 'application/json', body: JSON.stringify({ error: "this session's worktree folder is gone", code: 'worktree_missing' }) })
    return route.fulfill({ contentType: 'text/html', body: '<html><body>terminal</body></html>' })
  })
  return { calls, terminalLoads: () => terminalLoads, goneLater }
}

test.use({ viewport: { width: 1280, height: 800 } })

test('a session with nothing left offers to remove it instead of a raw error', async ({ page }) => {
  const api = await mockAPI(page)
  await page.goto('/')
  await page.getByRole('button', { name: /^Gone empty/ }).click()
  const panel = page.getByRole('region', { name: 'Worktree missing' })
  await expect(panel).toContainText('worktree folder is gone')
  await expect(panel).toContainText('Nothing is left to lose')
  await expect(panel.getByRole('button', { name: 'Restore worktree' })).toHaveCount(0)
  // The panel takes the terminal's place.
  await expect(page.getByTitle('Terminal — gone-empty')).toHaveCount(0)
  await panel.getByRole('button', { name: 'Remove session' }).click()
  await expect(page.locator('[data-session-sidebar]').getByText('Gone empty')).toHaveCount(0)
  expect(api.calls).toEqual(['remove gone-empty'])
})

test('a session whose branch has work offers restore, and removal needs a second click', async ({ page }) => {
  const api = await mockAPI(page)
  await page.goto('/')
  await page.getByRole('button', { name: /^Gone with work/ }).click()
  const panel = page.getByRole('region', { name: 'Worktree missing' })
  await expect(panel).toContainText('3 commits that are not on main')
  // Removing asks again and says what is lost.
  await panel.getByRole('button', { name: 'Remove session' }).click()
  await expect(panel).toContainText('The branch and its 3 commits stay in git')
  expect(api.calls).toEqual([])
  await panel.getByRole('button', { name: 'Cancel' }).click()

  await panel.getByRole('button', { name: 'Restore worktree' }).click()
  await expect(page.getByRole('region', { name: 'Worktree missing' })).toHaveCount(0)
  await expect.poll(() => api.terminalLoads()).toBeGreaterThan(0)
  expect(api.calls).toEqual(['restore gone-work'])
})

test('a healthy session opens its terminal as before', async ({ page }) => {
  const api = await mockAPI(page)
  await page.goto('/')
  await page.getByRole('button', { name: /^Healthy/ }).click()
  await expect.poll(() => api.terminalLoads()).toBeGreaterThan(0)
  await expect(page.getByRole('region', { name: 'Worktree missing' })).toHaveCount(0)
})

test('a worktree that disappears after the first check still shows the repair panel', async ({ page }) => {
  const api = await mockAPI(page)
  // The first check says healthy; then the terminal answers worktree_missing.
  let checks = 0
  await page.route(/\/api\/sessions\/repair\?name=healthy$/, route => {
    checks++
    return checks === 1
      ? route.fulfill({ status: 404, json: { error: 'nothing to repair' } })
      : route.fulfill({ json: { kind: 'nothing_left', local_branch: false } })
  })
  api.goneLater.add('healthy')
  await page.goto('/')
  await page.getByRole('button', { name: /^Healthy/ }).click()
  await expect(page.getByRole('region', { name: 'Worktree missing' })).toBeVisible()
})

test('a branch whose merge status is unknown can still be restored', async ({ page }) => {
  const api = await mockAPI(page)
  await page.route(/\/api\/sessions\/repair\?name=healthy$/, route => route.request().method() === 'GET'
    ? route.fulfill({ json: { kind: 'unknown', local_branch: true, reason: 'the repository has no main or master branch to compare with' } })
    : route.fallback())
  await page.goto('/')
  await page.getByRole('button', { name: /^Healthy/ }).click()
  const panel = page.getByRole('region', { name: 'Worktree missing' })
  await expect(panel).toContainText("can't tell what is left")
  await panel.getByRole('button', { name: 'Restore worktree' }).click()
  await expect.poll(() => api.calls).toEqual(['restore healthy'])
})

test('an agent-made session or one DevX cannot read says so, and removal asks again', async ({ page }) => {
  const api = await mockAPI(page)
  await page.route(/\/api\/sessions\/repair\?name=healthy$/, route => route.request().method() === 'GET'
    ? route.fulfill({ json: { kind: 'unknown', reason: 'the project folder /Volumes/ext/repo is not there', local_only_agent: 'pa_123' } })
    : route.fallback())
  await page.goto('/')
  await page.getByRole('button', { name: /^Healthy/ }).click()
  const panel = page.getByRole('region', { name: 'Worktree missing' })
  await expect(panel).toContainText("can't tell what is left")
  await expect(panel).toContainText('/Volumes/ext/repo')
  await expect(panel).toContainText('agent pa_123')
  await expect(panel.getByRole('button', { name: 'Restore worktree' })).toHaveCount(0)
  await panel.getByRole('button', { name: 'Remove session' }).click()
  await expect(panel).toContainText('only the session is removed')
  expect(api.calls).toEqual([])
})
