import { captureEvidence } from './evidence.js'
import { test, expect } from '@playwright/test'

const binding = { instance: 'launch-1', session_id: 'pi-1', pane_id: '%1', window_id: '@1' }
const long = name => Array.from({ length: 40 }, (_, i) => `${name} paragraph ${i + 1}.`).join('\n\n')

async function open(page, { agent, messages }) {
  const conversation = { ...binding, revision: 1, state: 'idle', model: 'devx-faux/faux-1', messages, ...(agent ? { agent } : {}) }
  await page.addInitScript(data => {
    localStorage.setItem('devx_authed', '1')
    window.EventSource = class {
      constructor() { this.closed = false }
      addEventListener(type, callback) {
        if (type !== 'snapshot') return
        window.emitSnapshot = next => { if (!this.closed) callback({ data: JSON.stringify(next) }) }
        setTimeout(() => { if (!this.closed) callback({ data: JSON.stringify(data) }) }, 0)
      }
      close() { this.closed = true }
    }
  }, conversation)
  await page.route('**/api/**', route => {
    const path = new URL(route.request().url()).pathname
    let json = {}
    if (path === '/api/sessions') json = { sessions: [{ name: 'chat-test', display_name: 'Chat test', project_alias: 'devx', branch: 'main', target_type: 'host', status: { priority: 5, color: 'green', badges: [] }, stale: {}, ports: {}, routes: {} }] }
    if (path === '/api/asks/pending') json = { requests: [] }
    if (path === '/api/settings') json = { usage_enabled: false }
    if (path === '/api/windows') json = { windows: [{ index: 0, name: 'agent', active: true }] }
    if (path === '/api/pi-chat') json = { available: true, binding, snapshot: conversation }
    if (path.includes('artifacts')) json = { artifacts: [] }
    return route.fulfill({ json })
  })
  await page.goto('/')
  await page.getByRole('button', { name: /^Chat test/ }).click()
}

test.use({ viewport: { width: 320, height: 700 } })

for (const [agent, label] of [[undefined, 'Pi'], ['agy', 'Antigravity']]) {
  test(`${label} chat jumps to the top of the last response`, async ({ page }, testInfo) => {
    await open(page, { agent, messages: [
      { id: 'u1', role: 'user', text: 'First question' },
      { id: 'a1', role: 'assistant', text: long('Earlier') },
      { id: 'u2', role: 'user', text: 'Second question' },
      { id: 'a2', role: 'assistant', text: long('Final') },
      { id: 't1', role: 'tool', name: 'read', text: 'Trailing tool output' },
    ] })
    const log = page.getByRole('log')
    const response = page.locator('[data-message-id="a2"]')
    await expect(response).toHaveAttribute('aria-label', `${label} response`)
    const jump = page.getByRole('button', { name: 'Last response', exact: true })
    const latest = page.getByRole('button', { name: 'Jump to latest', exact: true })
    await expect(jump).toBeVisible()
    await expect(latest).toHaveCount(0)
    await captureEvidence(page, { path: testInfo.outputPath('at-bottom.png') })
    const resting = await jump.boundingBox()

    // Partway up, both buttons fit side by side on a narrow phone.
    await log.evaluate(el => { el.scrollTop -= 300 })
    await expect(latest).toBeVisible()
    const [a, b] = [await jump.boundingBox(), await latest.boundingBox()]
    expect(a.x).toBeGreaterThanOrEqual(0)
    expect(Math.abs(a.x - resting.x)).toBeLessThan(1)
    expect(a.x + a.width).toBeLessThanOrEqual(b.x)
    expect(b.x + b.width).toBeLessThanOrEqual(320)
    await captureEvidence(page, { path: testInfo.outputPath('both-buttons.png') })

    await jump.click()
    await expect(page.getByText('Final paragraph 1.', { exact: true })).toBeInViewport()
    const offset = await response.evaluate(el => el.getBoundingClientRect().top - el.closest('[role="log"]').getBoundingClientRect().top)
    expect(offset).toBeGreaterThanOrEqual(0)
    expect(offset).toBeLessThan(40)
    await expect(jump).toHaveCount(0)
    await expect(response).toBeFocused()
    await captureEvidence(page, { path: testInfo.outputPath('after-jump.png') })

    await latest.click()
    await expect(jump).toBeVisible()
    await expect(latest).toHaveCount(0)
    await expect(log).toBeFocused()

    await log.evaluate(el => { el.scrollTop = 0 })
    await expect(jump).toHaveCount(0)
    await expect(latest).toBeVisible()
  })
}

test('jumping while a response streams is not undone by the next update', async ({ page }) => {
  const user = { id: 'u1', role: 'user', text: 'Question' }
  await open(page, { messages: [user] })
  await expect(page.getByText('Question', { exact: true })).toBeVisible()
  let revision = 1
  const stream = count => page.evaluate(next => window.emitSnapshot(next), {
    ...binding, revision: ++revision, state: 'running', run_id: 'run-1', model: 'devx-faux/faux-1',
    messages: [user, { id: 'a1', role: 'assistant', streaming: true, text: Array.from({ length: count }, (_, i) => `Streamed ${i + 1}.`).join('\n\n') }],
  })
  const jump = page.getByRole('button', { name: 'Last response', exact: true })
  // Grow one paragraph at a time to click as soon as the button appears.
  let count = 0
  while (count < 40 && !(await jump.isVisible())) {
    await stream(++count)
    await expect(page.getByText(`Streamed ${count}.`, { exact: true })).toBeInViewport()
    await page.waitForTimeout(50)
  }
  await jump.click()
  await expect(page.getByRole('button', { name: 'Jump to latest', exact: true })).toBeVisible()
  await stream(count + 10)
  await expect(page.getByText(`Streamed ${count + 10}.`, { exact: true })).toBeAttached()
  await page.waitForTimeout(100)
  await expect(page.getByText('Streamed 1.', { exact: true })).toBeInViewport()
})

test('button follows layout changes that do not scroll', async ({ page }) => {
  await open(page, { messages: [
    { id: 'u1', role: 'user', text: 'Question' },
    { id: 't1', role: 'tool', name: 'read', text: Array.from({ length: 40 }, (_, i) => `Output line ${i + 1}`).join('\n') },
    { id: 'a1', role: 'assistant', text: long('Answer') },
  ] })
  const log = page.getByRole('log')
  const jump = page.getByRole('button', { name: 'Last response', exact: true })
  await expect(jump).toBeVisible()
  // Hide just the first 50px of the response, then open the tool group above
  // it: the response moves down without a scroll event or a message update.
  await log.evaluate(el => {
    el.style.overflowAnchor = 'none'
    const top = el.querySelector('[data-message-id="a1"]').getBoundingClientRect().top
    el.scrollTop += top - el.getBoundingClientRect().top + 50
  })
  await page.waitForTimeout(100)
  await expect(jump).toBeVisible()
  await log.evaluate(el => { el.querySelector('[data-message-id="t1"]').closest('details').open = true })
  await expect(jump).toHaveCount(0)
})

test('no jump button when the last response already fits', async ({ page }) => {
  await open(page, { messages: [
    { id: 'u1', role: 'user', text: long('Question') },
    { id: 'a1', role: 'assistant', text: 'Short answer.' },
  ] })
  await expect(page.getByText('Short answer.', { exact: true })).toBeInViewport()
  await page.waitForTimeout(200)
  await expect(page.getByRole('button', { name: 'Last response', exact: true })).toHaveCount(0)
})
