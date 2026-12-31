import { test, expect } from '@playwright/test'

const sessionFixtures = [
  { name: 'alpha', display_name: 'Alpha', project_alias: 'alpha', branch: 'main', pinned: false, activity_at: '2026-09-04T12:00:00Z', last_opened_at: '2026-09-04T12:00:00Z', target_type: 'host', status: { priority: 5, color: 'green', badges: [] }, stale: {}, ports: {}, routes: {} },
]

function usageFixture(overrides = {}) {
  return {
    state: 'ok',
    message: '',
    updated_at: '2026-09-04T16:31:53Z',
    providers: [
      {
        id: 'claude-main',
        provider: 'claude',
        label: 'Claude',
        state: 'ok',
        error: '',
        source: 'openusage',
        observed_at: '2026-09-04T16:31:23Z',
        primary: { key: 'session', label: '5h', remaining: 0.56, resets_at: '2026-09-04T20:50:00Z', period_seconds: 18000 },
        windows: [
          { key: 'session', label: '5-hour window', scope: 'account', remaining: 0.56, resets_at: '2026-09-04T20:50:00Z', period_seconds: 18000 },
          { key: 'weekly', label: 'Weekly', scope: 'account', remaining: 0.15, resets_at: '2026-09-04T16:59:59Z', period_seconds: 604800 },
          { key: 'model:fable:weekly', label: 'Fable', scope: 'model', remaining: 0.45, resets_at: '2026-09-07T16:59:59Z', period_seconds: 604800, reset_inferred: true },
        ],
      },
      {
        id: 'codex-main',
        provider: 'codex',
        label: 'Codex',
        state: 'ok',
        error: '',
        source: 'native',
        observed_at: '2026-09-04T16:31:23Z',
        primary: { key: 'weekly', label: 'wk', remaining: 0, resets_at: '2026-09-07T03:03:02Z', period_seconds: 604800 },
        windows: [
          { key: 'weekly', label: 'Weekly', scope: 'account', remaining: 0, resets_at: '2026-09-07T03:03:02Z', period_seconds: 604800 },
          { key: 'model:spark:short', label: 'Spark', scope: 'model', remaining: 0.55, resets_at: '2026-09-04T19:36:00Z', period_seconds: 18000 },
        ],
      },
    ],
    ...overrides,
  }
}

// The header pill sits after the facts strip, either directly (muted marker)
// or inside its horizontally scrollable wrapper (meters).
function headerPill(page, prefix) {
  return page.locator(`[aria-label="Session facts"] ~ button[aria-label^="${prefix}"], [aria-label="Session facts"] ~ * button[aria-label^="${prefix}"]`)
}

