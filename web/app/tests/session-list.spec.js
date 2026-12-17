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
  await expect(page.getByText('● Pinned', { exact: true })).toBeVisible()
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
  await expect(page.getByText('● Pinned', { exact: true })).toBeVisible()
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
  const name = dialog.locator('#session-name')
  await expect(name).toBeFocused()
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
  for (let i = 0; i < 6; i++) {
    await page.keyboard.press('Tab')
    forward.push(await page.evaluate(() => {
      const a = document.activeElement
      return a.closest('[role="dialog"]') ? (a.id || a.value || a.textContent.trim()) : `OUTSIDE:${a.tagName}`
    }))
  }
  expect(forward).toEqual(['session-project', 'host', 'cancel', '[ create ]', '×', 'session-name'])

  await page.keyboard.press('Shift+Tab')
  await expect(dialog.getByRole('button', { name: '×' })).toBeFocused()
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
  await expect(dialog.locator('#session-name')).toBeFocused()
  await expect(dialog.locator('#session-project')).toBeEnabled()
  await expect(dialog.locator('#session-agent')).toBeVisible()
  return dialog
}

test('new session agent row: tab order, side-by-side toggle and Alt+digit hotkeys', async ({ page }) => {
  const dialog = await openNewSession(page)
  const order = []
  for (let i = 0; i < 7; i++) {
    await page.keyboard.press('Tab')
    // The project list opens on focus; Tab must still move on.
    order.push(await page.evaluate(() => { const a = document.activeElement; return a.id || a.value || a.textContent.trim() }))
  }
  // Pi has no prompt-free mode, so the toggle is disabled and skipped.
  expect(order).toEqual(['session-project', 'host', 'session-agent', 'cancel', '[ create ]', '×', 'session-name'])

  // Side by side: the toggle sits on the same row as the agent select.
  const selectBox = await dialog.locator('#session-agent').boundingBox()
  const toggleBox = await dialog.locator('#session-agent-yolo').boundingBox()
  expect(Math.abs((selectBox.y + selectBox.height / 2) - (toggleBox.y + toggleBox.height / 2))).toBeLessThan(6)
  expect(toggleBox.x).toBeGreaterThan(selectBox.x + selectBox.width - 1)

  // Alt+2 picks the second agent from anywhere in the dialog (focus is on the name field).
  await page.keyboard.press('Alt+2')
  await expect(dialog.locator('#session-agent')).toHaveValue('agy')
  await expect(dialog.locator('#session-agent-yolo')).toBeEnabled()
  await page.keyboard.press('Alt+3')
  await expect(dialog.locator('#session-agent')).toHaveValue('codex')
  await page.keyboard.press('Alt+9') // no 9th agent: unchanged
  await expect(dialog.locator('#session-agent')).toHaveValue('codex')

  // With a prompt-free agent selected, the toggle joins the tab order.
  await dialog.locator('#session-agent').focus()
  await page.keyboard.press('Tab')
  await expect(dialog.locator('#session-agent-yolo')).toBeFocused()
  await page.keyboard.press('Space')
  await expect(dialog.locator('#session-agent-yolo')).toBeChecked()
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
