import { test, expect } from '@playwright/test'

const fixtures = [
  { name: 'older-alpha', display_name: 'Older alpha', project_alias: 'alpha', branch: 'main', pinned: false, activity_at: '2026-08-18T10:00:00Z', last_opened_at: '2026-08-18T10:00:00Z', target_type: 'host', status: { priority: 5, color: 'green', badges: [] }, stale: {}, ports: {}, routes: {} },
  { name: 'newer-beta', display_name: 'Newer beta', project_alias: 'beta', branch: 'main', pinned: false, activity_at: '2026-08-18T12:00:00Z', last_opened_at: '2026-08-18T12:00:00Z', target_type: 'host', status: { priority: 5, color: 'green', badges: [] }, stale: {}, ports: {}, routes: { api: 'api.localhost' } },
]

async function mockSessionAPI(page) {
  let sessions = structuredClone(fixtures)
  let pinWrites = 0
  let failNextPin = false
  let failNextSessions = false
  await page.addInitScript(() => localStorage.setItem('devx_authed', '1'))
  await page.route('**/api/sessions', async route => {
    if (route.request().method() === 'GET') {
      if (failNextSessions) {
        failNextSessions = false
        await route.fulfill({ status: 500, json: { error: 'temporary load failure' } })
        return
      }
      await route.fulfill({ json: { sessions, stale_summary: { total: sessions.length, clean: 0, needs_review: 0, broken: 0 } } })
      return
    }
    await route.continue()
  })
  await page.route(/\/api\/sessions\/pin\?name=.+$/, async route => {
    const name = new URL(route.request().url()).searchParams.get('name')
    if (failNextPin) {
      failNextPin = false
      await route.fulfill({ status: 500, json: { error: 'pin failed' } })
      return
    }
    const pinned = route.request().method() === 'POST'
    sessions = sessions.map(item => item.name === name ? { ...item, pinned } : item)
    pinWrites++
    await route.fulfill({ status: 204 })
  })
  await page.route('**/api/asks/pending', route => route.fulfill({ json: { requests: [] } }))
  await page.route('**/api/settings', route => route.fulfill({ json: { artifact_trigger_key: 'Ctrl+Space', default_session_target: 'host', usage_enabled: false } }))
  await page.route('**/api/usage', route => route.fulfill({ json: { state: 'disabled', message: '', updated_at: '', providers: [] } }))
  await page.route('**/api/events', route => route.abort())
  return {
    pinWrites: () => pinWrites,
    failNextPin: () => { failNextPin = true },
    failNextSessions: () => { failNextSessions = true },
  }
}

test('recent/projects preference and pinning remain deterministic', async ({ page }) => {
  const state = await mockSessionAPI(page)
  await page.goto('/')

  await expect(page.getByRole('group', { name: 'Session view' })).toBeVisible()
  await expect(page.getByRole('button', { name: 'Recent' })).toHaveAttribute('aria-pressed', 'true')
  await expect(page.getByRole('list', { name: 'Recent' })).toBeVisible()
  const rows = page.getByRole('listitem')
  await expect(rows.nth(0)).toContainText('Newer beta')
  await expect(rows.nth(1)).toContainText('Older alpha')
  await page.getByTitle('services').first().click()
  await expect(page.getByRole('listitem', { name: 'Services for Newer beta' })).toBeVisible()

  await page.getByRole('button', { name: 'Projects' }).click()
  await page.reload()
  await expect(page.getByRole('button', { name: 'Projects' })).toHaveAttribute('aria-pressed', 'true')

  await page.getByRole('button', { name: 'Pin Older alpha' }).click()
  await expect(page.getByRole('list', { name: 'Pinned' })).toBeVisible()
  await expect(page.getByRole('button', { name: 'Unpin Older alpha' })).toBeFocused()
  await expect(page.getByRole('listitem')).toHaveCount(2)
  expect(state.pinWrites()).toBe(1)

  await page.keyboard.press('Control+p')
  const switcherRows = page.locator('[aria-label="session switcher results"] button')
  await expect(switcherRows.first()).toContainText('Older alpha')
  await page.keyboard.press('Escape')

  state.failNextPin()
  await page.getByRole('button', { name: 'Pin Newer beta' }).click()
  await expect(page.getByRole('button', { name: 'Pin Newer beta' })).toBeVisible()
  await expect(page.getByRole('alert')).toContainText('pin failed')

  const search = page.getByLabel('filter sessions')
  await search.fill('Older ')
  await search.press('Shift+P')
  await expect(search).toHaveValue('Older P')
  expect(state.pinWrites()).toBe(1)
})

test('a full session list load prunes stored composer drafts/history for sessions that no longer exist', async ({ page }) => {
  await mockSessionAPI(page)
  await page.addInitScript(() => {
    localStorage.setItem('devx_composer_v1:older-alpha', JSON.stringify({ draft: 'still here' }))
    localStorage.setItem('devx_composer_v1:deleted-gone', JSON.stringify({ draft: 'should be pruned' }))
  })
  await page.goto('/')
  await expect(page.getByRole('listitem')).toHaveCount(2)

  await expect.poll(async () => page.evaluate(() => localStorage.getItem('devx_composer_v1:deleted-gone'))).toBeNull()
  // A session still present in the (authoritative, unpaginated) list is untouched.
  expect(await page.evaluate(() => localStorage.getItem('devx_composer_v1:older-alpha'))).not.toBeNull()
})

test('failed initial load offers a working retry', async ({ page }) => {
  const state = await mockSessionAPI(page)
  state.failNextSessions()
  await page.goto('/')
  await expect(page.getByRole('alert')).toContainText('temporary load failure')
  await page.getByRole('button', { name: 'Retry' }).click()
  await expect(page.getByRole('listitem')).toHaveCount(2)
})

test('an action error is not wiped by the good load that follows an earlier load failure', async ({ page }) => {
  const state = await mockSessionAPI(page)
  await page.route(/\/api\/sessions\?name=/, route => route.request().method() === 'DELETE'
    ? route.fulfill({ status: 500, json: { error: 'delete failed' } })
    : route.fallback())
  await page.setViewportSize({ width: 1280, height: 800 })
  await page.goto('/')
  await expect(page.getByRole('listitem')).toHaveCount(2)
  // A background load fails; the rows stay on screen.
  state.failNextSessions()
  const failed = page.waitForResponse(response => response.url().endsWith('/api/sessions') && response.status() === 500)
  await page.evaluate(() => document.dispatchEvent(new Event('visibilitychange')))
  await failed
  await expect(page.getByRole('alert').filter({ hasText: 'temporary load failure' })).toBeVisible()
  // Then a delete fails.
  const remove = page.getByRole('button', { name: 'delete older-alpha' })
  await remove.click()
  await remove.click()
  const alert = page.getByRole('alert').filter({ hasText: 'Failed to delete session: 500' })
  await expect(alert).toBeVisible()
  // The next load works; the rename error is still there.
  const ok = page.waitForResponse(response => response.url().endsWith('/api/sessions') && response.status() === 200)
  await page.evaluate(() => document.dispatchEvent(new Event('visibilitychange')))
  await ok
  await expect(alert).toBeVisible()
})

test('mobile rows preserve session names and 44px touch targets', async ({ page }) => {
  await page.setViewportSize({ width: 390, height: 844 })
  await mockSessionAPI(page)
  await page.goto('/')
  const viewButton = page.getByRole('button', { name: 'Recent' })
  const row = page.getByRole('listitem').filter({ hasText: 'Newer beta' })
  const pinButton = row.getByRole('button', { name: 'Pin Newer beta' })
  const nameButton = row.getByRole('button', { name: /^Newer beta/ })
  const projectChip = row.getByText('beta', { exact: true })
  const targetChip = row.getByTitle('Target: host')
  const [viewBox, pinBox, nameBox, projectBox] = await Promise.all([
    viewButton.boundingBox(),
    pinButton.boundingBox(),
    nameButton.boundingBox(),
    projectChip.boundingBox(),
  ])
  expect(viewBox.height).toBeGreaterThanOrEqual(44)
  expect(pinBox.height).toBeGreaterThanOrEqual(44)
  expect(pinBox.width).toBeGreaterThanOrEqual(44)
  expect(nameBox.width).toBeGreaterThanOrEqual(128)
  expect(nameBox.height).toBeGreaterThanOrEqual(44)
  expect(projectBox.y).toBeGreaterThan(nameBox.y)
  await expect(targetChip).toBeHidden()
})

test('desktop sidebar rows keep session names readable on two lines', async ({ page }) => {
  await page.setViewportSize({ width: 1280, height: 720 })
  await mockSessionAPI(page)
  await page.goto('/')
  const row = page.getByRole('listitem').filter({ hasText: 'Newer beta' })
  const nameButton = row.getByRole('button', { name: /^Newer beta/ })
  await expect(nameButton).toBeVisible()
  const projectChip = row.getByText('beta', { exact: true })
  const targetChip = row.getByTitle('Target: host')
  const [nameBox, projectBox] = await Promise.all([
    nameButton.boundingBox(),
    projectChip.boundingBox(),
  ])
  // The desktop sidebar is ~288px wide; a readable name needs most of it.
  expect(nameBox.width).toBeGreaterThanOrEqual(128)
  // Metadata stays on a second line so it cannot squeeze the name.
  expect(projectBox.y).toBeGreaterThan(nameBox.y)
  // Desktop keeps the extra controls that mobile hides.
  await expect(targetChip).toBeVisible()
})

test('projects view keeps single-line rows without metadata lines', async ({ page }) => {
  await page.setViewportSize({ width: 1280, height: 720 })
  await mockSessionAPI(page)
  await page.goto('/')
  await page.getByRole('button', { name: 'Projects' }).click()
  const row = page.getByRole('listitem').filter({ hasText: 'Newer beta' })
  const nameButton = row.getByRole('button', { name: /^Newer beta/ })
  await expect(nameButton).toBeVisible()
  const targetChip = row.getByTitle('Target: host')
  const [nameBox, targetBox] = await Promise.all([
    nameButton.boundingBox(),
    targetChip.boundingBox(),
  ])
  // Without project/activity metadata the target chip stays inline with the name.
  expect(targetBox.y).toBeLessThan(nameBox.y + nameBox.height)
  expect(targetBox.y + targetBox.height).toBeGreaterThan(nameBox.y)
})

test('desktop action buttons are hover-revealed uniformly for pinned and unpinned rows', async ({ page }) => {
  await page.setViewportSize({ width: 1280, height: 720 })
  await mockSessionAPI(page)
  await page.goto('/')
  await page.getByRole('button', { name: 'Pin Newer beta' }).click()
  await expect(page.getByRole('list', { name: 'Pinned' })).toBeVisible()
  // Move focus/hover away from the freshly pinned row.
  await page.getByLabel('filter sessions').click()
  const pinnedRow = page.getByRole('listitem').filter({ hasText: 'Newer beta' })
  const unpinnedRow = page.getByRole('listitem').filter({ hasText: 'Older alpha' })
  const actionsIn = (row) => row.locator('div').filter({ has: page.getByRole('button', { name: /Pin|Unpin/ }) }).last()
  for (const row of [pinnedRow, unpinnedRow]) {
    await expect.poll(async () => actionsIn(row).evaluate(el => getComputedStyle(el).opacity)).toBe('0')
  }
  await unpinnedRow.hover()
  await expect.poll(async () => actionsIn(unpinnedRow).evaluate(el => getComputedStyle(el).opacity)).toBe('1')
})

test('new session dialog keeps Tab focus inside the overlay', async ({ page }) => {
  await mockSessionAPI(page)
  await page.route('**/api/projects', route => route.fulfill({ json: { projects: ['alpha', 'beta'], targets: {} } }))
  await page.goto('/')
  await expect(page.getByRole('listitem')).toHaveCount(2)
  await page.keyboard.press('Control+Shift+C')
  const dialog = page.getByRole('dialog')
  // The prompt comes first: it is the only thing most sessions need.
  await expect(dialog.locator('#session-prompt')).toBeFocused()
  await dialog.locator('#session-prompt').fill('Fix the login redirect')
  // Project discovery is asynchronous; while loading this select is disabled
  // and correctly omitted from the tab order asserted below.
  await expect(dialog.locator('#session-project')).toBeEnabled()

  // WebKit's native tab order skips buttons and radios, so the dialog must own
  // every Tab press rather than only wrapping at the ends. Chromium would tab
  // correctly either way, so also assert no Tab falls through to the browser.
  await page.evaluate(() => {
    window.__unhandledTabs = 0
    window.addEventListener('keydown', e => {
      if (e.key === 'Tab' && !e.defaultPrevented) window.__unhandledTabs++
    })
  })
  const forward = []
  for (let i = 0; i < 9; i++) {
    await page.keyboard.press('Tab')
    forward.push(await page.evaluate(() => {
      const a = document.activeElement
      return a.closest('[role="dialog"]') ? (a.id || a.value || a.textContent.trim()) : `OUTSIDE:${a.tagName}`
    }))
  }
  expect(forward).toEqual(['session-attach', 'session-project', 'session-model', 'session-advanced', 'cancel', 'start in background', 'start', '×', 'session-prompt'])

  await page.keyboard.press('Shift+Tab')
  await expect(dialog.getByRole('button', { name: 'Close' })).toBeFocused()
  expect(await page.evaluate(() => window.__unhandledTabs)).toBe(0)
})

const agentSettings = {
  artifact_trigger_key: 'Ctrl+Space', default_session_target: 'host', usage_enabled: false,
  default_agent: 'pi',
  agents: [
    { name: 'pi', label: 'Pi', command: 'devx pi -c', yolo: false },
    { name: 'agy', label: 'Antigravity', command: 'devx agy -c', yolo: true },
    { name: 'codex', label: 'Codex', command: 'codex resume --last || codex', yolo: true },
  ],
}

async function openNewSession(page, projects = ['agent-library', 'devx', 'nibit', 'toneclone', 'tc-cache']) {
  await mockSessionAPI(page)
  await page.route('**/api/settings', route => route.fulfill({ json: agentSettings }))
  await page.route('**/api/projects', route => route.fulfill({ json: { projects, targets: {}, agents: {} } }))
  await page.goto('/')
  await expect(page.getByRole('listitem')).toHaveCount(2)
  await page.keyboard.press('Control+Shift+C')
  const dialog = page.getByRole('dialog')
  await expect(dialog.locator('#session-prompt')).toBeFocused()
  await expect(dialog.locator('#session-project')).toBeEnabled()
  await expect(dialog.locator('#session-agent')).toBeVisible()
  return dialog
}
const openAdvanced = dialog => dialog.locator('#session-advanced').click()

test('new session agent row: tab order, advanced settings and Alt+digit hotkeys', async ({ page }) => {
  const dialog = await openNewSession(page)
  // Session type, branch and permission prompts wait behind "advanced".
  await expect(dialog.locator('#session-name')).toHaveCount(0)
  await dialog.locator('#session-advanced').click()
  await dialog.locator('#session-prompt').focus()
  // Without a prompt, "start in background" is disabled and skipped.
  const order = []
  for (let i = 0; i < 11; i++) {
    await page.keyboard.press('Tab')
    // The project list opens on focus; Tab must still move on.
    order.push(await page.evaluate(() => { const a = document.activeElement; return a.id || a.value || a.textContent.trim() }))
  }
  // Pi has no prompt-free mode, so the toggle is disabled and skipped.
  expect(order).toEqual(['session-attach', 'session-project', 'session-agent', 'session-model', 'session-advanced', 'host', 'session-name', 'cancel', 'start', '×', 'session-prompt'])

  // Alt+2 picks the second agent from anywhere in the dialog (focus is on the prompt).
  await page.keyboard.press('Alt+2')
  await expect(dialog.locator('#session-agent')).toHaveValue('agy')
  await expect(dialog.locator('#session-agent-yolo')).toBeEnabled()
  await page.keyboard.press('Alt+3')
  await expect(dialog.locator('#session-agent')).toHaveValue('codex')
  await page.keyboard.press('Alt+9') // no 9th agent: unchanged
  await expect(dialog.locator('#session-agent')).toHaveValue('codex')

  // With a prompt-free agent selected, the toggle joins the tab order.
  await dialog.locator('#session-name').focus()
  await page.keyboard.press('Tab')
  await expect(dialog.locator('#session-agent-yolo')).toBeFocused()
  await page.keyboard.press('Space')
  await expect(dialog.locator('#session-agent-yolo')).toBeChecked()
  // Closed again, the row still says that prompts are off.
  await dialog.locator('#session-advanced').click()
  await expect(dialog.locator('#session-advanced')).toContainText('no permission prompts')
})