async function mockBaseAPI(page, { usageEnabled = true, usage = usageFixture(), dashboardURL = 'http://127.0.0.1:7436' } = {}) {
  let currentUsage = usage
  let refreshCalls = 0
  await page.addInitScript(() => localStorage.setItem('devx_authed', '1'))
  await page.route('**/api/sessions', route => {
    if (route.request().method() !== 'GET') return route.continue()
    return route.fulfill({ json: { sessions: sessionFixtures, stale_summary: { total: 1, clean: 0, needs_review: 0, broken: 0 } } })
  })
  await page.route('**/api/asks/pending', route => route.fulfill({ json: { requests: [] } }))
  await page.route('**/api/settings', route => route.fulfill({
    json: { artifact_trigger_key: 'Ctrl+Space', default_session_target: 'host', usage_enabled: usageEnabled, usage_dashboard_url: dashboardURL },
  }))
  await page.route('**/api/usage', route => {
    if (route.request().method() !== 'GET') return route.continue()
    return route.fulfill({ json: currentUsage })
  })
  await page.route('**/api/usage/refresh', async route => {
    refreshCalls++
    await route.fulfill({ json: currentUsage })
  })
  await page.route('**/api/events', route => route.abort())

  // Terminal-view plumbing needed to reach the mobile ☰ menu without a real
  // backend: the iframe target and the calls Terminal.svelte fires on open.
  await page.route('**/api/windows*', route => route.fulfill({ json: { windows: [] } }))
  await page.route('**/api/active-pane*', route => route.fulfill({ json: { pane: null } }))
  await page.route('**/api/terminal/activity-receipt', route => route.fulfill({ json: { receipt: 'test-receipt' } }))
  await page.route('**/api/sessions/activity', route => route.fulfill({ status: 204 }))
  await page.route('**/api/refresh*', route => route.fulfill({ status: 200, json: {} }))
  await page.route('**/api/terminal/prewarm', route => route.fulfill({ json: { ready: false } }))
  // Matches the ttyd iframe target only (leading slash), never the SPA's own
  // /src/lib/terminal/*.svelte module imports.
  await page.route(/^https?:\/\/[^/]+\/terminal\//, route => route.fulfill({ contentType: 'text/html', body: '<html><body></body></html>' }))

  return {
    refreshCalls: () => refreshCalls,
    setUsage: (next) => { currentUsage = next },
  }
}

test.describe('provider usage widget — desktop (1280px)', () => {
  test.use({ viewport: { width: 1280, height: 720 } })

  // Usage lives in the session header, which only exists once a session is
  // open, so every case here opens one first.
  async function openSession(page) {
    await page.getByRole('button', { name: /^Alpha/ }).click()
    await page.locator('[aria-label="Session facts"]').waitFor()
  }

  test('the modal lists all windows including model-scoped pools', async ({ page }) => {
    await mockBaseAPI(page)
    await page.goto('/')
    await openSession(page)

    await page.getByRole('button', { name: /^Provider usage:/ }).click()
    const modal = page.getByRole('dialog', { name: 'Provider usage details' })
    await expect(modal).toBeVisible()

    const claudeSection = page.getByRole('region', { name: 'Claude usage' })
    await expect(claudeSection).toContainText('5-hour window')
    await expect(claudeSection).toContainText('Weekly')
    await expect(claudeSection).toContainText('Fable') // model-scoped window
    await expect(claudeSection).toContainText('reset inferred')

    const codexSection = page.getByRole('region', { name: 'Codex usage' })
    await expect(codexSection).toContainText('Spark') // model-scoped window

    // Escape is handled on the dialog, which only sees events bubbling from its
    // own descendants, so dispatch the key from inside it. Targeting the dialog
    // rather than page.keyboard avoids depending on OS window focus, which is
    // not guaranteed under Playwright's parallel workers.
    await modal.press('Escape')
    await expect(modal).toBeHidden()
  })

  test('refresh applies the returned snapshot even while SSE is disconnected', async ({ page }) => {
    const state = await mockBaseAPI(page)
    await page.goto('/')
    await openSession(page)

    await page.getByRole('button', { name: /^Provider usage:/ }).click()
    const claudeSection = page.getByRole('region', { name: 'Claude usage' })
    await expect(claudeSection).toContainText('56%')

    // The events route is aborted by mockBaseAPI, so the only way the UI can
    // see this changed value is by applying POST /refresh's response payload.
    const refreshed = usageFixture({ updated_at: '2026-09-04T16:32:53Z' })
    refreshed.providers[0] = {
      ...refreshed.providers[0],
      primary: { ...refreshed.providers[0].primary, remaining: 0.23 },
      windows: refreshed.providers[0].windows.map((w, i) => i === 0 ? { ...w, remaining: 0.23 } : w),
    }
    state.setUsage(refreshed)

    const [request] = await Promise.all([
      page.waitForRequest(req => req.url().includes('/api/usage/refresh') && req.method() === 'POST'),
      page.getByRole('button', { name: 'Refresh provider usage' }).click(),
    ])
    expect(request.method()).toBe('POST')
    expect(state.refreshCalls()).toBe(1)
    await expect(claudeSection).toContainText('23%')
  })

  test('a provider error is reported in the header and detailed in the modal', async ({ page }) => {
    const usage = usageFixture()
    usage.providers[1] = {
      ...usage.providers[1],
      state: 'error',
      error: 'no usage snapshot',
      primary: null,
      windows: [],
    }
    await mockBaseAPI(page, { usage })
    await page.goto('/')
    await openSession(page)

    // The row has no space for an error string, so the failing provider is
    // dropped from the meters and the modal carries the message.
    const pill = page.getByRole('button', { name: /^Provider usage:/ })
    await expect(pill).toContainText('claude')
    await expect(pill).toContainText('56%')
    await expect(pill).not.toContainText('codex')

    await pill.click()
    const dialog = page.getByRole('dialog', { name: 'Provider usage details' })
    await expect(dialog.getByText('no usage snapshot')).toBeVisible()
    await expect(page.getByRole('button', { name: 'Refresh provider usage' })).toBeEnabled()
  })

  test('the u hotkey opens the modal from the session list', async ({ page }) => {
    await mockBaseAPI(page)
    await page.goto('/')
    await page.getByRole('button', { name: /^Alpha/ }).waitFor()

    await page.keyboard.press('u')
    await expect(page.getByRole('dialog', { name: 'Provider usage details' })).toBeVisible()
  })

  test('the session list no longer carries a usage strip', async ({ page }) => {
    await mockBaseAPI(page)
    await page.goto('/')
    await page.getByRole('button', { name: /^Alpha/ }).waitFor()

    // With no session open there is no header, so nothing renders usage; the
    // sidebar space belongs to the session list.
    await expect(page.getByRole('button', { name: /^Provider usage:/ })).toHaveCount(0)
    await expect(page.getByText('usage · redline not running')).toHaveCount(0)
  })
})

test.describe('provider usage summary in the session header — desktop (1440px)', () => {
  test.use({ viewport: { width: 1440, height: 900 } })

  // The header only exists once a session is open, so each case opens one.
  async function openSession(page) {
    await page.getByRole('button', { name: /^Alpha/ }).click()
    await page.locator('[aria-label="Session facts"]').waitFor()
  }

  test('the header pill shows each provider between the facts and the Status toggle', async ({ page }) => {
    await mockBaseAPI(page)
    await page.goto('/')
    await openSession(page)

    // The pill is the sibling of the facts strip, i.e. the open space between
    // the session facts and the Status toggle.
    const pill = headerPill(page, 'Provider usage:')
    await expect(pill).toBeVisible()
    await expect(pill).toHaveAccessibleName('Provider usage: Claude 56% remaining, 5h window; Codex 0% remaining, weekly window')
    await expect(pill).toContainText('claude')
    await expect(pill).toContainText('56%')
    await expect(pill).toContainText('5h')
    await expect(pill).toContainText('codex')
    await expect(pill).toContainText('0%')
    await expect(pill).toContainText('wk')

    // ok tone (56% >= 35%) on claude, danger tone (0% < 15%) on codex — a
    // stable data-tone contract, not a Tailwind class-name assertion.
    await expect(pill.locator('[data-tone="ok"]')).toHaveCount(1)
    await expect(pill.locator('[data-tone="danger"]')).toHaveCount(1)
  })

  test('many accounts render as compact gauges without overflowing the header', async ({ page }) => {
    const base = usageFixture().providers[0]
    const names = ['Joe', 'Katie', 'Jon', 'Steve', 'Frank', 'Console', 'jfox85', 'Crouton', 'Main', 'Extra']
    const usage = usageFixture({
      providers: names.map((name, i) => ({
        ...base,
        id: `claude-${i}`,
        account_label: name,
        primary: { ...base.primary, remaining: i / 10 },
      })),
    })
    await mockBaseAPI(page, { usage })
    await page.goto('/')
    await openSession(page)

    const pill = headerPill(page, 'Provider usage:')
    await expect(pill).toBeVisible()
    await expect(pill.locator('[data-gauge]')).toHaveCount(names.length)
    await expect(pill).toContainText('Katie')
    await expect(pill).toHaveAccessibleName(/Claude · Katie 10% remaining, 5h window/)

    // The Status toggle must stay fully inside the viewport.
    const status = page.getByRole('button', { name: /Status/ })
    await expect(status).toBeVisible()
    const box = await status.boundingBox()
    expect(box.x + box.width).toBeLessThanOrEqual(1440)
    const docWidth = await page.evaluate(() => document.documentElement.scrollWidth)
    expect(docWidth).toBeLessThanOrEqual(1440)

    await pill.click()
    await expect(page.getByRole('region', { name: 'Claude · Katie usage' })).toBeVisible()
  })

  test('at the narrowest desktop width the facts strip keeps room and overflow is signalled', async ({ page }) => {
    await page.setViewportSize({ width: 1024, height: 720 })
    const base = usageFixture().providers[0]
    const usage = usageFixture({
      providers: Array.from({ length: 11 }, (_, i) => ({
        ...base,
        id: `claude-${i}`,
        account_label: `Account ${i}`,
        primary: { ...base.primary, remaining: i === 0 ? 0 : 0.5 },
      })),
    })
    await mockBaseAPI(page, { usage })
    await page.goto('/')
    await openSession(page)

    // The facts strip keeps its reserved quarter of the header row.
    const factsStrip = page.locator('[aria-label="Session facts"]')
    const facts = await factsStrip.boundingBox()
    const row = await factsStrip.locator('..').boundingBox()
    expect(facts.width).toBeGreaterThanOrEqual(row.width * 0.25 - 1)

    const status = await page.getByRole('button', { name: /Status/ }).boundingBox()
    expect(status.x + status.width).toBeLessThanOrEqual(1024)

    // 11 gauges cannot fit here, so the strip scrolls and fades its edge.
    const scroller = page.locator('.usage-scroll')
    await expect(scroller).toHaveAttribute('data-overflowing', 'true')
    await expect(scroller).toHaveAttribute('data-fade', 'right')

    // The facts strip is squeezed to its 25% minimum here, so it overflows too:
    // it must fade out instead of drawing a scrollbar that eats its row height.
    await expect(factsStrip).toHaveAttribute('data-fade', 'right')
    const factsBars = await factsStrip.evaluate(el => ({
      horizontal: el.offsetHeight - el.clientHeight,
    }))
    expect(factsBars.horizontal).toBe(0)

    // A 0% account draws no arc (a round linecap would otherwise leave a dot).
    await expect(page.locator('[data-gauge]').first().locator('circle').nth(1)).toHaveAttribute('opacity', '0')

    // Keyboard focus gets a visible inset ring despite the clipping scroller.
    // Real focus races the terminal iframe for focus, so force the
    // :focus-visible pseudo-state via CDP and check the ring renders.
    const pill = headerPill(page, 'Provider usage:')
    expect(await pill.evaluate(el => getComputedStyle(el).boxShadow)).toBe('none')
    await pill.evaluate(el => el.setAttribute('data-test-focus', ''))
    const cdp = await page.context().newCDPSession(page)
    await cdp.send('DOM.enable')
    await cdp.send('CSS.enable')
    const { root } = await cdp.send('DOM.getDocument', { depth: -1 })
    const { nodeId } = await cdp.send('DOM.querySelector', { nodeId: root.nodeId, selector: '[data-test-focus]' })
    await cdp.send('CSS.forcePseudoState', { nodeId, forcedPseudoClasses: ['focus', 'focus-visible'] })
    await expect.poll(() => pill.evaluate(el => getComputedStyle(el).boxShadow)).not.toBe('none')
  })

  test('clicking the header pill opens the detail modal', async ({ page }) => {
    await mockBaseAPI(page)
    await page.goto('/')
    await openSession(page)

    await headerPill(page, 'Provider usage:').click()
    await expect(page.getByRole('dialog', { name: 'Provider usage details' })).toBeVisible()
  })

  test('the header pill degrades to a muted marker when Redline is unavailable', async ({ page }) => {
    await mockBaseAPI(page, {
      usage: { state: 'unavailable', message: 'Redline is not running on this host', updated_at: '', providers: [] },
    })
    await page.goto('/')
    await openSession(page)

    const pill = headerPill(page, 'Provider usage')
    await expect(pill).toContainText('n/a')
  })

  test('the modal links to the configured Redline dashboard instead of a hard-coded port', async ({ page }) => {
    await mockBaseAPI(page, { dashboardURL: 'http://127.0.0.1:9001' })
    await page.goto('/')
    await openSession(page)

    await page.getByRole('button', { name: /^Provider usage:/ }).click()
    await expect(page.getByRole('link', { name: 'open redline dashboard' })).toHaveAttribute('href', 'http://127.0.0.1:9001')
  })

  test('the modal omits the dashboard link when settings provide no client-reachable URL', async ({ page }) => {
    await mockBaseAPI(page, { dashboardURL: '' })
    await page.goto('/')
    await openSession(page)

    await page.getByRole('button', { name: /^Provider usage:/ }).click()
    await expect(page.getByRole('link', { name: 'open redline dashboard' })).toHaveCount(0)
  })

  test('the session status panel owns focus on open so the first Escape closes it', async ({ page }) => {
    await mockBaseAPI(page)
    await page.goto('/')
    await openSession(page)

    await page.getByRole('button', { name: 'Status' }).click()
    const panel = page.getByRole('dialog', { name: 'Session status details' })
    await expect(panel).toBeVisible()
    await page.keyboard.press('Escape')
    await expect(panel).toBeHidden()
  })

  test('the header pill is not mounted when usage is disabled', async ({ page }) => {
    await mockBaseAPI(page, { usageEnabled: false })
    await page.goto('/')
    await openSession(page)

    await expect(headerPill(page, 'Provider usage')).toHaveCount(0)
  })
})

test.describe('provider usage widget — mobile (390px)', () => {
  test.use({ viewport: { width: 390, height: 844 } })

  test('the sessions view is free of usage chrome', async ({ page }) => {
    await mockBaseAPI(page)
    await page.goto('/')
    await page.getByRole('button', { name: /^Alpha/ }).waitFor()

    // v2: usage reaches mobile through the actions menu only, so the list keeps
    // its vertical space. The session header (and its pill) is desktop-only.
    await expect(page.getByRole('button', { name: /^Provider usage:/ })).toHaveCount(0)
  })

  test('mobile menu → Provider usage opens the modal from the terminal view', async ({ page }) => {
    await mockBaseAPI(page)
    await page.goto('/')

    await page.getByRole('button', { name: /^Alpha/ }).click()
    const menuButton = page.getByRole('button', { name: 'Session actions' })
    await expect(menuButton).toBeVisible()

    await menuButton.click()
    await page.getByRole('menuitem', { name: 'Provider usage' }).click()

    await expect(page.getByRole('dialog', { name: 'Provider usage details' })).toBeVisible()
  })
})
