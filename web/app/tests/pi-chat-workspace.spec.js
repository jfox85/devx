import { test, expect } from '@playwright/test'

const binding = { instance: 'launch-1', session_id: 'pi-1', pane_id: '%1', window_id: '@1' }
const snapshot = { ...binding, revision: 1, state: 'idle', model: 'devx-faux/faux-1', messages: [
  { id: 'u1', role: 'user', text: 'A message from the terminal' },
  { id: 'a1', role: 'assistant', text: 'The same conversation in Chat.' },
] }

async function setup(page, { available = true, conversation = snapshot } = {}) {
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
    if (url.pathname === '/api/pi-chat') json = available && url.searchParams.get('window') === '0' ? { available: true, binding, snapshot: conversation } : { available: false }
    if (url.pathname === '/api/pi-chat/events') return route.fulfill({ contentType: 'text/event-stream', body: 'event: snapshot\ndata: ' + JSON.stringify(conversation) + '\n\n' })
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

test('mobile chat uses readable prose while code and long output remain contained', async ({ page }, testInfo) => {
  const prose = 'A calmer reading experience, with room for the answer to breathe.'
  const conversation = { ...snapshot, model: 'anthropic-cli/claude-opus-5-5', messages: [
    { id: 'u1', role: 'user', text: 'Can you make this easier to read on my phone?' },
    { id: 'a1', role: 'assistant', text: '## A little more breathing room\n\n' + prose + '\n\nYour conversation stays with the same Pi session. **Terminal is always one tap away.**' },
    { id: 't1', role: 'tool', name: 'read', text: 'Reviewed the mobile chat components.' },
    { id: 'a2', role: 'assistant', text: 'Code keeps its own space:\n\n' + String.fromCharCode(96).repeat(3) + 'js\nconst conversation = ' + JSON.stringify('shared history '.repeat(20)) + '\n' + String.fromCharCode(96).repeat(3) },
  ] }
  // Deterministic live presentation fixture; actual transport is covered by
  // TestPiChatRealPiE2E. Keep the visual capture out of reconnect races.
  await page.addInitScript(data => {
    window.EventSource = class {
      constructor() { this.closed = false }
      addEventListener(type, callback) {
        if (type === 'snapshot') setTimeout(() => { if (!this.closed) callback({ data: JSON.stringify(data) }) }, 0)
      }
      close() { this.closed = true }
    }
  }, conversation)
  await setup(page, { conversation })
  const paragraph = page.getByText(prose, { exact: true })
  await expect(paragraph).toBeVisible()
  await expect(page.getByLabel('Message Pi')).toBeVisible()
  await page.getByRole('log').evaluate(el => { el.scrollTop = 0 })
  const capture = process.env.DEVX_PI_CHAT_CAPTURE
  if (capture) await page.screenshot({ path: capture })
  else await page.screenshot({ path: testInfo.outputPath('mobile-chat.png') })
  const typography = await paragraph.evaluate(el => {
    const style = getComputedStyle(el)
    return { font: style.fontFamily, size: parseFloat(style.fontSize), line: parseFloat(style.lineHeight), gap: parseFloat(style.marginBottom) }
  })
  expect(typography.font).not.toMatch(/monospace|Menlo|Monaco|Consolas/i)
  expect(typography.size).toBeGreaterThanOrEqual(16)
  expect(typography.line / typography.size).toBeGreaterThanOrEqual(1.5)
  expect(typography.gap).toBeGreaterThanOrEqual(12)
  const code = page.getByRole('log').locator('pre code').first()
  await expect(code).toBeAttached()
  expect(await code.evaluate(el => getComputedStyle(el).fontFamily)).toMatch(/monospace|Menlo|Monaco|Consolas/i)
  expect(await page.evaluate(() => document.documentElement.scrollWidth > innerWidth)).toBe(false)
  const send = page.getByRole('button', { name: 'Send', exact: true })
  expect((await send.boundingBox()).height).toBeGreaterThanOrEqual(44)
  // Larger prose and an unbroken code line must remain usable on a small
  // phone as well as a wider reading surface.
  for (const width of [320, 768]) {
    await page.setViewportSize({ width, height: 844 })
    expect(await page.evaluate(() => document.documentElement.scrollWidth > innerWidth)).toBe(false)
    expect(await page.getByLabel('Message Pi').evaluate(el => parseFloat(getComputedStyle(el).fontSize))).toBeGreaterThanOrEqual(16)
    expect((await send.boundingBox()).height).toBeGreaterThanOrEqual(44)
  }
})

function stableConversationEvents(page, conversation) {
  return page.addInitScript(data => {
    window.EventSource = class {
      constructor() { this.closed = false }
      addEventListener(type, callback) {
        if (type === 'snapshot') setTimeout(() => { if (!this.closed) callback({ data: JSON.stringify(data) }) }, 0)
      }
      close() { this.closed = true }
    }
  }, conversation)
}

const rawUserMessage = '# Raw user\n\nKeep **literal markup**, `inline code`, and exact spacing.\n'
const rawPiResponse = '## A clear response\n\n**Keep Markdown** and [the link](https://example.com).\n\n```js\nconst answer = "' + 'an-unbroken-code-line-'.repeat(40) + '"\n```\n\nFinal paragraph.\n'
const messagePolishSnapshot = {
  ...snapshot,
  state: 'running', run_id: 'message-polish-run', activity: 'writing',
  messages: [
    { id: 'legacy-user', role: 'user', text: 'Legacy message without a timestamp' },
    { id: 'dated-user', role: 'user', text: rawUserMessage, timestamp: '2026-11-26T22:03:04.000Z' },
    { id: 'dated-response', role: 'assistant', text: rawPiResponse, timestamp: '2026-11-26T22:03:05.000Z' },
    { id: 'bad-date', role: 'assistant', text: 'Older history with an invalid timestamp', timestamp: 'not-a-date' },
    { id: 'streaming-response', role: 'assistant', text: 'Partial output while the response is streaming', timestamp: '2026-11-26T22:03:06.000Z', streaming: true },
  ],
}

test('message footers copy exact raw text and preserve actual timestamps across reload', async ({ page, context }) => {
  await context.grantPermissions(['clipboard-read', 'clipboard-write'])
  await stableConversationEvents(page, messagePolishSnapshot)
  await setup(page, { conversation: messagePolishSnapshot })
  const user = page.getByRole('article', { name: 'Your message', exact: true }).filter({ hasText: 'Raw user' })
  const response = page.getByRole('article', { name: 'Pi response', exact: true }).filter({ hasText: 'A clear response' })
  await expect(user).toBeVisible()
  await user.getByRole('button', { name: 'Copy message', exact: true }).click()
  expect(await page.evaluate(() => navigator.clipboard.readText())).toBe(rawUserMessage)
  await response.getByRole('button', { name: 'Copy response', exact: true }).click()
  expect(await page.evaluate(() => navigator.clipboard.readText())).toBe(rawPiResponse)
  await expect(user.locator('time')).toHaveAttribute('datetime', '2026-11-26T22:03:04.000Z')
  await expect(response.locator('time')).toHaveAttribute('datetime', '2026-11-26T22:03:05.000Z')
  await expect(page.getByRole('article', { name: 'Your message', exact: true }).filter({ hasText: 'Legacy message' }).locator('time')).toHaveCount(0)
  await expect(page.getByRole('article', { name: 'Pi response', exact: true }).filter({ hasText: 'invalid timestamp' }).locator('time')).toHaveCount(0)
  const partial = page.getByRole('article', { name: 'Pi response', exact: true }).filter({ hasText: 'Partial output' })
  await expect(partial.getByRole('button', { name: 'Copy response', exact: true })).toHaveCount(0)
  await expect(partial.getByLabel('Streaming response')).toBeAttached()
  await expect(partial.locator('[class*="animate-pulse"], [class*="animate-blink"]')).toHaveCount(0)
  await page.reload()
  await page.getByRole('button', { name: /^Chat test/ }).click()
  await expect(user.locator('time')).toHaveAttribute('datetime', '2026-11-26T22:03:04.000Z')
  await expect(response.locator('time')).toHaveAttribute('datetime', '2026-11-26T22:03:05.000Z')
  for (const width of [320, 390, 768]) {
    await page.setViewportSize({ width, height: 844 })
    expect(await page.evaluate(() => document.documentElement.scrollWidth > innerWidth)).toBe(false)
    const copy = response.getByRole('button', { name: 'Copy response', exact: true })
    expect((await copy.boundingBox()).height).toBeGreaterThanOrEqual(44)
  }
})

test('clipboard denial gives actionable feedback and leaves the message readable', async ({ page }) => {
  await page.addInitScript(() => {
    Object.defineProperty(navigator, 'clipboard', {
      configurable: true,
      value: { writeText: async () => { throw new DOMException('Clipboard permission denied', 'NotAllowedError') } },
    })
  })
  await stableConversationEvents(page, messagePolishSnapshot)
  await setup(page, { conversation: messagePolishSnapshot })
  const response = page.getByRole('article', { name: 'Pi response', exact: true }).filter({ hasText: 'A clear response' })
  const copy = response.getByRole('button', { name: 'Copy response', exact: true })
  await copy.click()
  await expect(response.getByRole('alert')).toContainText(/copy|clipboard/i)
  await expect(copy).not.toHaveText('Copied')
  await expect(response.getByText('Final paragraph.', { exact: true })).toBeVisible()
  for (const width of [320, 390, 768]) {
    await page.setViewportSize({ width, height: 844 })
    expect(await page.evaluate(() => document.documentElement.scrollWidth > innerWidth)).toBe(false)
  }
})