test('new session project picker filters as you type', async ({ page }) => {
  let posted
  const dialog = await openNewSession(page)
  // Registered after mockSessionAPI so it takes priority (last route wins).
  await page.route('**/api/sessions', async route => {
    if (route.request().method() === 'POST') {
      posted = route.request().postDataJSON()
      return route.fulfill({ status: 400, json: { error: 'stop here' } })
    }
    return route.fallback()
  })
  const input = dialog.locator('#session-project')
  await openAdvanced(dialog)
  await dialog.locator('#session-name').fill('feature/x')
  await input.focus()
  const list = dialog.getByRole('listbox', { name: 'projects' })
  // Everything is listed until you type.
  await expect(list.getByRole('option')).toHaveText(['default / current directory', 'agent-library', 'devx', 'nibit', 'toneclone', 'tc-cache'])

  // No clear button until there is typed text.
  const clear = dialog.getByRole('button', { name: 'clear project filter' })
  await expect(clear).toHaveCount(0)
  await input.pressSequentially('tc')
  await expect(list.getByRole('option')).toHaveText(['default / current directory', 'tc-cache', 'toneclone'])
  // The clear button empties the filter, keeps focus and the full list.
  await clear.click()
  await expect(input).toHaveValue('')
  await expect(input).toBeFocused()
  await expect(clear).toHaveCount(0)
  await expect(list.getByRole('option')).toHaveCount(6)
  await input.pressSequentially('tc')
  // Best match is highlighted; Enter chooses it and closes the list without submitting.
  await page.keyboard.press('Enter')
  await expect(list).toBeHidden()
  await expect(input).toHaveValue('tc-cache')
  expect(posted).toBeUndefined()

  // Arrow keys move through the filtered list; Escape closes it but not the dialog.
  await input.fill('')
  await input.pressSequentially('on')
  // "on": toneclone (substring) ranks before scattered matches; it is highlighted first.
  await expect(list.getByRole('option', { selected: true })).toHaveText('toneclone')
  await page.keyboard.press('ArrowUp')
  await expect(list.getByRole('option', { selected: true })).toHaveText('default / current directory')
  await page.keyboard.press('ArrowDown')
  await expect(list.getByRole('option', { selected: true })).toHaveText('toneclone')
  await page.keyboard.press('Escape')
  await expect(list).toBeHidden()
  await expect(dialog).toBeVisible()
  await expect(input).toHaveValue('tc-cache')

  // Reopening starts with an empty filter; the chosen project is the placeholder.
  await input.click()
  await expect(input).toHaveValue('')
  await expect(input).toHaveAttribute('placeholder', 'tc-cache')
  await expect(list.getByRole('option')).toHaveCount(6)
  await expect(list.getByRole('option', { selected: true })).toHaveText('tc-cache')

  // Mouse selection works, and Enter with the list closed submits the chosen project.
  await list.getByRole('option', { name: 'nibit' }).click()
  await expect(input).toHaveValue('nibit')
  await page.keyboard.press('Enter')
  await expect.poll(() => posted?.project).toBe('nibit')
})

// ---- Prompt-first start ------------------------------------------------------

// Mocks the start endpoints. `create` is what create-status answers once
// polled; `firstPrompt` is the start-status state.
// firstPrompt may be a list: one state per start-status call, the last repeating.
// create may be 'ok', 'fail', 'fail-once' (the first start fails, a retry works)
// or 'refused' (the status call is refused although the session was created).
async function mockStartAPI(page, { create = 'ok', firstPrompt = 'sent', message = '', createAfterPolls = 1, listedEarly = false, startingWhileCreating = false, files } = {}) {
  const posted = []
  const started = { ...fixtures[0], name: 'fix-login-redirect', display_name: 'Fix the login redirect', activity_at: '2026-08-18T13:00:00Z' }
  let created = false
  let polls = 0
  let startStatusCalls = 0
  await page.route('**/api/sessions/start', async route => {
    const body = route.request().postDataJSON()
    posted.push(body)
    if (!body.prompt?.trim()) return route.fulfill({ status: 400, json: { error: 'a prompt is required' } })
    // The session record can exist before the create job reports back.
    if (listedEarly || create === 'refused') created = true
    // A second start of the same prompt gets the next free name, as on the server.
    const name = body.name || (create === 'fail-once' && posted.length > 1 ? 'fix-login-redirect-2' : 'fix-login-redirect')
    await route.fulfill({ status: 202, json: { name, display_name: 'Fix the login redirect', status: 'creating' } })
  })
  await page.route('**/api/sessions/create-status*', route => {
    const name = new URL(route.request().url()).searchParams.get('name')
    if (create === 'refused') return route.fulfill({ status: 403, json: { error: 'same-origin request required' } })
    if (create === 'fail' || (create === 'fail-once' && name === 'fix-login-redirect')) return route.fulfill({ status: 500, json: { error: "project 'alpha' not found" } })
    if (++polls < createAfterPolls) return route.fulfill({ status: 202, json: { name, status: 'creating', messages: [] } })
    created = true
    started.name = name
    return route.fulfill({ json: started })
  })
  // Once created, the session is in the list like any other.
  await page.route('**/api/sessions', route => {
    if (route.request().method() !== 'GET' || !created) return route.fallback()
    const sessions = [...fixtures, started]
    return route.fulfill({ json: { sessions, stale_summary: { total: sessions.length, clean: 0, needs_review: 0, broken: 0 } } })
  })
  await page.route('**/api/sessions/start-status*', route => {
    // The server says "starting" for as long as the worktree is being made.
    if (startingWhileCreating && !created) return route.fulfill({ json: { name: 'fix-login-redirect', state: 'starting', message: '' } })
    const states = [].concat(firstPrompt)
    const state = states[Math.min(startStatusCalls++, states.length - 1)]
    // 'gone': the server has no record of the start (it restarted).
    if (state === 'gone') return route.fulfill({ status: 404, json: { error: 'no start in progress' } })
    return route.fulfill({ json: { name: 'fix-login-redirect', state, message: state === 'starting' ? '' : message, files } })
  })
  // Enough of the terminal API to open a session in these tests.
  await page.route('**/api/windows*', route => route.fulfill({ json: { windows: [] } }))
  await page.route('**/api/active-pane*', route => route.fulfill({ json: { pane: null } }))
  await page.route('**/api/terminal/activity-receipt', route => route.fulfill({ json: { receipt: 'test-receipt' } }))
  await page.route('**/api/sessions/activity', route => route.fulfill({ status: 204 }))
  await page.route('**/api/sessions/seen*', route => route.fulfill({ json: { still_flagged: false } }))
  await page.route('**/api/refresh*', route => route.fulfill({ status: 200, json: {} }))
  await page.route('**/api/terminal/prewarm', route => route.fulfill({ json: { ready: false } }))
  await page.route('**/api/pi-chat*', route => route.fulfill({ json: { available: false } }))
  await page.route(/^https?:\/\/[^/]+\/terminal\//, route => route.fulfill({ contentType: 'text/html', body: '<html><body></body></html>' }))
  return { posted, startStatusCalls: () => startStatusCalls }
}

test('a prompt starts a session: the dialog closes at once and the list shows it starting', async ({ page }) => {
  const dialog = await openNewSession(page)
  const api = await mockStartAPI(page)
  await dialog.locator('#session-prompt').fill('Fix the login redirect')
  await openAdvanced(dialog)
  await expect(dialog.locator('#session-name')).toHaveAttribute('placeholder', 'auto from prompt')
  await page.keyboard.press('Alt+2')
  // Start in background: the session starts and you stay where you are.
  await dialog.getByRole('button', { name: 'start in background' }).click()
  await expect(dialog).toBeHidden()
  const starting = page.getByRole('list', { name: 'Starting' })
  await expect(starting).toContainText('Fix the login redirect')
  await expect(starting).toContainText('fix-login-redirect')
  expect(api.posted).toEqual([{ prompt: 'Fix the login redirect', target: 'host', agent: 'agy' }])
  // Once created the row leaves Starting and joins the list; nothing was opened.
  await expect(starting).toHaveCount(0)
  await expect(page.getByRole('list', { name: 'Recent' })).toContainText('Fix the login redirect')
  await expect(page.getByText('select a session')).toBeVisible()
})

const PNG = 'iVBORw0KGgoAAAANSUhEUgAAAAEAAAABCAQAAAC1HAwCAAAAC0lEQVR42mP8/x8AAwMCAO+jRZkAAAAASUVORK5CYII='
// Pastes or drops files on the prompt, as a browser would.
const giveFiles = (prompt, kind, files) => prompt.evaluate((el, { kind, files }) => {
  const data = new DataTransfer()
  for (const f of files) data.items.add(new File([f.base64 ? Uint8Array.from(atob(f.base64), c => c.charCodeAt(0)) : f.text], f.name, { type: f.type }))
  const event = kind === 'paste' ? new ClipboardEvent('paste', { clipboardData: data, bubbles: true, cancelable: true }) : new DragEvent('drop', { dataTransfer: data, bubbles: true, cancelable: true })
  el.dispatchEvent(event)
}, { kind, files })
const shot = { name: 'shot.png', type: 'image/png', base64: PNG }

test('pasted, dropped and chosen files are sent with the first prompt', async ({ page }) => {
  const dialog = await openNewSession(page)
  const api = await mockStartAPI(page)
  const prompt = dialog.locator('#session-prompt')
  await prompt.fill('Fix this layout')
  await giveFiles(prompt, 'paste', [shot])
  await giveFiles(prompt, 'drop', [{ name: 'notes.md', type: 'text/markdown', text: 'see here' }])
  await dialog.locator('#session-files').setInputFiles({ name: 'extra.txt', mimeType: 'text/plain', buffer: Buffer.from('unwanted') })
  const files = dialog.getByRole('list', { name: 'Attached files' })
  await expect(files.getByRole('listitem')).toHaveCount(3)
  await expect(files.locator('img')).toHaveCount(1)
  await files.getByRole('button', { name: 'Remove extra.txt' }).click()
  await expect(prompt).toHaveValue('Fix this layout')
  await dialog.getByRole('button', { name: 'start in background' }).click()
  await expect(dialog).toBeHidden()
  expect(api.posted[0]).toMatchObject({
    prompt: 'Fix this layout',
    images: [{ type: 'image', mimeType: 'image/png', data: PNG }],
    attachments: [{ name: 'notes.md', mimeType: 'text/markdown', text: 'see here' }],
  })
})

test('the plus button offers photos, the camera and files', async ({ page }) => {
  const dialog = await openNewSession(page)
  const plus = dialog.getByRole('button', { name: 'Add photos or files' })
  const options = dialog.getByRole('group', { name: 'Add to prompt' })
  await expect(options).toHaveCount(0)
  await plus.click()
  await expect(plus).toHaveAttribute('aria-expanded', 'true')
  await expect(options.getByRole('button')).toHaveText(['Photo library', 'Take photo', 'Choose file'])
  // Escape closes the options, not the box and the prompt in it.
  await page.keyboard.press('Escape')
  await expect(options).toHaveCount(0)
  await expect(dialog).toBeVisible()
  await expect(plus).toBeFocused()
  const items = dialog.getByRole('list', { name: 'Attached files' }).getByRole('listitem')
  const png = { name: 'shot.png', mimeType: 'image/png', buffer: Buffer.from(PNG, 'base64') }
  const picks = [['Photo library', png], ['Take photo', png], ['Choose file', { name: 'notes.md', mimeType: 'text/markdown', buffer: Buffer.from('see here') }]]
  for (const [i, [label, file]] of picks.entries()) {
    await plus.click()
    const chooser = page.waitForEvent('filechooser')
    await options.getByRole('button', { name: label }).click()
    await (await chooser).setFiles(file)
    await expect(items).toHaveCount(i + 1)
    await expect(options).toHaveCount(0)
  }
})

test('files need a prompt, and a file that cannot be sent says so', async ({ page }) => {
  const dialog = await openNewSession(page)
  const api = await mockStartAPI(page)
  const prompt = dialog.locator('#session-prompt')
  await giveFiles(prompt, 'paste', [{ name: 'a.zip', type: 'application/zip', text: 'zip' }])
  await expect(dialog.getByRole('alert')).toContainText('PNG, JPEG, GIF, WebP')
  await giveFiles(prompt, 'paste', [shot])
  await expect(dialog.getByRole('list', { name: 'Attached files' }).getByRole('listitem')).toHaveCount(1)
  // A branch name alone makes an empty session, which would drop the file.
  await openAdvanced(dialog)
  await dialog.locator('#session-name').fill('jf/branch')
  await dialog.locator('button[type=submit]').click()
  await expect(dialog.getByRole('alert')).toContainText('prompt')
  expect(api.posted).toEqual([])
})

test('a failed start keeps its files for the retry', async ({ page }) => {
  const dialog = await openNewSession(page)
  const api = await mockStartAPI(page, { create: 'fail' })
  const prompt = dialog.locator('#session-prompt')
  await prompt.fill('Fix the login redirect')
  await giveFiles(prompt, 'paste', [shot])
  await expect(dialog.getByRole('list', { name: 'Attached files' })).toBeVisible()
  await dialog.getByRole('button', { name: 'start in background' }).click()
  await page.getByRole('button', { name: 'edit and retry' }).click()
  await expect(page.getByRole('dialog').getByRole('list', { name: 'Attached files' }).getByRole('listitem')).toHaveCount(1)
  await page.getByRole('dialog').getByRole('button', { name: 'start in background' }).click()
  await expect.poll(() => api.posted.length).toBe(2)
  expect(api.posted[1].images).toHaveLength(1)
  // After a reload the prompt is still there; the files are not, and it says so.
  await expect(page.getByRole('button', { name: 'edit and retry' })).toBeVisible()
  await page.reload()
  await page.getByRole('button', { name: 'edit and retry' }).click()
  await expect(page.getByRole('dialog').getByRole('alert')).toContainText('Add them again')
})

test('a prompt handed back names the files that came with it', async ({ page }) => {
  const dialog = await openNewSession(page)
  await mockStartAPI(page, { firstPrompt: 'manual', message: 'Not this agent.', files: ['/up/1.png'] })
  const prompt = dialog.locator('#session-prompt')
  await prompt.fill('Fix the login redirect')
  await giveFiles(prompt, 'paste', [shot])
  await expect(dialog.getByRole('list', { name: 'Attached files' })).toBeVisible()
  await dialog.getByRole('button', { name: 'start', exact: true }).click()
  const composer = page.getByLabel('terminal input composer').and(page.locator(':visible'))
  await expect(composer).toHaveValue('Fix the login redirect\n\nAttached files:\n/up/1.png', { timeout: 15_000 })
})

test('files added at the same moment are all kept', async ({ page }) => {
  const dialog = await openNewSession(page)
  // Both pastes start before either file has been read.
  await dialog.locator('#session-prompt').evaluate((el, png) => {
    for (const name of ['one.png', 'two.png']) {
      const data = new DataTransfer()
      data.items.add(new File([Uint8Array.from(atob(png), c => c.charCodeAt(0))], name, { type: 'image/png' }))
      el.dispatchEvent(new ClipboardEvent('paste', { clipboardData: data, bubbles: true, cancelable: true }))
    }
  }, PNG)
  await expect(dialog.getByRole('list', { name: 'Attached files' }).getByRole('listitem')).toHaveCount(2)
})

// The start box over an open session, in a stand-in for the desktop app.
// uploads() counts images that reached the session behind the box.
async function openDesktopStartBox(page) {
  await openNewSession(page)
  const api = await mockStartAPI(page)
  await page.keyboard.press('Escape')
  await page.getByRole('button', { name: /^Newer beta/ }).click()
  await expect(page.locator('iframe').first()).toBeAttached()
  await page.evaluate(png => {
    window.__uploads = 0
    window.__clipboard = png
    window.__DEVX_DESKTOP = {}
    window.go = { main: { Host: {
      ClipboardImage: () => new Promise(resolve => setTimeout(() => resolve(window.__clipboard), 300)),
      UploadImage: async () => { window.__uploads++; return '{"path":"/up/x.png"}' },
    } } }
  }, PNG)
  const drop = () => page.evaluate(data => window.dispatchEvent(new CustomEvent('devx:desktop:filedrop', { detail: [{ name: 'drop.png', type: 'image/png', data }] })), PNG)
  const uploads = () => page.evaluate(() => window.__uploads)
  // Proof that the count works: with no box open, a drop reaches the session.
  await drop()
  await expect.poll(uploads).toBe(1)
  await page.getByRole('button', { name: 'New session', exact: true }).click()
  const dialog = page.getByRole('dialog', { name: 'New session' })
  await expect(dialog.locator('#session-prompt')).toBeFocused()
  return { dialog, drop, uploads, api, items: dialog.getByRole('list', { name: 'Attached files' }).getByRole('listitem') }
}

test('desktop drops and pastes go to the start box, never the session behind it', async ({ page }) => {
  const { dialog, drop, uploads, items } = await openDesktopStartBox(page)
  await drop()
  await expect(items).toHaveCount(1)
  await giveFiles(dialog.locator('#session-prompt'), 'paste', [])
  await expect(items).toHaveCount(2)
  // The Paste Image menu item (Cmd+Shift+V).
  await page.evaluate(() => window.dispatchEvent(new CustomEvent('devx:pasteImage')))
  await expect(items).toHaveCount(3)
  expect(await uploads()).toBe(1)
})

test('a paste with no text field focused still goes to the start box', async ({ page }) => {
  const { dialog, uploads, items } = await openDesktopStartBox(page)
  await dialog.locator('#session-attach').focus()
  // With no cursor anywhere, browsers fire paste at the body.
  await giveFiles(page.locator('body'), 'paste', [shot])
  await expect(items).toHaveCount(1)
  expect(await uploads()).toBe(1)
})

test('an image pasted while the terminal still has focus goes to the open start box', async ({ page }) => {
  const { uploads, items } = await openDesktopStartBox(page)
  // What the terminal frame posts when it, not the box, gets the paste.
  await page.locator('iframe').first().evaluate(frame => {
    const send = frame.contentWindow.eval('(m) => parent.postMessage(m, "*")')
    send({ type: 'devx:terminal-clipboard-image' })
  })
  await expect(items).toHaveCount(1)
  expect(await uploads()).toBe(1)
})

test('a stray paste or drop cannot block a managed start that is ready to confirm', async ({ page }) => {
  await openNewSession(page)
  await page.keyboard.press('Escape')
  await page.evaluate(async () => (await import('/tests/fixtures/managedStartBox.js')).openManagedStartBox())
  const dialog = page.getByRole('dialog', { name: 'New session' })
  const prompt = dialog.locator('#session-prompt')
  await prompt.fill('Fix this layout')
  // Files do not go to a managed worker, and the box says so.
  await expect(dialog.locator('#session-attach')).toHaveCount(0)
  await giveFiles(prompt, 'paste', [shot])
  await expect(dialog.getByRole('alert')).toContainText('managed worker')
  await dialog.locator('button[type=submit]').click()
  const confirm = dialog.getByRole('button', { name: 'confirm start' })
  await expect(confirm).toBeVisible()
  await giveFiles(page.locator('body'), 'paste', [shot])
  await page.evaluate(() => window.dispatchEvent(new CustomEvent('devx:desktop:filedrop-rejected', { detail: ['b.zip'] })))
  await expect(confirm).toBeVisible()
  await confirm.click()
  await expect.poll(() => page.evaluate(() => window.__managedStarted)).toBe('Fix this layout')
})

test('a start waits for a desktop paste, and sends the image as what it is', async ({ page }) => {
  const { dialog, items, api } = await openDesktopStartBox(page)
  await page.evaluate(() => { window.__clipboard = btoa('GIF89a----') })
  await dialog.locator('#session-prompt').fill('Fix this layout')
  await giveFiles(dialog.locator('#session-prompt'), 'paste', [])
  await expect(dialog.getByRole('button', { name: 'start', exact: true })).toBeDisabled()
  await page.keyboard.press('Enter') // too early: must not start without the image
  await expect(items).toHaveCount(1)
  await expect(items.locator('img')).toHaveAttribute('src', /^data:image\/gif;/)
  expect(api.posted).toEqual([])
  await page.keyboard.press('Enter')
  await expect.poll(() => api.posted.length).toBe(1)
  expect(api.posted[0].images).toEqual([{ type: 'image', mimeType: 'image/gif', data: Buffer.from('GIF89a----').toString('base64') }])
})

test('a rejected drop still says so after the accepted files are read', async ({ page }) => {
  const { dialog, items } = await openDesktopStartBox(page)
  await page.evaluate(data => {
    window.dispatchEvent(new CustomEvent('devx:desktop:filedrop', { detail: [{ name: 'a.png', type: 'image/png', data }, { name: 'c.bin', type: 'application/x-c', data }] }))
    window.dispatchEvent(new CustomEvent('devx:desktop:filedrop-rejected', { detail: ['b.zip'] }))
  }, PNG)
  await expect(items).toHaveCount(1)
  await expect(dialog.getByRole('alert')).toContainText("Couldn't add")
  await expect(dialog.getByRole('alert')).toContainText('PNG, JPEG')
})

test('Enter in the prompt starts; Shift+Enter adds a line; an empty box explains itself', async ({ page }) => {
  const dialog = await openNewSession(page)
  const api = await mockStartAPI(page)
  await page.keyboard.press('Enter')
  await expect(dialog).toContainText('Enter a prompt to start')
  expect(api.posted).toEqual([])
  const prompt = dialog.locator('#session-prompt')
  await prompt.pressSequentially('Line one')
  await page.keyboard.press('Shift+Enter')
  await prompt.pressSequentially('line two')
  await expect(prompt).toHaveValue('Line one\nline two')
  await openAdvanced(dialog)
  await dialog.locator('#session-name').fill('jf/custom-branch')
  await prompt.focus()
  await page.keyboard.press('Enter')
  await expect(dialog).toBeHidden()
  expect(api.posted[0]).toMatchObject({ prompt: 'Line one\nline two', name: 'jf/custom-branch' })
})

test('a start that fails keeps the prompt so it can be retried', async ({ page }) => {
  const dialog = await openNewSession(page)
  await mockStartAPI(page, { create: 'fail' })
  await dialog.locator('#session-prompt').fill('Fix the login redirect')
  await dialog.getByRole('button', { name: 'start in background' }).click()
  const starting = page.getByRole('list', { name: 'Starting' })
  await expect(starting.getByRole('alert')).toHaveText("project 'alpha' not found")
  await starting.getByRole('button', { name: 'edit and retry' }).click()
  await expect(page.getByRole('dialog').locator('#session-prompt')).toHaveValue('Fix the login redirect')
  // The failed start stays listed until a retry replaces it.
  await expect(starting.getByRole('alert')).toHaveText("project 'alpha' not found")
  await page.getByRole('dialog').getByRole('button', { name: 'start in background' }).click()
  await expect(starting.getByRole('listitem')).toHaveCount(1)
})

test('a retry that works replaces the failed start instead of sitting next to it', async ({ page }) => {
  const dialog = await openNewSession(page)
  // The retry gets a different name, so only "it replaced the failed one"
  // leaves a single entry.
  await mockStartAPI(page, { create: 'fail-once' })
  await dialog.locator('#session-prompt').fill('Fix the login redirect')
  await dialog.getByRole('button', { name: 'start in background' }).click()
  const starting = page.getByRole('list', { name: 'Starting' })
  await expect(starting.getByRole('alert')).toHaveText("project 'alpha' not found")
  await starting.getByRole('button', { name: 'edit and retry' }).click()
  await page.getByRole('dialog').getByRole('button', { name: 'start in background' }).click()
  await expect(page.getByRole('list', { name: 'Recent' })).toContainText('Fix the login redirect', { timeout: 15_000 })
  await expect(page.getByRole('alert').filter({ hasText: "project 'alpha' not found" })).toHaveCount(0)
  await expect(starting).toHaveCount(0)
})

test('a start DevX lost track of is not called failed when the session is there', async ({ page }) => {
  const dialog = await openNewSession(page)
  // The session was created, but the page is refused when it asks how it went.
  await mockStartAPI(page, { create: 'refused' })
  await dialog.locator('#session-prompt').fill('Fix the login redirect')
  await dialog.getByRole('button', { name: 'start in background' }).click()
  await expect(page.getByRole('list', { name: 'Recent' })).toContainText('Fix the login redirect', { timeout: 15_000 })
  // No "edit and retry" for a session that exists: that would make a second one.
  await expect(page.getByRole('button', { name: 'edit and retry' })).toHaveCount(0)
  await expect(page.getByRole('list', { name: 'Starting' })).toHaveCount(0)
})

test('a prompt DevX could not send waits in that session’s composer', async ({ page }) => {
  const dialog = await openNewSession(page)
  await mockStartAPI(page, { firstPrompt: 'manual', message: 'DevX cannot send a first prompt to this agent yet.' })
  await dialog.locator('#session-prompt').fill('Fix the login redirect')
  await dialog.getByRole('button', { name: 'start in background' }).click()
  const notice = 'Fix the login redirect: DevX cannot send a first prompt to this agent yet.'
  await expect(page.locator('div:not(.sr-only)').filter({ hasText: notice }).last()).toBeVisible()
  // It is read out too.
  await expect(page.locator('[aria-live="polite"]').filter({ hasText: notice })).toHaveCount(1)
  // The prompt waits for that session and survives a reload. Opening the
  // session shows it: on desktop the composer opens by itself, since the
  // notice said the prompt is there.
  await page.reload()
  await page.getByRole('button', { name: /^Fix the login redirect/ }).click()
  const composer = page.getByLabel('terminal input composer').and(page.locator(':visible'))
  await expect(composer).toHaveValue('Fix the login redirect')
  // It was handed over once: closing and reopening the composer keeps it as
  // an ordinary draft, and typing does not lose it.
  await page.keyboard.press('Escape')
  await page.keyboard.press('Control+k')
  await expect(composer).toHaveValue('Fix the login redirect')
})

test('on desktop, a prompt that comes back while the session is open appears in the visible composer', async ({ page }) => {
  await page.setViewportSize({ width: 1280, height: 800 })
  const dialog = await openNewSession(page)
  // DevX is still trying when the session opens; it gives up a little later.
  await mockStartAPI(page, { firstPrompt: ['starting', 'starting', 'manual'], message: 'DevX cannot send a first prompt to this agent yet.' })
  await dialog.locator('#session-prompt').fill('Fix the login redirect')
  await dialog.getByRole('button', { name: 'start', exact: true }).click()
  await expect(page.getByRole('listitem').filter({ hasText: 'Fix the login redirect' })).toHaveAttribute('aria-current', 'true', { timeout: 15_000 })
  // The owner has the composer open already, empty.
  await page.keyboard.press('Control+k')
  const composer = page.getByLabel('terminal input composer').and(page.locator(':visible'))
  await expect(composer).toHaveValue('')
  await expect(composer).toHaveValue('Fix the login redirect', { timeout: 15_000 })
  // One more key must not wipe it (a hidden composer had taken it before).
  await composer.press('End')
  await composer.pressSequentially('!')
  await expect(composer).toHaveValue('Fix the login redirect!')
})

test('a prompt DevX could not confirm comes back with a warning that it may have been sent', async ({ page }) => {
  await page.setViewportSize({ width: 1280, height: 800 })
  const dialog = await openNewSession(page)
  // The server restarted while the agent was coming up, so nobody knows
  // whether the prompt reached it. (Running out of time to ask is the same
  // case in the code.)
  await mockStartAPI(page, { firstPrompt: ['starting', 'gone'] })
  await dialog.locator('#session-prompt').fill('Fix the login redirect')
  await dialog.getByRole('button', { name: 'start', exact: true }).click()
  await expect(page.getByRole('listitem').filter({ hasText: 'Fix the login redirect' })).toHaveAttribute('aria-current', 'true', { timeout: 15_000 })
  const composer = page.getByLabel('terminal input composer').and(page.locator(':visible'))
  await expect(composer).toHaveValue('Fix the login redirect', { timeout: 15_000 })
  await expect(page.getByText('this may already have been sent')).toBeVisible()
})

test('a reload in the middle of a start still hands the prompt back', async ({ page }) => {
  await page.setViewportSize({ width: 1280, height: 800 })
  const dialog = await openNewSession(page)
  const api = await mockStartAPI(page, { firstPrompt: ['starting', 'starting', 'starting', 'manual'], message: 'DevX cannot send a first prompt to this agent yet.' })
  await dialog.locator('#session-prompt').fill('Fix the login redirect')
  await dialog.getByRole('button', { name: 'start in background' }).click()
  await expect(page.getByRole('list', { name: 'Recent' })).toContainText('Fix the login redirect', { timeout: 15_000 })
  await expect.poll(() => api.startStatusCalls()).toBeGreaterThan(0)
  // The page that was following the start is gone.
  await page.reload()
  await page.getByRole('button', { name: /^Fix the login redirect/ }).click()
  await expect(page.getByLabel('terminal input composer').and(page.locator(':visible'))).toHaveValue('Fix the login redirect', { timeout: 15_000 })
})

test('on a phone, a prompt DevX could not send shows up in the composer that is already open', async ({ page }) => {
  await page.setViewportSize({ width: 390, height: 844 })
  const dialog = await openNewSession(page)
  await mockStartAPI(page, { firstPrompt: ['starting', 'starting', 'manual'], message: 'DevX cannot send a first prompt to this agent yet.' })
  await dialog.locator('#session-prompt').fill('Fix the login redirect')
  // "start" opens the new session, so its composer is on screen and empty
  // before DevX learns the prompt was not delivered.
  await dialog.getByRole('button', { name: 'start', exact: true }).click()
  const composer = page.getByLabel('terminal input composer')
  await expect(composer).toBeVisible()
  await expect(composer).toHaveValue('')
  await expect(composer).toHaveValue('Fix the login redirect', { timeout: 15_000 })
  // It is still there after the composer's own debounced save.
  await page.waitForTimeout(600)
  await expect(composer).toHaveValue('Fix the login redirect')
})

test('a session that finishes starting does not pull you out of the one you opened meanwhile', async ({ page }) => {
  await page.setViewportSize({ width: 1280, height: 800 })
  const dialog = await openNewSession(page)
  await mockStartAPI(page, { createAfterPolls: 3 })
  await dialog.locator('#session-prompt').fill('Fix the login redirect')
  await dialog.getByRole('button', { name: 'start', exact: true }).click()
  await expect(page.getByRole('list', { name: 'Starting' })).toContainText('Fix the login redirect')
  // While the worktree is being made, open another session.
  await page.getByRole('button', { name: /^Older alpha/ }).click()
  await expect(page.getByRole('list', { name: 'Recent' })).toContainText('Fix the login redirect', { timeout: 15_000 })
  // Still in Older alpha; the new session is offered, not forced.
  await expect(page.getByRole('listitem').filter({ hasText: 'Older alpha' })).toHaveAttribute('aria-current', 'true')
  const ready = page.getByRole('status').filter({ hasText: 'Fix the login redirect is ready' })
  await ready.getByRole('button', { name: 'Open' }).click()
  await expect(page.getByRole('listitem').filter({ hasText: 'Fix the login redirect' })).toHaveAttribute('aria-current', 'true')
})

test('after a reload, a slow create is waited out before the prompt is handed back', async ({ page }) => {
  await page.setViewportSize({ width: 1280, height: 800 })
  await page.clock.install()
  const dialog = await openNewSession(page)
  // A container start: the worktree takes minutes, then the prompt is sent.
  const api = await mockStartAPI(page, { createAfterPolls: 1_000_000, startingWhileCreating: true, firstPrompt: 'sent' })
  await dialog.locator('#session-prompt').fill('Fix the login redirect')
  await dialog.getByRole('button', { name: 'start in background' }).click()
  await expect(page.getByRole('list', { name: 'Starting' })).toContainText('Fix the login redirect')
  await page.reload()
  // Well past the page's own wait for the agent, the create is still going.
  await page.clock.runFor(200_000)
  await expect(page.getByText(/could not confirm|in the composer/)).toHaveCount(0)
  expect(await page.evaluate(() => sessionStorage.getItem('devx_undelivered_prompts_v1'))).toContain('"held":true')
  expect(api.posted.length).toBe(1)
})

test('a session you already opened yourself is not offered as ready', async ({ page }) => {
  await page.setViewportSize({ width: 1280, height: 800 })
  const dialog = await openNewSession(page)
  // The record is listed before the create job reports back.
  await mockStartAPI(page, { createAfterPolls: 3, listedEarly: true })
  await dialog.locator('#session-prompt').fill('Fix the login redirect')
  await dialog.getByRole('button', { name: 'start', exact: true }).click()
  // Go elsewhere, then open the new session from its row before it is ready.
  await page.getByRole('button', { name: /^Older alpha/ }).click()
  await page.getByRole('button', { name: /^Fix the login redirect/ }).click()
  const created = page.waitForResponse(response => response.url().includes('create-status') && response.status() === 200)
  await created
  await expect(page.getByRole('listitem').filter({ hasText: 'Fix the login redirect' })).toHaveAttribute('aria-current', 'true')
  await expect(page.getByRole('status').filter({ hasText: 'is ready' })).toHaveCount(0)
})

test('a starting session is listed once, not as Starting and as a normal row', async ({ page }) => {
  const dialog = await openNewSession(page)
  // The session record exists straight away; the create job reports later.
  await mockStartAPI(page, { listedEarly: true, createAfterPolls: 4 })
  await dialog.locator('#session-prompt').fill('Fix the login redirect')
  await dialog.getByRole('button', { name: 'start in background' }).click()
  await expect(page.getByText('Fix the login redirect').first()).toBeVisible()
  // Force a list reload while the create is still polling.
  await page.evaluate(() => document.dispatchEvent(new Event('visibilitychange')))
  await expect(page.getByRole('list', { name: 'Recent' })).toContainText('Fix the login redirect')
  await expect(page.getByRole('listitem').filter({ hasText: 'Fix the login redirect' })).toHaveCount(1)
})

test('closing the retry dialog keeps the failed start and its prompt', async ({ page }) => {
  const dialog = await openNewSession(page)
  await mockStartAPI(page, { create: 'fail' })
  await dialog.locator('#session-prompt').fill('Fix the login redirect')
  await dialog.getByRole('button', { name: 'start in background' }).click()
  const starting = page.getByRole('list', { name: 'Starting' })
  await starting.getByRole('button', { name: 'edit and retry' }).click()
  await expect(page.getByRole('dialog').locator('#session-prompt')).toHaveValue('Fix the login redirect')
  await page.keyboard.press('Escape')
  await expect(page.getByRole('dialog')).toHaveCount(0)
  // The prompt is still one click away.
  await expect(starting.getByRole('alert')).toHaveText("project 'alpha' not found")
  await starting.getByRole('button', { name: 'edit and retry' }).click()
  await expect(page.getByRole('dialog').locator('#session-prompt')).toHaveValue('Fix the login redirect')
})

test('selecting text in the prompt and letting go outside the box does not close the dialog', async ({ page }) => {
  const dialog = await openNewSession(page)
  await dialog.locator('#session-prompt').fill('Fix the login redirect')
  const box = await dialog.locator('#session-prompt').boundingBox()
  await page.mouse.move(box.x + box.width - 20, box.y + 15)
  await page.mouse.down()
  await page.mouse.move(8, 8, { steps: 4 })
  await page.mouse.up()
  await expect(dialog.locator('#session-prompt')).toHaveValue('Fix the login redirect')
  await expect(dialog).toBeVisible()
  // A plain click on the backdrop still closes it.
  await page.mouse.click(8, 8)
  await expect(dialog).toBeHidden()
})

test('Enter that confirms an input-method candidate does not start the session', async ({ page }) => {
  const dialog = await openNewSession(page)
  const api = await mockStartAPI(page)
  const prompt = dialog.locator('#session-prompt')
  await prompt.fill('ログイン')
  // WebKit reports the confirming Enter with isComposing false and keyCode 229.
  await prompt.evaluate(el => el.dispatchEvent(new KeyboardEvent('keydown', { key: 'Enter', keyCode: 229, bubbles: true, cancelable: true })))
  // Keep typing: had that Enter started the session, the dialog would be
  // gone, or a first post would carry the shorter text.
  await prompt.pressSequentially('画面')
  await expect(prompt).toHaveValue('ログイン画面')
  // Cmd/Ctrl+Enter starts in the background.
  await prompt.press('ControlOrMeta+Enter')
  await expect(dialog).toBeHidden()
  expect(api.posted).toEqual([{ prompt: 'ログイン画面', target: 'host', agent: 'pi' }])
  await expect(page.getByText('select a session')).toBeVisible()
})

test('the new session dialog fits a phone: 44px controls, 16px fields, no sideways scroll', async ({ page }) => {
  await page.setViewportSize({ width: 390, height: 844 })
  const dialog = await openNewSession(page)
  await dialog.locator('#session-prompt').fill('Fix the login redirect')
  await dialog.locator('#session-attach').click()
  const controls = dialog.locator('button, textarea, select, input:not([type=radio]):not([type=checkbox]):not([type=file]), label:has(input[type=radio]), label:has(input[type=checkbox])')
  for (const control of await controls.all()) {
    const box = await control.boundingBox()
    expect(box.height, await control.evaluate(el => el.id || el.textContent.trim())).toBeGreaterThanOrEqual(44)
  }
  // Text under 16px makes iOS zoom the page when a field takes focus.
  await openAdvanced(dialog)
  for (const id of ['#session-prompt', '#session-project', '#session-agent', '#session-name']) {
    expect(await dialog.locator(id).evaluate(el => parseFloat(getComputedStyle(el).fontSize)), id).toBeGreaterThanOrEqual(16)
  }
  expect(await page.evaluate(() => document.documentElement.scrollWidth <= document.documentElement.clientWidth)).toBe(true)
})

test('a branch name with no prompt still creates an empty session', async ({ page }) => {
  let posted
  const dialog = await openNewSession(page)
  await page.route('**/api/sessions', async route => {
    if (route.request().method() === 'POST') {
      posted = route.request().postDataJSON()
      return route.fulfill({ status: 400, json: { error: 'stop here' } })
    }
    return route.fallback()
  })
  await openAdvanced(dialog)
  await dialog.locator('#session-name').fill('feature/x')
  await expect(dialog.getByRole('button', { name: 'create empty session' })).toBeVisible()
  await expect(dialog.getByRole('button', { name: 'start in background' })).toBeDisabled()
  await dialog.getByRole('button', { name: 'create empty session' }).click()
  await expect.poll(() => posted?.name).toBe('feature/x')
  expect(posted.prompt).toBeUndefined()
})

// ---- Inbox layout: Needs you, shelves, Done and questions that stay ----------

const base = { branch: 'main', pinned: false, target_type: 'host', stale: {}, ports: {}, routes: {}, status: { priority: 5, color: 'green', badges: [], tmux_status: 'detached' } }
const inboxFixtures = [
  { ...base, name: 'jf-web-pid', display_name: 'Fix web PID file', project_alias: 'devx', activity_at: '2026-08-18T12:00:00Z', attention_flag: true, attention_kind: 'turn_finished', attention_reason: 'Pi is waiting for your input', attention_at: '2026-08-18T12:10:00Z' },
  { ...base, name: 'jf-gatepost', display_name: 'Gatepost egress policy', project_alias: 'brigade', activity_at: '2026-08-18T11:00:00Z', attention_flag: true, attention_kind: 'question', attention_reason: 'Allow api.stripe.com?', attention_at: '2026-08-18T12:20:00Z' },
  { ...base, name: 'deps-cve', display_name: 'Nightly CVE sweep', project_alias: 'toneclone', activity_at: '2026-08-18T09:00:00Z', agent_created: true, attention_flag: true, attention_kind: 'error', attention_reason: 'Run failed: go test exit 1', attention_at: '2026-08-18T12:00:00Z' },
  { ...base, name: 'jf-idle', display_name: 'Agy chat previews', project_alias: 'devx', activity_at: '2026-08-18T08:00:00Z' },
  { ...base, name: 'a-ramble', display_name: 'Ramble mac client', project_alias: 'toneclone', activity_at: '2026-08-18T07:00:00Z', working_since: '2026-08-18T12:25:00Z' },
  { ...base, name: 'neo-audit', display_name: 'Image pipeline audit', project_alias: 'msm', activity_at: '2026-08-18T06:00:00Z', agent_created: true, attention_flag: true, attention_kind: 'artifact', attention_reason: 'New artifact: Audit report', attention_at: '2026-08-18T10:00:00Z' },
  { ...base, name: 'neo-quiet', display_name: 'Weekly digest', project_alias: 'msm', activity_at: '2026-08-18T05:00:00Z', agent_created: true },
  { ...base, name: 'jf-report', display_name: 'Latency report', project_alias: 'devx', activity_at: '2026-08-18T04:00:00Z', attention_flag: true, attention_kind: 'artifact', attention_reason: 'New artifact: p95 chart', attention_at: '2026-08-18T09:00:00Z' },
  { ...base, name: 'jf-shipped', display_name: 'Usage widget', project_alias: 'devx', activity_at: '2026-08-10T05:00:00Z', done_at: '2026-08-17T05:00:00Z' },
]

async function mockInboxAPI(page, options = {}) {
  let sessions = structuredClone(inboxFixtures)
  const calls = []
  const patch = (name, change) => { sessions = sessions.map(item => item.name === name ? { ...item, ...change } : item) }
  await page.addInitScript(() => localStorage.setItem('devx_authed', '1'))
  await page.route('**/api/sessions', route => route.request().method() === 'GET'
    ? route.fulfill({ json: { sessions, stale_summary: { total: sessions.length, clean: 0, needs_review: 0, broken: 0 } } })
    : route.continue())
  // Undo tokens map to the session as it was before the click, like the server's.
  let lastUntil = null
  const undos = new Map()
  const offerUndo = (name) => { const token = `undo-${undos.size + 1}`; undos.set(token, sessions.find(item => item.name === name)); return { undo: token, undo_seconds: 5 } }
  // Tests can make the next call to an action fail, or hold it until released.
  const failNext = new Set()
  const held = new Map()
  await page.route(/\/api\/sessions\/(seen|done|flag|dismiss|undo|snooze|auto-done|auto-resume|keep)\?name=.+$/, async route => {
    const url = new URL(route.request().url())
    const name = url.searchParams.get('name')
    const action = url.pathname.split('/').pop()
    const method = route.request().method()
    calls.push(`${method} ${action} ${name}`)
    if (held.has(action)) await held.get(action).promise
    if (failNext.delete(action)) return route.fulfill({ status: 500, json: { error: `${action} failed` } })
    const current = sessions.find(item => item.name === name)
    if (action === 'seen') {
      // Mirrors the server: a question or permission request stays, anything else clears.
      const stays = current.attention_flag && ['question', 'permission'].includes(current.attention_kind)
      patch(name, stays ? { attention_seen: true } : { attention_flag: false })
      return route.fulfill({ json: { still_flagged: !!stays } })
    }
    if (action === 'done' && method === 'POST') {
      const offer = offerUndo(name)
      patch(name, { done_at: '2026-08-18T12:30:00Z', pinned: false, attention_flag: false })
      return route.fulfill({ json: offer })
    }
    if (action === 'dismiss') {
      const offer = offerUndo(name)
      patch(name, { attention_flag: false, attention_seen: false })
      return route.fulfill({ json: offer })
    }
    if (action === 'undo') {
      const token = url.searchParams.get('token')
      if (!undos.has(token)) return route.fulfill({ status: 410, json: { error: 'this can no longer be undone' } })
      const before = undos.get(token)
      undos.delete(token)
      if (options.undoRestores === false) return route.fulfill({ json: { restored: false } })
      // Put the whole earlier record back; a merge would keep done_at.
      sessions = sessions.map(item => item.name === name ? before : item)
      return route.fulfill({ json: { restored: true } })
    }
    if (action === 'snooze' && method === 'POST') {
      const until = url.searchParams.get('until')
      lastUntil = until
      const offer = offerUndo(name)
      patch(name, { snoozed_until: until, done_at: null })
      return route.fulfill({ json: { snoozed_until: until, ...offer } })
    }
    if (action === 'auto-done') patch(name, { auto_done: method === 'POST' })
    if (action === 'auto-resume') patch(name, { auto_resume: method === 'POST' })
    if (action === 'keep') patch(name, { auto_done: false, done_at: null, done_reason: '' })
    if (action === 'snooze') patch(name, { snoozed_until: null })
    if (action === 'done') patch(name, { done_at: null })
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
  return {
    calls,
    lastUntil: () => lastUntil,
    failNext: action => failNext.add(action),
    expireUndos: () => undos.clear(),
    hold(action) { let release; const promise = new Promise(resolve => { release = resolve }); held.set(action, { promise }); return () => { held.delete(action); release() } },
    setSessions: next => { sessions = next(sessions) },
  }
}

const rowNames = list => list.getByRole('listitem').evaluateAll(items => items.map(item => item.querySelector('button').textContent.trim()))

test('sessions that need you lead the list and the rest wait on shelves', async ({ page }) => {
  await page.setViewportSize({ width: 1280, height: 800 })
  await mockInboxAPI(page)
  await page.goto('/')

  const needs = page.getByRole('list', { name: 'Needs you' })
  // Most recent first; the agent-created session is here only because it failed.
  expect(await rowNames(needs)).toEqual(['Gatepost egress policy', 'Fix web PID file', 'Nightly CVE sweep'])
  await expect(needs).toContainText('Pi finished a turn')
  await expect(needs).toContainText('Allow api.stripe.com?')
  await expect(needs).toContainText('Run failed: go test exit 1')
  // A new artifact on your own session is unread, not waiting on you: it keeps
  // its place in Recent and shows what is new.
  const recent = page.getByRole('list', { name: 'Recent' })
  expect(await rowNames(recent)).toEqual(['Agy chat previews', 'Latency report'])
  await expect(recent).toContainText('New artifact: p95 chart')

  // Shelves show counts and stay closed until asked.
  const working = page.getByRole('button', { name: /^Working/ })
  const background = page.getByRole('button', { name: /^Background/ })
  const done = page.getByRole('button', { name: /^Done/ })
  await expect(working).toContainText('1')
  await expect(background).toContainText('2')
  await expect(background).toContainText('1 new')
  await expect(done).toContainText('1')
  await expect(page.getByText('Ramble mac client')).toHaveCount(0)

  await background.click()
  await expect(background).toHaveAttribute('aria-expanded', 'true')
  const shelf = page.getByRole('list', { name: 'Background' })
  expect(await rowNames(shelf)).toEqual(['Image pipeline audit', 'Weekly digest'])
  await expect(shelf).toContainText('New artifact: Audit report')

  // One shelf open at a time.
  await working.click()
  await expect(background).toHaveAttribute('aria-expanded', 'false')
  expect(await rowNames(page.getByRole('list', { name: 'Working' }))).toEqual(['Ramble mac client'])
})

test('opening clears a finished turn but a question stays until dismissed', async ({ page }) => {
  await page.setViewportSize({ width: 1280, height: 800 })
  const api = await mockInboxAPI(page)
  await page.goto('/')
  const needs = page.getByRole('list', { name: 'Needs you' })

  const open = page.getByRole('list', { name: 'Open' })
  await page.getByRole('button', { name: /^Fix web PID file/ }).click()
  await expect(needs.getByText('Fix web PID file')).toHaveCount(0)
  // The open session sits on top while you are in it...
  await expect(open).toContainText('Fix web PID file')

  await page.getByRole('button', { name: /^Gatepost egress policy/ }).click()
  // ...and goes back to its place when you open another.
  await expect(page.getByRole('list', { name: 'Recent' })).toContainText('Fix web PID file')
  const question = open.getByRole('listitem').filter({ hasText: 'Gatepost egress policy' })
  await expect(question.getByText('seen', { exact: true })).toBeVisible()
  await expect(question).toContainText('Allow api.stripe.com?')
  expect(api.calls).toEqual(['POST seen jf-web-pid', 'POST seen jf-gatepost'])

  await question.getByRole('button', { name: 'Dismiss Gatepost egress policy' }).click()
  await expect(question).not.toContainText('Allow api.stripe.com?')
  expect(api.calls.at(-1)).toBe('POST dismiss jf-gatepost')
  // An unanswered question is still waiting once you move on.
})

test('the session you open stays at the very top, so you can act on it there', async ({ page }) => {
  await page.setViewportSize({ width: 1280, height: 800 })
  const api = await mockInboxAPI(page)
  await page.route(/\/api\/sessions\?name=/, route => {
    if (route.request().method() !== 'DELETE') return route.fallback()
    const name = new URL(route.request().url()).searchParams.get('name')
    api.setSessions(list => list.filter(item => item.name !== name))
    return route.fulfill({ status: 200, json: { ok: true } })
  })
  await page.goto('/')
  // The first session row in the sidebar, whatever section it is in.
  const firstRow = () => page.locator('[data-session-sidebar] [data-session-row]').first().locator('xpath=ancestor::*[@role="listitem"][1]')
  // Before: the question sits above Fix web PID file in Needs you.
  await expect(firstRow()).toContainText('Gatepost egress policy')

  await page.getByRole('button', { name: /^Fix web PID file/ }).click()
  const open = page.getByRole('list', { name: 'Open' })
  await expect(open.getByRole('listitem')).toHaveCount(1)
  await expect(firstRow()).toContainText('Fix web PID file')
  // A session from a shelf comes up top too.
  await page.getByRole('button', { name: /^Done/ }).click()
  await page.getByRole('button', { name: /^Usage widget/ }).click()
  await expect(firstRow()).toContainText('Usage widget')
  await page.getByRole('button', { name: /^Done/ }).click()

  // Back to the first: delete it right where it is.
  await page.getByRole('button', { name: /^Fix web PID file/ }).click()
  await expect(firstRow()).toContainText('Fix web PID file')
  await firstRow().hover()
  await firstRow().getByRole('button', { name: 'delete jf-web-pid' }).click()
  await firstRow().getByRole('button', { name: 'confirm delete jf-web-pid' }).click()
  await expect(page.locator('[data-session-sidebar]').getByText('Fix web PID file')).toHaveCount(0)
})

test('mark done and dismiss can be undone for five seconds', async ({ page }) => {
  await page.setViewportSize({ width: 1280, height: 800 })
  await page.clock.install()
  const api = await mockInboxAPI(page)
  await page.goto('/')
  const needs = page.getByRole('list', { name: 'Needs you' })
  const undoBar = page.getByRole('status').filter({ hasText: 'Undo' })

  // Dismiss a question, then take it back: the question returns.
  await needs.getByRole('button', { name: 'Dismiss Gatepost egress policy' }).click()
  await expect(needs.getByText('Gatepost egress policy')).toHaveCount(0)
  await expect(undoBar).toContainText('Dismissed Gatepost egress policy')
  await undoBar.getByRole('button', { name: 'Undo' }).click()
  await expect(needs).toContainText('Allow api.stripe.com?')
  await expect(undoBar).toHaveCount(0)

  // Mark done, then undo: the session leaves the Done shelf again.
  await page.getByRole('button', { name: 'Mark done Agy chat previews' }).click()
  await expect(undoBar).toContainText('Filed Agy chat previews as Done')
  await undoBar.getByRole('button', { name: 'Undo' }).click()
  await expect(page.getByRole('list', { name: 'Recent' })).toContainText('Agy chat previews')
  expect(api.calls.filter(call => /undo|dismiss|done/.test(call))).toEqual([
    'POST dismiss jf-gatepost', 'POST undo jf-gatepost', 'POST done jf-idle', 'POST undo jf-idle',
  ])

  // The offer goes away by itself after five seconds.
  await page.getByRole('button', { name: 'Mark done Agy chat previews' }).click()
  await expect(undoBar).toBeVisible()
  await page.clock.fastForward(4000)
  await expect(undoBar).toBeVisible()
  await page.clock.fastForward(1500)
  await expect(undoBar).toHaveCount(0)
})

test('snooze hides a session until a time; wake or undo brings it back', async ({ page }) => {
  await page.setViewportSize({ width: 1280, height: 800 })
  await page.clock.install({ time: new Date(2026, 7, 18, 10, 20) })
  const api = await mockInboxAPI(page)
  await page.goto('/')
  const recent = page.getByRole('list', { name: 'Recent' })
  // Nothing is snoozed yet, so there is no Snoozed shelf.
  await expect(page.getByRole('button', { name: /^Snoozed/ })).toHaveCount(0)

  await page.getByRole('button', { name: 'Snooze Agy chat previews' }).click()
  const menu = page.getByRole('group', { name: 'Snooze Agy chat previews until' })
  await expect(menu.getByRole('button')).toHaveText(['1 hour', 'This evening', 'Tomorrow', 'Next week', 'cancel'])
  await menu.getByRole('button', { name: 'Tomorrow' }).click()
  await expect(recent.getByText('Agy chat previews')).toHaveCount(0)
  const posted = api.calls.at(-1)
  expect(posted).toBe('POST snooze jf-idle')
  expect(new Date(api.lastUntil()).getTime()).toBe(new Date(2026, 7, 19, 9).getTime())

  // The shelf shows when it comes back, and Wake returns it at once.
  const shelfButton = page.getByRole('button', { name: /^Snoozed/ })
  await expect(shelfButton).toContainText('1')
  await shelfButton.click()
  const shelf = page.getByRole('list', { name: 'Snoozed' })
  await expect(shelf).toContainText('until tomorrow 9 AM')
  await shelf.getByRole('button', { name: 'Wake Agy chat previews' }).click()
  await expect(recent).toContainText('Agy chat previews')
  expect(api.calls.at(-1)).toBe('DELETE snooze jf-idle')

  // Undo right after snoozing does the same.
  await page.getByRole('button', { name: 'Snooze Agy chat previews' }).click()
  await page.getByRole('group', { name: 'Snooze Agy chat previews until' }).getByRole('button', { name: '1 hour' }).click()
  const undoBar = page.getByRole('status').filter({ hasText: 'Undo' })
  await expect(undoBar).toContainText('Snoozed Agy chat previews until 11:20 AM')
  await undoBar.getByRole('button', { name: 'Undo' }).click()
  await expect(recent).toContainText('Agy chat previews')

  // Escape closes the choices without snoozing.
  const before = api.calls.length
  await page.getByRole('button', { name: 'Snooze Agy chat previews' }).click()
  await page.keyboard.press('Escape')
  await expect(page.getByRole('group', { name: 'Snooze Agy chat previews until' })).toHaveCount(0)
  expect(api.calls.length).toBe(before)
})

test('on a phone, snooze is on the row that needs you and names keep their room', async ({ page }) => {
  await page.setViewportSize({ width: 390, height: 844 })
  const api = await mockInboxAPI(page)
  await page.goto('/')
  const needs = page.getByRole('list', { name: 'Needs you' })
  const row = needs.getByRole('listitem').filter({ hasText: 'Fix web PID file' })
  // A fifth 44px button beside the name would squeeze it; the name keeps its room.
  expect((await row.getByRole('button', { name: /^Fix web PID file/ }).boundingBox()).width).toBeGreaterThanOrEqual(128)
  const snooze = row.getByRole('button', { name: 'Snooze Fix web PID file' })
  expect((await snooze.boundingBox()).height).toBeGreaterThanOrEqual(44)
  await snooze.click()
  const menu = page.getByRole('group', { name: 'Snooze Fix web PID file until' })
  for (const choice of await menu.getByRole('button').all()) {
    expect((await choice.boundingBox()).height).toBeGreaterThanOrEqual(44)
  }
  await menu.getByRole('button', { name: 'Tomorrow' }).click()
  await expect(needs.getByText('Fix web PID file')).toHaveCount(0)
  expect(api.calls.at(-1)).toBe('POST snooze jf-web-pid')

  await page.getByRole('button', { name: /^Snoozed/ }).click()
  const wake = page.getByRole('list', { name: 'Snoozed' }).getByRole('button', { name: 'Wake Fix web PID file' })
  expect((await wake.boundingBox()).height).toBeGreaterThanOrEqual(44)
  await wake.click()
  await expect(needs).toContainText('Fix web PID file')
  expect(await page.evaluate(() => document.documentElement.scrollWidth <= document.documentElement.clientWidth)).toBe(true)
})

test('an undo that arrives too late says so and changes nothing', async ({ page }) => {
  await page.setViewportSize({ width: 1280, height: 800 })
  await mockInboxAPI(page, { undoRestores: false })
  await page.goto('/')
  await page.getByRole('button', { name: 'Mark done Agy chat previews' }).click()
  await page.getByRole('status').filter({ hasText: 'Undo' }).getByRole('button', { name: 'Undo' }).click()
  await expect(page.locator('div:not(.sr-only)').filter({ hasText: 'Agy chat previews changed in the meantime, so nothing was undone.' }).last()).toBeVisible()
  await expect(page.getByRole('button', { name: /^Done/ })).toContainText('2')
})

test('an undo the server no longer accepts says so and the message stays', async ({ page }) => {
  await page.setViewportSize({ width: 1280, height: 800 })
  const api = await mockInboxAPI(page)
  await page.goto('/')
  await page.getByRole('button', { name: 'Mark done Agy chat previews' }).click()
  const undoBar = page.getByRole('status').filter({ hasText: 'Undo' })
  await expect(undoBar).toBeVisible()
  api.expireUndos()
  await undoBar.getByRole('button', { name: 'Undo' }).click()
  const alert = page.getByRole('alert').filter({ hasText: 'Too late to undo' })
  await expect(alert).toBeVisible()
  // The reload that follows every action must not wipe the message.
  const reloaded = page.waitForResponse(response => response.url().endsWith('/api/sessions') && response.request().method() === 'GET')
  await page.evaluate(() => document.dispatchEvent(new Event('visibilitychange')))
  await reloaded
  await expect(alert).toBeVisible()
  // An action's error is not a load error: there is nothing to retry.
  await expect(alert.getByRole('button', { name: 'Retry' })).toHaveCount(0)
  // Another action that works does not wipe it either.
  await page.getByRole('list', { name: 'Needs you' }).getByRole('button', { name: 'Dismiss Gatepost egress policy' }).click()
  await expect(page.getByRole('status').filter({ hasText: 'Dismissed Gatepost egress policy' })).toBeVisible()
  await expect(alert).toBeVisible()
  await expect(page.getByRole('button', { name: /^Done/ })).toContainText('2')
})

test('a failed action puts only that session back and says what failed', async ({ page }) => {
  await page.setViewportSize({ width: 1280, height: 800 })
  const api = await mockInboxAPI(page)
  await page.goto('/')
  const needs = page.getByRole('list', { name: 'Needs you' })
  const recent = page.getByRole('list', { name: 'Recent' })
  // Snooze is slow and will fail; dismiss another session while it is in flight.
  const release = api.hold('snooze')
  api.failNext('snooze')
  await page.getByRole('button', { name: 'Snooze Agy chat previews' }).click()
  await page.getByRole('group', { name: 'Snooze Agy chat previews until' }).getByRole('button', { name: 'Tomorrow' }).click()
  await expect(recent.getByText('Agy chat previews')).toHaveCount(0)
  // A list reload that lands while the snooze is still in flight reads the
  // server before the write; it must not put the row back.
  const reloaded = page.waitForResponse(response => response.url().endsWith('/api/sessions') && response.request().method() === 'GET')
  await page.evaluate(() => document.dispatchEvent(new Event('visibilitychange')))
  await reloaded
  await expect(recent.getByText('Agy chat previews')).toHaveCount(0)
  await needs.getByRole('button', { name: 'Dismiss Gatepost egress policy' }).click()
  await expect(needs.getByText('Gatepost egress policy')).toHaveCount(0)
  release()
  await expect(page.getByRole('alert').filter({ hasText: 'snooze failed' })).toBeVisible()
  // The snoozed row is back; the dismissed one stays dismissed.
  await expect(recent).toContainText('Agy chat previews')
  await expect(needs.getByText('Gatepost egress policy')).toHaveCount(0)
})

test('undoing a snooze files a Done session again', async ({ page }) => {
  await page.setViewportSize({ width: 1280, height: 800 })
  const api = await mockInboxAPI(page)
  await page.goto('/')
  await page.getByRole('button', { name: /^Done/ }).click()
  const done = page.getByRole('list', { name: 'Done' })
  await done.getByRole('button', { name: 'Snooze Usage widget' }).click()
  await page.getByRole('group', { name: 'Snooze Usage widget until' }).getByRole('button', { name: 'Tomorrow' }).click()
  await expect(page.getByRole('button', { name: /^Snoozed/ })).toContainText('1')
  await page.getByRole('status').filter({ hasText: 'Undo' }).getByRole('button', { name: 'Undo' }).click()
  await expect(page.getByRole('button', { name: /^Snoozed/ })).toHaveCount(0)
  await expect(page.getByRole('button', { name: /^Done/ })).toContainText('1')
  expect(api.calls.slice(-2)).toEqual(['POST snooze jf-shipped', 'POST undo jf-shipped'])
})

test('after a keyboard action focus moves to Undo, and the key still held does not undo it', async ({ page }) => {
  await page.setViewportSize({ width: 1280, height: 800 })
  const api = await mockInboxAPI(page)
  await page.goto('/')
  const needs = page.getByRole('list', { name: 'Needs you' })
  await needs.getByRole('button', { name: 'Dismiss Gatepost egress policy' }).focus()
  await page.keyboard.down('Enter')
  const undo = page.getByRole('status').filter({ hasText: 'Undo' }).getByRole('button', { name: 'Undo' })
  await expect(undo).toBeFocused()
  // The polite live region tells a screen reader that Undo is available.
  await expect(page.locator('[aria-live="polite"]').filter({ hasText: 'Dismissed Gatepost egress policy. Undo available.' })).toHaveCount(1)
  // Enter is still down and repeating; it now lands on Undo.
  await page.keyboard.down('Enter')
  await page.keyboard.down('Enter')
  await page.keyboard.up('Enter')
  // A second tap straight after is the same slip of the hand.
  await page.keyboard.press('Enter')
  await expect(undo).toBeVisible()
  expect(api.calls.filter(call => call.includes('undo'))).toEqual([])
  await expect(needs.getByText('Gatepost egress policy')).toHaveCount(0)
  // No session was opened by any of it.
  await expect(page.getByText('select a session')).toBeVisible()
  expect(api.calls.filter(call => call.includes('seen'))).toEqual([])
  // A deliberate press a moment later does undo.
  await expect(async () => {
    await page.keyboard.press('Enter')
    expect(api.calls.filter(call => call.includes('undo'))).toEqual(['POST undo jf-gatepost'])
  }).toPass({ timeout: 5_000 })
  await expect(needs).toContainText('Gatepost egress policy')
})

test('a quick Enter that was let go before the server answered does not block Undo', async ({ page }) => {
  await page.setViewportSize({ width: 1280, height: 800 })
  const api = await mockInboxAPI(page)
  await page.goto('/')
  const needs = page.getByRole('list', { name: 'Needs you' })
  // A real server takes a moment: the key is down and up again before focus
  // reaches Undo.
  const release = api.hold('dismiss')
  await needs.getByRole('button', { name: 'Dismiss Gatepost egress policy' }).focus()
  await page.keyboard.press('Enter')
  release()
  const undo = page.getByRole('status').filter({ hasText: 'Undo' }).getByRole('button', { name: 'Undo' })
  await expect(undo).toBeFocused()
  await page.waitForTimeout(500)
  await page.keyboard.press('Enter')
  await expect.poll(() => api.calls.filter(call => call.includes('undo'))).toEqual(['POST undo jf-gatepost'])
  await expect(needs).toContainText('Gatepost egress policy')
  // Nothing was opened along the way.
  await expect(page.getByText('select a session')).toBeVisible()
  expect(api.calls.filter(call => call.includes('seen'))).toEqual([])
})

test('the Undo offer waits while you are on it, but not past the time the server allows', async ({ page }) => {
  await page.setViewportSize({ width: 1280, height: 800 })
  await page.clock.install()
  await mockInboxAPI(page)
  await page.goto('/')
  // With the pointer elsewhere it goes after five seconds.
  await page.getByRole('button', { name: 'Mark done Agy chat previews' }).click()
  const bar = page.getByRole('status').filter({ hasText: 'Undo' })
  await expect(bar).toBeVisible()
  await page.mouse.move(700, 700)
  await page.clock.runFor(6_000)
  await expect(bar).toHaveCount(0)

  // Taken from the keyboard, focus sits on Undo and holds the offer open.
  await page.getByRole('list', { name: 'Needs you' }).getByRole('button', { name: 'Dismiss Gatepost egress policy' }).focus()
  await page.keyboard.press('Enter')
  const undo = bar.getByRole('button', { name: 'Undo' })
  await expect(undo).toBeFocused()
  await page.clock.runFor(8_000)
  await expect(undo).toBeVisible()
  // The server forgets the action after 15 seconds; the offer goes before
  // that, and focus goes back into the list rather than nowhere.
  await page.clock.runFor(6_000)
  await expect(bar).toHaveCount(0)
  expect(await page.evaluate(() => document.activeElement !== document.body && !!document.activeElement.closest('[data-session-sidebar]'))).toBe(true)
})

test('focus is not pulled to Undo from something you moved on to', async ({ page }) => {
  await page.setViewportSize({ width: 1280, height: 800 })
  const api = await mockInboxAPI(page)
  await page.goto('/')
  // The dismiss is slow; the owner starts filtering the list meanwhile.
  const release = api.hold('dismiss')
  await page.getByRole('list', { name: 'Needs you' }).getByRole('button', { name: 'Dismiss Gatepost egress policy' }).focus()
  await page.keyboard.press('Enter')
  const search = page.getByPlaceholder(/filter|search/i).first()
  await search.focus()
  await page.keyboard.type('lat')
  release()
  await expect(page.getByRole('status').filter({ hasText: 'Undo' })).toBeVisible()
  await expect(search).toBeFocused()
  await page.keyboard.type('e')
  await expect(search).toHaveValue('late')
})

test('keyboard focus stays on the row after an action that offers no undo', async ({ page }) => {
  await page.setViewportSize({ width: 1280, height: 800 })
  await mockInboxAPI(page)
  await page.goto('/')
  await page.getByRole('button', { name: /^Done/ }).click()
  await page.getByRole('list', { name: 'Done' }).getByRole('button', { name: 'Reopen Usage widget' }).focus()
  await page.keyboard.press('Enter')
  // The row moved to Recent; focus goes with it instead of dropping to the page.
  await expect(page.getByRole('list', { name: 'Recent' }).getByRole('button', { name: /^Usage widget/ })).toBeFocused()
})

test('the same message twice in a row is announced twice', async ({ page }) => {
  await page.setViewportSize({ width: 1280, height: 800 })
  const api = await mockInboxAPI(page)
  await page.goto('/')
  // Watch the live region: a screen reader speaks only when its text changes.
  await page.evaluate(() => {
    window.__spoken = []
    const region = [...document.querySelectorAll('[aria-live="polite"]')].find(el => el.closest('[data-session-sidebar]'))
    new MutationObserver(() => { if (region.textContent.trim()) window.__spoken.push(region.textContent.trim()) }).observe(region, { childList: true, characterData: true, subtree: true })
  })
  for (let attempt = 0; attempt < 2; attempt++) {
    api.failNext('dismiss')
    await page.getByRole('list', { name: 'Needs you' }).getByRole('button', { name: 'Dismiss Gatepost egress policy' }).click()
    await expect.poll(() => page.evaluate(() => window.__spoken.filter(text => text === 'dismiss failed').length)).toBe(attempt + 1)
  }
})

test('a pin survives a list reload that started before the pin was saved', async ({ page }) => {
  await page.setViewportSize({ width: 1280, height: 800 })
  await mockInboxAPI(page)
  // Hold the pin request, and let a reload through while it waits.
  let releasePin
  const pinHeld = new Promise(resolve => { releasePin = resolve })
  await page.route(/\/api\/sessions\/pin\?name=.+$/, async route => { await pinHeld; await route.fulfill({ status: 204 }) })
  await page.goto('/')
  await page.getByRole('list', { name: 'Recent' }).getByRole('button', { name: 'Pin Agy chat previews' }).click()
  await expect(page.getByRole('list', { name: 'Pinned' })).toContainText('Agy chat previews')
  const reloaded = page.waitForResponse(response => response.url().endsWith('/api/sessions') && response.request().method() === 'GET')
  await page.evaluate(() => document.dispatchEvent(new Event('visibilitychange')))
  await reloaded
  await expect(page.getByRole('list', { name: 'Pinned' })).toContainText('Agy chat previews')
  releasePin()
})

test('a snooze choice means the time the menu showed', async ({ page }) => {
  await page.setViewportSize({ width: 1280, height: 800 })
  // Opened just before midnight, clicked just after.
  await page.clock.install({ time: new Date(2026, 7, 18, 23, 59, 30) })
  const api = await mockInboxAPI(page)
  await page.goto('/')
  await page.getByRole('button', { name: 'Snooze Agy chat previews' }).click()
  const menu = page.getByRole('group', { name: 'Snooze Agy chat previews until' })
  await expect(menu).toBeVisible()
  await page.clock.runFor(60_000)
  await menu.getByRole('button', { name: 'Tomorrow' }).click()
  await expect.poll(() => api.lastUntil()).not.toBeNull()
  expect(new Date(api.lastUntil()).getTime()).toBe(new Date(2026, 7, 19, 9).getTime())
})

test('the Projects view shows what a session needs and lets you wake a snoozed one', async ({ page }) => {
  await page.setViewportSize({ width: 1280, height: 800 })
  await mockInboxAPI(page)
  await page.goto('/')
  await page.getByRole('button', { name: 'Snooze Agy chat previews' }).click()
  await page.getByRole('group', { name: 'Snooze Agy chat previews until' }).getByRole('button', { name: 'Tomorrow' }).click()
  await page.getByRole('button', { name: 'Projects' }).click()
  // A question shows its reason and can be dismissed here too.
  const asked = page.getByRole('listitem').filter({ hasText: 'Gatepost egress policy' })
  await expect(asked).toContainText('Allow api.stripe.com?')
  await expect(asked.getByRole('button', { name: 'Dismiss Gatepost egress policy' })).toBeVisible()
  // A snoozed session says when it returns and offers Wake, not Snooze.
  const snoozed = page.getByRole('listitem').filter({ hasText: 'Agy chat previews' })
  await expect(snoozed).toContainText('until tomorrow 9 AM')
  await expect(snoozed.getByRole('button', { name: 'Snooze Agy chat previews' })).toHaveCount(0)
  await snoozed.getByRole('button', { name: 'Wake Agy chat previews' }).click()
  await expect(snoozed).not.toContainText('until tomorrow')
  // A Done session offers Reopen.
  await expect(page.getByRole('listitem').filter({ hasText: 'Usage widget' }).getByRole('button', { name: 'Reopen Usage widget' })).toBeVisible()
})

test('mark done files a session on the Done shelf and reopen brings it back', async ({ page }) => {
  await page.setViewportSize({ width: 1280, height: 800 })
  const api = await mockInboxAPI(page)
  await page.goto('/')

  await page.getByRole('button', { name: 'Mark done Agy chat previews' }).click()
  expect(await rowNames(page.getByRole('list', { name: 'Recent' }))).toEqual(['Latency report'])
  const done = page.getByRole('button', { name: /^Done/ })
  await expect(done).toContainText('2')
  await done.click()
  const shelf = page.getByRole('list', { name: 'Done' })
  expect(await rowNames(shelf)).toEqual(['Agy chat previews', 'Usage widget'])

  await shelf.getByRole('button', { name: 'Reopen Usage widget' }).click()
  await expect(page.getByRole('list', { name: 'Recent' })).toContainText('Usage widget')
  await expect(done).toContainText('1')
  expect(api.calls).toEqual(['POST done jf-idle', 'DELETE done jf-shipped'])
})

test('search finds sessions on shelves and lists them inline', async ({ page }) => {
  await page.setViewportSize({ width: 1280, height: 800 })
  await mockInboxAPI(page)
  await page.goto('/')
  await page.getByLabel('filter sessions').fill('msm')
  expect(await rowNames(page.getByRole('list', { name: 'Background' }))).toEqual(['Image pipeline audit', 'Weekly digest'])
  await expect(page.getByRole('button', { name: /^Background/ })).toHaveCount(0)
  await page.getByLabel('filter sessions').fill('ramble')
  expect(await rowNames(page.getByRole('list', { name: 'Working' }))).toEqual(['Ramble mac client'])
})

test('shelves and row actions keep 44px touch targets on a phone', async ({ page }) => {
  await page.setViewportSize({ width: 390, height: 844 })
  await mockInboxAPI(page)
  await page.goto('/')
  const targets = [
    page.getByRole('button', { name: /^Working/ }),
    page.getByRole('button', { name: /^Done/ }),
    page.getByRole('button', { name: 'Mark done Agy chat previews' }),
    page.getByRole('button', { name: 'Dismiss Gatepost egress policy' }),
    page.getByRole('button', { name: 'New session' }),
  ]
  for (const target of targets) {
    const box = await target.boundingBox()
    expect(box.height, await target.getAttribute('aria-label') || await target.textContent()).toBeGreaterThanOrEqual(44)
  }
  expect(await page.evaluate(() => document.documentElement.scrollWidth <= document.documentElement.clientWidth)).toBe(true)
})

test('a session filed automatically says why, and can be kept', async ({ page }) => {
  await page.setViewportSize({ width: 1280, height: 800 })
  const api = await mockInboxAPI(page)
  api.setSessions(list => list.map(item => item.name === 'jf-shipped' ? { ...item, done_reason: 'PR merged', auto_done: true } : item))
  await page.goto('/')
  await page.getByRole('button', { name: /^Done/ }).click()
  const shelf = page.getByRole('list', { name: 'Done' })
  const row = shelf.getByRole('listitem').filter({ hasText: 'Usage widget' })
  await expect(row).toContainText('PR merged')
  // Keep: back to Recent, and never filed automatically again.
  await row.getByRole('button', { name: 'Keep Usage widget' }).click()
  await expect(page.getByRole('list', { name: 'Recent' })).toContainText('Usage widget')
  // One request does both, so they cannot half-succeed.
  expect(api.calls.slice(-1)).toEqual(['POST keep jf-shipped'])
  await expect(page.locator('[aria-live="polite"]').filter({ hasText: 'Kept Usage widget. It will not be filed automatically.' })).toHaveCount(1)
})

test('a session out of quota says when it continues, and that can be turned off and on', async ({ page }) => {
  await page.setViewportSize({ width: 390, height: 844 })
  const api = await mockInboxAPI(page)
  const quota_resume_at = new Date(Date.now() + 2 * 3600_000).toISOString()
  api.setSessions(list => list.map(item => item.name === 'jf-idle' ? { ...item, quota_resume_at, auto_resume: true } : item))
  await page.goto('/')
  const row = page.getByRole('listitem').filter({ hasText: 'Agy chat previews' })
  await expect(row).toContainText('Out of quota · continues')
  const off = row.getByRole('button', { name: "Don't continue Agy chat previews when its quota is back" })
  expect((await off.boundingBox()).height).toBeGreaterThanOrEqual(44)
  await off.click()
  await expect(row).toContainText('Out of quota until')
  await row.getByRole('button', { name: 'Continue Agy chat previews when its quota is back', exact: true }).click()
  await expect(row).toContainText('Out of quota · continues')
  expect(api.calls.filter(call => call.includes('auto-resume'))).toEqual(['DELETE auto-resume jf-idle', 'POST auto-resume jf-idle'])
  expect(await page.evaluate(() => document.documentElement.scrollWidth <= document.documentElement.clientWidth)).toBe(true)
})

test('delete is a trash icon that matches the other row actions and turns red when armed', async ({ page }) => {
  await page.setViewportSize({ width: 1280, height: 800 })
  await mockSessionAPI(page)
  await page.goto('/')
  const row = page.getByRole('listitem').filter({ hasText: 'Newer beta' })
  await row.hover()
  const remove = row.getByRole('button', { name: /delete newer-beta$/ })
  const done = row.getByRole('button', { name: /^Mark done/ })
  await expect(remove.locator('svg')).toHaveCount(1)
  await expect(remove).not.toContainText('×')
  // Same size and resting colour as Mark done.
  const [removeBox, doneBox] = await Promise.all([remove.boundingBox(), done.boundingBox()])
  expect(Math.round(removeBox.width)).toBe(Math.round(doneBox.width))
  expect(Math.round(removeBox.height)).toBe(Math.round(doneBox.height))
  const color = el => getComputedStyle(el).color
  expect(await remove.evaluate(color)).toBe(await done.evaluate(color))
  // Armed: red, and says so.
  await remove.click()
  const armed = row.getByRole('button', { name: 'confirm delete newer-beta' })
  await expect(armed).toBeVisible()
  expect(await armed.evaluate(color)).not.toBe(await done.evaluate(color))
})

test('the help panel explains grouped sessions', async ({ page }) => {
  await page.setViewportSize({ width: 1280, height: 800 })
  await mockSessionAPI(page)
  await page.goto('/')
  await page.getByRole('button', { name: 'what the sections and badges mean' }).click()
  await expect(page.getByText('sections and badges', { exact: true })).toBeVisible()
  await expect(page.getByText(/Snoozed.*set aside until/)).toBeVisible()
})

test('clicking anywhere in a row opens it, but its own buttons still do their job', async ({ page }) => {
  await page.setViewportSize({ width: 1280, height: 800 })
  const api = await mockInboxAPI(page)
  await page.goto('/')
  const open = page.getByRole('list', { name: 'Open' })
  const needs = page.getByRole('list', { name: 'Needs you' })

  // The project/branch line.
  await needs.getByRole('listitem').filter({ hasText: 'Fix web PID file' }).getByText('jf-web-pid', { exact: true }).click()
  await expect(open).toContainText('Fix web PID file')

  // The reason line.
  const question = needs.getByRole('listitem').filter({ hasText: 'Gatepost egress policy' })
  await question.getByText('Allow api.stripe.com?').click()
  await expect(open).toContainText('Gatepost egress policy')

  // A button in the row does its own thing and does not open the row.
  const cve = needs.getByRole('listitem').filter({ hasText: 'Nightly CVE sweep' })
  await cve.hover()
  await cve.getByRole('button', { name: 'Snooze Nightly CVE sweep' }).first().click()
  await expect(page.getByRole('group', { name: 'Snooze Nightly CVE sweep until' })).toBeVisible()
  await expect(open).toContainText('Gatepost egress policy')
  await expect(open).not.toContainText('Nightly CVE sweep')
  expect(api.calls.filter(c => c.startsWith('POST seen'))).toEqual(['POST seen jf-web-pid', 'POST seen jf-gatepost'])
})

// ---- Handoffs: prompts an agent wrote for a new session ----------

async function mockHandoff(page, { startedAs, project = 'scratch' } = {}) {
  await page.route('**/api/settings', route => route.fulfill({ json: agentSettings }))
  await page.route('**/api/projects', route => route.fulfill({ json: { projects: ['devx', 'scratch'], targets: { scratch: 'host' }, agents: { scratch: 'pi' }, no_worktree: ['scratch'] } }))
  await page.route('**/api/models', route => route.fulfill({ json: { models: ['anthropic/claude-opus', 'openai/gpt', 'openai/gpt-5-5-mini'], default: 'anthropic/claude-opus', efforts: { 'anthropic/claude-opus': ['off'], 'openai/gpt-5-5-mini': ['low', 'medium', 'xhigh'] }, default_efforts: { 'anthropic/claude-opus': 'off', 'openai/gpt-5-5-mini': 'medium' } } }))
  const item = { id: 'h1', type: 'document', title: 'Put docs behind Access', file: 'handoffs/access.md', created: '2026-08-18T12:00:00Z', url: '/sessions/jf-idle/artifacts/handoffs/access.md', handoff: { project, model: 'openai/gpt', ...(startedAs ? { started_as: startedAs } : {}) } }
  await page.route('**/api/artifacts?*', route => route.fulfill({ json: { session: 'jf-idle', artifacts: [item] } }))
  await page.route('**/api/artifacts/seen*', route => route.fulfill({ status: 204 }))
  await page.route('**/sessions/jf-idle/artifacts/**', route => route.fulfill({ contentType: 'text/plain', body: 'You are setting up Access.' }))
}

test('a waiting handoff opens the start box filled in, and starts only when told to', async ({ page }) => {
  await page.setViewportSize({ width: 1280, height: 800 })
  const inbox = await mockInboxAPI(page)
  const api = await mockStartAPI(page)
  await mockHandoff(page)
  inbox.setSessions(list => list.map(item => item.name === 'jf-idle' ? { ...item, attention_flag: true, attention_kind: 'review', attention_reason: 'Handoff ready: Put docs behind Access', attention_at: '2026-08-18T12:40:00Z' } : item))
  await page.goto('/')
  await page.getByRole('list', { name: 'Needs you' }).getByRole('button', { name: 'Review handoff from Agy chat previews' }).click()
  const dialog = page.getByRole('dialog', { name: 'New session' })
  await expect(dialog).toContainText('Put docs behind Access')
  await expect(dialog.locator('#session-prompt')).toHaveValue('You are setting up Access.')
  await expect(dialog.locator('#session-project')).toHaveValue('scratch')
  await expect(dialog.locator('#session-model')).toHaveAttribute('title', 'openai/gpt')
  // A project without a worktree runs Pi only.
  await expect(dialog.locator('#session-agent')).toBeDisabled()
  expect(api.posted).toEqual([])
  // Everything can still be changed.
  await dialog.locator('#session-model').click()
  const picker = page.getByRole('dialog', { name: 'Choose a model' })
  // Escape leaves the start box and its choice alone.
  await page.keyboard.press('Escape')
  await expect(picker).toHaveCount(0)
  await expect(dialog.locator('#session-model')).toBeFocused()
  await dialog.locator('#session-model').click()
  await picker.getByRole('searchbox', { name: 'Search models' }).fill('mini')
  await picker.getByRole('radio', { name: 'GPT 5.5 Mini · OpenAI' }).check()
  // Only this model's effort levels are offered.
  const effort = picker.getByRole('combobox', { name: 'Thinking level' })
  await expect(effort.locator('option')).toHaveText(['Default (Medium)', 'Low', 'Medium', 'Extra high'])
  await effort.selectOption('xhigh')
  // A model without known levels does not inherit it unseen, and coming back
  // finds the choice again.
  await picker.getByRole('searchbox', { name: 'Search models' }).fill('gpt')
  await picker.getByRole('radio', { name: 'GPT · OpenAI', exact: true }).check()
  await expect(effort).toHaveCount(0)
  await picker.getByRole('button', { name: 'Use model' }).click()
  await expect(dialog.locator('#session-model')).not.toContainText('effort')
  await dialog.locator('#session-model').click()
  await picker.getByRole('searchbox', { name: 'Search models' }).fill('gpt')
  await picker.getByRole('radio', { name: 'GPT 5.5 Mini · OpenAI' }).check()
  await expect(effort).toHaveValue('')
  await effort.selectOption('xhigh')
  await picker.getByRole('radio', { name: 'GPT · OpenAI', exact: true }).check()
  await picker.getByRole('radio', { name: 'GPT 5.5 Mini · OpenAI' }).check()
  await expect(effort).toHaveValue('xhigh')
  await picker.getByRole('button', { name: 'Use model' }).click()
  await expect(dialog.locator('#session-model')).toContainText('GPT 5.5 Mini')
  await expect(dialog.locator('#session-model')).toContainText('Extra high effort')
  await dialog.getByRole('button', { name: 'start in background' }).click()
  await expect(dialog).toBeHidden()
  expect(api.posted).toEqual([{ prompt: 'You are setting up Access.', project: 'scratch', target: 'host', agent: 'pi', model: 'openai/gpt-5-5-mini', effort: 'xhigh', title: 'Put docs behind Access', handoff: { session: 'jf-idle', id: 'h1' } }])
  // The handoff's project does not become the default for the next session.
  expect(await page.evaluate(() => localStorage.getItem('devx_last_project'))).toBeNull()
})

for (const [label, width, extra] of [
  ['new', 390, {}],
  ['seen', 390, { attention_seen: true }],
  ['with services', 390, { attention_seen: true, routes: { ui: 'http://ui.localhost' } }],
  ['with services and logs on a small phone', 320, { attention_seen: true, routes: { ui: 'http://ui.localhost' }, gatepost: { logs_url: 'http://logs.localhost' } }],
]) {
  test(`a waiting handoff can be dismissed on a phone (${label})`, async ({ page }) => {
    await page.setViewportSize({ width, height: 844 })
    const inbox = await mockInboxAPI(page)
    inbox.setSessions(list => list.map(item => item.name === 'jf-idle' ? { ...item, attention_flag: true, attention_kind: 'review', attention_reason: 'Handoff ready: Put docs behind Access', attention_at: '2026-08-18T12:40:00Z', ...extra } : item))
    await page.goto('/')
    const row = page.getByRole('list', { name: 'Needs you' }).getByRole('listitem').filter({ hasText: 'Agy chat previews' })
    const dismiss = row.getByRole('button', { name: 'Dismiss Agy chat previews' })
    await dismiss.scrollIntoViewIfNeeded()
    if (process.env.DEVX_SHOTS) await page.screenshot({ path: `${process.env.DEVX_SHOTS}/handoff-dismiss-${label.replaceAll(' ', '-')}.png` })
    // Nothing may cover any part of the button, such as the row's own icons.
    for (const name of ['Snooze', 'Review handoff from', 'Dismiss']) {
      const button = row.getByRole('button', { name: `${name} Agy chat previews` }).filter({ visible: true })
      const reachable = await button.evaluate(el => {
        const { left, right, top, bottom } = el.getBoundingClientRect()
        return [left + 3, (left + right) / 2, right - 3].every(x => el.contains(document.elementFromPoint(x, (top + bottom) / 2)))
      })
      expect(reachable, `${name} is not covered`).toBe(true)
    }
    // The reason stays readable beside or above the buttons.
    expect((await row.getByTitle('Handoff ready: Put docs behind Access').boundingBox()).width).toBeGreaterThanOrEqual(90)
    await dismiss.click()
    await expect(dismiss).toHaveCount(0)
    expect(inbox.calls).toEqual(['POST dismiss jf-idle'])
  })
}

const uncovered = button => button.evaluate(el => {
  const { left, right, top, bottom } = el.getBoundingClientRect()
  return [left + 3, (left + right) / 2, right - 3].every(x => el.contains(document.elementFromPoint(x, (top + bottom) / 2)))
})
const crowded = { routes: { ui: 'http://ui.localhost' }, gatepost: { logs_url: 'http://logs.localhost' } }

test('the quota and keep buttons are not covered by the row icons on a small phone', async ({ page }) => {
  await page.setViewportSize({ width: 320, height: 844 })
  const inbox = await mockInboxAPI(page)
  const quota_resume_at = new Date(Date.now() + 2 * 3600_000).toISOString()
  inbox.setSessions(list => list.map(item => item.name === 'jf-idle' ? { ...item, ...crowded, quota_resume_at, auto_resume: true }
    : item.name === 'jf-shipped' ? { ...item, ...crowded, done_reason: 'PR merged', auto_done: true } : item))
  await page.goto('/')
  const off = page.getByRole('button', { name: "Don't continue Agy chat previews when its quota is back" })
  await off.scrollIntoViewIfNeeded()
  expect(await uncovered(off)).toBe(true)
  await page.getByRole('button', { name: /^Done/ }).click()
  const keep = page.getByRole('button', { name: 'Keep Usage widget' })
  await keep.scrollIntoViewIfNeeded()
  expect(await uncovered(keep)).toBe(true)
  await keep.click()
  await expect.poll(() => inbox.calls).toEqual(['POST keep jf-shipped'])
})

for (const view of ['Recent', 'Projects']) {
  test(`a long handoff title stays in its row, and only its text opens the session (${view})`, async ({ page }) => {
    await page.setViewportSize({ width: 1280, height: 800 })
    const inbox = await mockInboxAPI(page)
    const attention_reason = 'Handoff ready: ' + 'x'.repeat(120)
    inbox.setSessions(list => list.map(item => item.name === 'jf-idle' ? { ...item, ...crowded, attention_flag: true, attention_seen: true, attention_kind: 'review', attention_reason, attention_at: '2026-08-18T12:40:00Z' } : item))
    await page.goto('/')
    await page.getByRole('button', { name: view, exact: true }).click()
    const row = page.getByRole('listitem').filter({ has: page.getByRole('button', { name: 'Dismiss Agy chat previews' }) })
    await row.hover()
    const review = row.getByRole('button', { name: 'Review handoff from Agy chat previews' })
    const dismiss = row.getByRole('button', { name: 'Dismiss Agy chat previews' })
    if (process.env.DEVX_SHOTS) await page.screenshot({ path: `${process.env.DEVX_SHOTS}/handoff-hover-${view}.png` })
    expect(await uncovered(review)).toBe(true)
    expect(await uncovered(dismiss)).toBe(true)
    const [rowBox, reviewBox, dismissBox] = await Promise.all([row, review, dismiss].map(item => item.boundingBox()))
    expect(dismissBox.x + dismissBox.width).toBeLessThanOrEqual(rowBox.x + rowBox.width)
    // The gap between the buttons does nothing; the reason opens the session.
    await page.mouse.click((reviewBox.x + reviewBox.width + dismissBox.x) / 2, dismissBox.y + dismissBox.height / 2)
    await page.waitForTimeout(300) // time for a wrongly opened session to show
    await expect(page.locator('[role=listitem][aria-current=true]')).toHaveCount(0)
    expect(inbox.calls).toEqual([])
    await row.getByTitle(attention_reason).click()
    await expect(page.locator('[role=listitem][aria-current=true]')).toContainText('Agy chat previews')
    await expect.poll(() => inbox.calls).toContain('POST seen jf-idle')
  })
}

test('a model picker opened before the list arrives still selects the default model', async ({ page }) => {
  await page.setViewportSize({ width: 390, height: 844 })
  await mockInboxAPI(page)
  await mockStartAPI(page)
  await page.route('**/api/settings', route => route.fulfill({ json: agentSettings }))
  let arrive
  const held = new Promise(resolve => { arrive = resolve })
  await page.route('**/api/models', async route => {
    await held
    await route.fulfill({ json: { models: ['anthropic/claude-opus', 'openai/gpt'], default: 'openai/gpt', efforts: { 'openai/gpt': ['low', 'high'] }, default_efforts: { 'openai/gpt': 'high' } } })
  })
  await page.goto('/')
  await page.getByRole('button', { name: 'New session', exact: true }).click()
  await page.locator('#session-model').click()
  const picker = page.getByRole('dialog', { name: 'Choose a model' })
  await expect(picker).toContainText('Loading models')
  arrive()
  await expect(picker.getByRole('radio', { name: 'GPT · OpenAI' })).toBeChecked()
  await expect(picker.getByRole('combobox', { name: 'Thinking level' })).toBeVisible()
})

for (const [label, viewport] of [['desktop', { width: 1280, height: 800 }], ['phone', { width: 390, height: 844 }]]) {
  test(`an Antigravity session starts on a model of the agy account (${label})`, async ({ page }) => {
    await page.setViewportSize(viewport)
    const inbox = await mockInboxAPI(page)
    const api = await mockStartAPI(page)
    await mockHandoff(page, { project: 'devx' })
    await page.route('**/api/settings', route => route.fulfill({ json: { default_session_target: 'host', default_agent: 'pi', agents: [{ name: 'pi', label: 'Pi' }, { name: 'agy-chat', label: 'Antigravity Chat' }, { name: 'codex', label: 'Codex' }] } }))
    const names = { 'agy/gemini-4-neon-high': 'Gemini Neon (High)', 'agy/gemini-4-carbon-high': 'Gemini Carbon (High)', 'agy/claude-opus-5-5-high': 'Claude Opus 5.5 (High)', 'agy/claude-sonnet-5-5-low': 'Claude Sonnet 5.5 (Low)' }
    let listed = 0
    await page.route('**/api/models?agent=agy', route => route.fulfill({ json: listed++ ? { models: Object.keys(names), names, default: '' } : { models: [], names: {}, default: '', error: "Could not list Antigravity's models." } }))
    inbox.setSessions(list => list.map(item => item.name === 'jf-idle' ? { ...item, attention_flag: true, attention_kind: 'review', attention_reason: 'Handoff ready: Put docs behind Access', attention_at: '2026-08-18T12:40:00Z' } : item))
    await page.goto('/')
    await page.getByRole('list', { name: 'Needs you' }).getByRole('button', { name: 'Review handoff from Agy chat previews' }).click()
    const dialog = page.getByRole('dialog', { name: 'New session' })
    const model = dialog.locator('#session-model')
    await expect(model).toHaveAttribute('title', 'openai/gpt')
    // Pi's choice does not carry over to Antigravity, and is kept for Pi.
    await dialog.locator('#session-agent').selectOption('agy-chat')
    await expect(model).toContainText("Antigravity's default")
    // A failed listing is tried again when the picker opens.
    await expect.poll(() => listed).toBe(1)
    await model.click()
    const picker = page.getByRole('dialog', { name: 'Choose a model' })
    await expect(picker.getByRole('radio')).toHaveCount(4)
    await expect(picker).not.toContainText('Pi provider')
    await picker.getByRole('radio', { name: 'Claude Opus 5.5 (High) · Antigravity' }).check()
    if (process.env.DEVX_SHOTS) await page.screenshot({ path: `${process.env.DEVX_SHOTS}/agy-model-picker-${label}.png` })
    await picker.getByRole('button', { name: 'Use model' }).click()
    await expect(model).toContainText('Claude Opus 5.5 (High)')
    // A container session cannot use it, and the box says so.
    await dialog.locator('#session-advanced').click()
    await dialog.getByRole('radio', { name: 'docker' }).check()
    await expect(model).toHaveCount(0)
    await expect(dialog).toContainText('Claude Opus 5.5 (High) will not be used')
    await dialog.getByRole('radio', { name: 'host', exact: true }).check()
    await dialog.locator('#session-agent').selectOption('codex')
    await expect(model).toHaveCount(0)
    await dialog.locator('#session-agent').selectOption('pi')
    await expect(model).toHaveAttribute('title', 'openai/gpt')
    await dialog.locator('#session-agent').selectOption('agy-chat')
    await dialog.getByRole('button', { name: 'start in background' }).click()
    await expect(dialog).toBeHidden()
    expect(api.posted).toHaveLength(1)
    expect(api.posted[0]).toMatchObject({ agent: 'agy-chat', model: 'agy/claude-opus-5-5-high' })
  })

  test(`a handoff can be started again from its artifact (${label})`, async ({ page }) => {
    await page.setViewportSize(viewport)
    await mockInboxAPI(page)
    await mockStartAPI(page)
    await mockHandoff(page, { startedAs: ['docs-access'] })
    await page.goto('/')
    await page.getByRole('button', { name: /^Agy chat previews/ }).click()
    await page.getByTitle('Terminal — jf-idle').waitFor({ state: 'attached' })
    await page.evaluate(() => window.dispatchEvent(new CustomEvent('devx:toggleArtifacts')))
    await page.getByRole('button', { name: 'Select Put docs behind Access' }).click()
    const bar = page.getByRole('group', { name: 'Handoff' })
    await expect(bar).toContainText('started as docs-access')
    await bar.getByRole('button', { name: 'start again' }).click()
    const dialog = page.getByRole('dialog', { name: 'New session' })
    await expect(dialog).toBeVisible()
    await expect(dialog.locator('#session-prompt')).toHaveValue('You are setting up Access.')
    // From a full-screen artifact too, the box must be the thing on top.
    await page.keyboard.press('Escape')
    await expect(dialog).toBeHidden()
    if (label === 'desktop') {
      await page.getByTitle('use full browser window').click()
      await page.getByRole('group', { name: 'Handoff' }).getByRole('button', { name: 'start again' }).last().click()
      await expect(dialog.locator('#session-prompt')).toBeFocused()
      const box = await dialog.locator('#session-prompt').boundingBox()
      expect(await page.evaluate(([x, y]) => document.elementFromPoint(x, y)?.id, [box.x + 20, box.y + 20])).toBe('session-prompt')
    }
  })
}

test('a handoff for a project that is gone says so instead of running somewhere else', async ({ page }) => {
  await page.setViewportSize({ width: 1280, height: 800 })
  const inbox = await mockInboxAPI(page)
  const api = await mockStartAPI(page)
  await mockHandoff(page, { project: 'removed' })
  inbox.setSessions(list => list.map(item => item.name === 'jf-idle' ? { ...item, attention_flag: true, attention_kind: 'review', attention_reason: 'Handoff ready: Put docs behind Access', attention_at: '2026-08-18T12:40:00Z' } : item))
  await page.goto('/')
  await page.getByRole('button', { name: 'Review handoff from Agy chat previews' }).click()
  const dialog = page.getByRole('dialog')
  await expect(dialog.getByRole('alert')).toContainText('removed')
  await dialog.getByRole('button', { name: 'start', exact: true }).click()
  await expect(dialog).toBeVisible()
  expect(api.posted).toEqual([])
})

test('the project follows one named in the prompt until you pick one yourself', async ({ page }) => {
  await page.addInitScript(() => localStorage.setItem('devx_last_project', 'nibit'))
  const dialog = await openNewSession(page)
  const project = dialog.locator('#session-project'), prompt = dialog.locator('#session-prompt')
  await expect(project).toHaveValue('nibit')
  await prompt.fill('Fix the ToneClone billing page')
  await expect(project).toHaveValue('toneclone')
  await expect(dialog).toContainText('Picked from your prompt')
  // Two projects named: no guess, back to the usual one.
  await prompt.fill('Compare ToneClone with the agent library')
  await expect(project).toHaveValue('nibit')
  await expect(dialog).not.toContainText('Picked from your prompt')
  // Your own pick wins from then on.
  await project.click()
  await page.getByRole('option', { name: 'devx' }).click()
  await prompt.fill('Fix the ToneClone billing page')
  await expect(project).toHaveValue('devx')
})

test('a model picks the project when the prompt names several, also for a quick start', async ({ page }) => {
  await page.addInitScript(() => localStorage.setItem('devx_last_project', 'nibit'))
  const dialog = await openNewSession(page)
  await page.route('**/api/settings', route => route.fulfill({ json: { ...agentSettings, project_guess_enabled: true } }))
  const asked = []
  await page.route('**/api/projects/guess', async route => {
    asked.push(route.request().postDataJSON().prompt)
    if (asked.length === 1) return route.fulfill({ json: { project: 'toneclone' } })
    await new Promise(resolve => setTimeout(resolve, 500))
    return route.fulfill({ json: { project: 'tc-cache' } })
  })
  const api = await mockStartAPI(page)
  // Opened again, now with the setting on.
  await page.keyboard.press('Escape')
  await expect(dialog).toBeHidden()
  await page.keyboard.press('Control+Shift+C')
  const project = dialog.locator('#session-project'), prompt = dialog.locator('#session-prompt')
  await expect(project).toHaveValue('nibit')
  await prompt.fill('In ToneClone, do what the agent library does')
  await page.waitForTimeout(600) // a short pause in typing does not ask
  expect(asked).toEqual([])
  // Going on to another field asks without waiting for the idle time.
  await dialog.locator('#session-model').focus()
  await expect(project).toHaveValue('toneclone', { timeout: 700 })
  await expect(dialog).toContainText('Picked from your prompt')
  // A single name needs no model.
  await prompt.fill('Fix the agent library')
  await expect(project).toHaveValue('agent-library')
  await page.waitForTimeout(1800) // longer than the idle time that asks
  expect(asked).toEqual(['In ToneClone, do what the agent library does'])
  // The answer for the first prompt is not used for a new one.
  await prompt.fill('Make the voices sound right')
  await expect(project).toHaveValue('nibit')
  // Started at once: it waits for the answer, and the words stay as they were.
  await prompt.press('Enter')
  await expect(dialog).toContainText('picking project...')
  await expect(prompt).not.toBeEditable()
  await expect(dialog).toBeHidden()
  expect(asked).toHaveLength(2)
  expect(api.posted).toHaveLength(1)
  expect(api.posted[0]).toMatchObject({ prompt: 'Make the voices sound right', project: 'tc-cache' })
})

test('a guess never changes the project under an open list, and cancel does not ask', async ({ page }) => {
  await page.addInitScript(() => localStorage.setItem('devx_last_project', 'nibit'))
  const dialog = await openNewSession(page)
  await page.route('**/api/settings', route => route.fulfill({ json: { ...agentSettings, project_guess_enabled: true } }))
  let asked = 0
  await page.route('**/api/projects/guess', route => { asked++; return route.fulfill({ json: { project: 'toneclone' } }) })
  await page.keyboard.press('Escape')
  await expect(dialog).toBeHidden()
  await page.keyboard.press('Control+Shift+C')
  const project = dialog.locator('#session-project'), prompt = dialog.locator('#session-prompt')
  await expect(project).toHaveValue('nibit')
  await prompt.fill('Make the voices sound right')
  const answered = page.waitForResponse('**/api/projects/guess')
  await project.click()
  await answered
  await page.waitForTimeout(200)
  await expect(project).toHaveAttribute('placeholder', 'nibit')
  await expect(dialog).not.toContainText('Picked from your prompt')
  await page.keyboard.press('Escape')
  await expect(project).toHaveValue('toneclone')
  await expect(dialog).toContainText('Picked from your prompt')
  expect(asked).toBe(1)
  await prompt.fill('Something else entirely')
  await dialog.getByRole('button', { name: 'cancel' }).click()
  await expect(dialog).toBeHidden()
  await page.waitForTimeout(1800)
  expect(asked).toBe(1)
})

test('Pinned folds away, says what is happening inside, and stays folded after a reload', async ({ page }) => {
  await page.setViewportSize({ width: 1280, height: 800 })
  const api = await mockInboxAPI(page)
  // Pinned: one idle, one working, one with a new artifact.
  api.setSessions(list => list.map(item => ['jf-idle', 'a-ramble', 'jf-report'].includes(item.name) ? { ...item, pinned: true } : item))
  await page.goto('/')
  const header = page.getByRole('button', { name: /^Pinned/ })
  const list = page.getByRole('list', { name: 'Pinned' })
  await expect(header).toHaveAttribute('aria-expanded', 'true')
  await expect(list.getByRole('listitem')).toHaveCount(3)

  await header.click()
  await expect(header).toHaveAttribute('aria-expanded', 'false')
  await expect(list).toHaveCount(0)
  await expect(header).toContainText('3')
  await expect(header).toContainText('1 working')
  await expect(header).toContainText('1 new')
  await page.reload()
  await expect(header).toHaveAttribute('aria-expanded', 'false')
  await expect(list).toHaveCount(0)

  // A search still finds pinned sessions.
  await page.getByLabel('filter sessions').fill('Agy chat')
  await expect(list).toContainText('Agy chat previews')
  await page.getByLabel('filter sessions').fill('')
  await expect(list).toHaveCount(0)

  await header.click()
  await expect(list.getByRole('listitem')).toHaveCount(3)
})

test('a guessed project brings its own agent and target, and leaves a Pi-only one', async ({ page }) => {
  await page.addInitScript(() => localStorage.setItem('devx_last_project', 'scratch'))
  await mockSessionAPI(page)
  const api = await mockStartAPI(page)
  await page.route('**/api/settings', route => route.fulfill({ json: agentSettings }))
  await page.route('**/api/projects', route => route.fulfill({ json: { projects: ['nibit', 'scratch', 'toneclone'], targets: { scratch: 'host', toneclone: 'docker' }, agents: { scratch: 'pi', toneclone: 'codex' }, no_worktree: ['scratch'] } }))
  await page.goto('/')
  await expect(page.getByRole('listitem')).toHaveCount(2)
  await page.keyboard.press('Control+Shift+C')
  const dialog = page.getByRole('dialog'), agent = dialog.locator('#session-agent')
  await expect(dialog.locator('#session-project')).toHaveValue('scratch')
  await expect(agent).toBeDisabled()
  await dialog.locator('#session-prompt').fill('Fix the ToneClone billing page')
  await expect(dialog.locator('#session-project')).toHaveValue('toneclone')
  await expect(agent).toBeEnabled()
  await expect(agent).toHaveValue('codex')
  await expect(dialog.locator('#session-advanced')).toContainText('docker')
  await dialog.getByRole('button', { name: 'start in background' }).click()
  await expect(dialog).toBeHidden()
  expect(api.posted).toEqual([{ prompt: 'Fix the ToneClone billing page', project: 'toneclone', target: 'docker', agent: 'codex' }])
})

test('Enter on a button in the start box presses that button, and confirming a project keeps it', async ({ page }) => {
  await page.addInitScript(() => localStorage.setItem('devx_last_project', 'nibit'))
  const dialog = await openNewSession(page)
  const api = await mockStartAPI(page)
  await dialog.locator('#session-prompt').fill('Fix the login page')
  await dialog.locator('#session-model').focus()
  await page.keyboard.press('Enter')
  await expect(page.getByRole('dialog', { name: 'Choose a model' })).toBeVisible()
  await page.keyboard.press('Escape')
  await dialog.locator('#session-advanced').focus()
  await page.keyboard.press('Enter')
  await expect(dialog.locator('#session-name')).toBeVisible()
  expect(api.posted).toEqual([])
  // Picking the project already shown is still a choice.
  await dialog.locator('#session-project').click()
  await page.getByRole('option', { name: 'nibit' }).click()
  await dialog.locator('#session-prompt').fill('Port the ToneClone fix')
  await expect(dialog.locator('#session-project')).toHaveValue('nibit')
})

const longError = `The agent could not be started: ${'/Users/someone/Library/Python/3.11/lib/python/site-packages/tmuxp/workspace/builder.py '.repeat(40)}`
const expectToFitTheSidebar = async banner => {
  const size = await banner.evaluate(el => ({ scroll: el.scrollWidth, client: el.clientWidth, height: el.offsetHeight }))
  expect(size.scroll).toBeLessThanOrEqual(size.client)
  expect(size.height).toBeLessThanOrEqual(160)
}

test('a long notice stays inside the sidebar and does not fill it', async ({ page }) => {
  const dialog = await openNewSession(page)
  await mockStartAPI(page, { firstPrompt: 'failed', message: longError })
  await dialog.locator('#session-prompt').fill('Fix the login redirect')
  await dialog.getByRole('button', { name: 'start in background' }).click()
  const notice = page.getByTestId('sidebar-notice')
  await expect(notice).toContainText('The agent could not be started')
  await expectToFitTheSidebar(notice)
})

test('a long error stays inside the sidebar and keeps its buttons in reach', async ({ page }) => {
  await mockSessionAPI(page)
  await page.route('**/api/sessions', route => route.fulfill({ status: 500, json: { error: longError } }))
  await page.goto('/')
  const banner = page.getByRole('alert').filter({ hasText: 'The agent could not be started' })
  await expect(banner).toBeVisible()
  await expectToFitTheSidebar(banner)
  await expect(banner.getByRole('button', { name: 'Retry' })).toBeInViewport()
})

test('the keyboard scrolls a long error instead of moving through the sessions', async ({ page }) => {
  await mockSessionAPI(page)
  await page.route('**/api/sessions', route => route.fulfill({ status: 500, json: { error: longError } }))
  await page.goto('/')
  const text = page.getByRole('alert').locator('[data-banner-scroll]')
  await expect(text).toHaveAttribute('tabindex', '0')
  await text.focus()
  await page.keyboard.press('ArrowDown')
  await expect.poll(() => text.evaluate(el => el.scrollTop)).toBeGreaterThan(0)
})

test('an error that fits is not a stop for the Tab key', async ({ page }) => {
  await mockSessionAPI(page)
  await page.route('**/api/sessions', route => route.fulfill({ status: 500, json: { error: 'could not read sessions' } }))
  await page.goto('/')
  const text = page.getByRole('alert').locator('[data-banner-scroll]')
  await expect(text).toHaveText('could not read sessions')
  await expect(text).not.toHaveAttribute('tabindex')
})

test('a prompt handed back and then confirmed late leaves the composer again', async ({ page }) => {
  await page.clock.install()
  const dialog = await openNewSession(page)
  await mockStartAPI(page)
  let state = 'starting'
  await page.route('**/api/sessions/start-status*', route => route.fulfill({ json: { name: 'fix-login-redirect', state, message: '' } }))
  await dialog.locator('#session-prompt').fill('Fix the login redirect')
  await dialog.getByRole('button', { name: 'start', exact: true }).click()
  await expect(dialog).toBeHidden()
  const composer = page.getByRole('textbox', { name: 'terminal input composer' }).filter({ visible: true })
  // Past the point where the page stops waiting and hands the prompt back.
  await expect(async () => {
    await page.clock.runFor(10_000)
    await expect(composer).toHaveValue('Fix the login redirect', { timeout: 200 })
  }).toPass({ timeout: 25_000 })
  await expect(page.getByText('this may already have been sent')).toBeVisible()
  state = 'sent'
  await expect(async () => {
    await page.clock.runFor(10_000)
    await expect(composer).toHaveValue('', { timeout: 200 })
  }).toPass({ timeout: 15_000 })
  await expect(page.getByText('this may already have been sent')).toHaveCount(0)
})

test('a failed start and its prompt survive a reload until retried or discarded', async ({ page }) => {
  const dialog = await openNewSession(page)
  await mockStartAPI(page, { create: 'fail' })
  await dialog.locator('#session-prompt').fill('Fix the login redirect')
  await dialog.getByRole('button', { name: 'start in background' }).click()
  const starting = page.getByRole('list', { name: 'Starting' })
  await expect(starting.getByRole('alert')).toHaveText("project 'alpha' not found")
  await page.reload()
  await expect(starting.getByRole('listitem')).toHaveCount(1)
  await expect(starting.getByRole('alert')).toHaveText("project 'alpha' not found")
  await starting.getByRole('button', { name: 'edit and retry' }).click()
  await expect(page.getByRole('dialog').locator('#session-prompt')).toHaveValue('Fix the login redirect')
  await page.keyboard.press('Escape')
  await starting.getByRole('button', { name: /^Discard/ }).click()
  await expect(starting).toHaveCount(0)
  await page.reload()
  await expect(page.getByRole('list', { name: 'Recent' })).toBeVisible()
  await expect(starting).toHaveCount(0)
})
