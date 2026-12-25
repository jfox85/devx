import { captureEvidence } from './evidence.js'
import { test, expect } from '@playwright/test'

const plan = {
  path: '/code/alpha', branch: 'fix-login', default_branch: 'main', save: ['debug.log', 'src/new.js'], unpushed: 0,
  kept: [{ path: '.env.local', reason: 'looks like environment variables or secrets', ignore: '/.env.local' }], in_use: 'node', token: 't1',
}

async function open(page) {
  const posts = { tidy: [], start: [] }
  await page.addInitScript(() => localStorage.setItem('devx_authed', '1'))
  await page.route('**/api/**', route => route.fulfill({ json: {} }))
  await page.route('**/api/sessions', route => route.fulfill({ json: { sessions: [], stale_summary: { total: 0, clean: 0, needs_review: 0, broken: 0 } } }))
  await page.route('**/api/asks/pending', route => route.fulfill({ json: { requests: [] } }))
  await page.route('**/api/settings', route => route.fulfill({ json: { artifact_trigger_key: 'Ctrl+Space', default_session_target: 'host', usage_enabled: false } }))
  await page.route('**/api/projects', route => route.fulfill({ json: { projects: ['alpha'], targets: {} } }))
  await page.route('**/api/projects/tidy*', route => {
    if (route.request().method() === 'GET') return route.fulfill({ json: { needed: true, plan } })
    posts.tidy.push(route.request().postDataJSON())
    if (posts.tidy.length === 1) return route.fulfill({ status: 409, json: { error: 'nothing was changed: the folder changed since the preview' } })
    return route.fulfill({ json: { branches: ['rescue/2026-12-23'], warnings: [], review_prompt: 'Sort this out.', review_name: 'rescue/2026-12-23' } })
  })
  await page.route('**/api/sessions/start', route => {
    posts.start.push(route.request().postDataJSON())
    return route.fulfill({ status: 202, json: { name: 'rescue/2026-12-23', display_name: 'Sort this out', status: 'creating' } })
  })
  await page.route('**/api/sessions/create-status*', route => route.fulfill({ status: 202, json: { status: 'creating', messages: [] } }))
  await page.goto('/')
  await page.keyboard.press('Control+Shift+C')
  return posts
}

for (const width of [1280, 390]) {
  test(`a messy folder can be tidied and reviewed without losing the typed prompt (${width}px)`, async ({ page }, info) => {
    await page.setViewportSize({ width, height: 800 })
    const posts = await open(page)
    if (!await page.getByRole('dialog', { name: 'New session' }).isVisible()) await page.keyboard.press('Control+Shift+C')
    const box = page.getByRole('dialog', { name: 'New session' })
    await box.locator('#session-prompt').fill('Something else')
    await expect(box).toContainText('The main folder is on fix-login, has 2 leftover files.')
    await captureEvidence(page, { path: info.outputPath(`hint-${width}.png`) })
    await box.getByRole('button', { name: 'Tidy…' }).click()

    const panel = page.getByRole('dialog', { name: 'Tidy project folder' })
    await expect(panel).toContainText('debug.log')
    await expect(panel).toContainText('.env.local')
    const go = panel.getByRole('button', { name: 'Tidy folder' })
    await expect(go).toBeDisabled()
    await panel.getByLabel('Tidy anyway').check()
    await panel.getByLabel(/Hide this local config file/).check()
    await captureEvidence(page, { path: info.outputPath(`preview-${width}.png`) })
    await go.click()
    await expect(panel.getByRole('alert')).toContainText('the folder changed since the preview')
    await panel.getByLabel('Tidy anyway').check()
    await go.click()
    await expect(panel).toContainText('rescue/2026-12-23')
    await captureEvidence(page, { path: info.outputPath(`done-${width}.png`) })
    expect(posts.tidy[1]).toEqual({ project: 'alpha', token: 't1', in_use_ok: true, ignore_kept: true })

    await panel.getByRole('button', { name: 'Review with agent' }).click()
    await expect(panel).toBeHidden()
    expect(posts.start).toEqual([{ prompt: 'Sort this out.', project: 'alpha', name: 'rescue/2026-12-23' }])
    await expect(box.locator('#session-prompt')).toHaveValue('Something else')
    await expect(box).toContainText('Review started as its own session: “Sort this out”')
  })
}

test('with nothing typed, the review opens by itself', async ({ page }) => {
  await open(page)
  await page.route('**/api/sessions/create-status*', route => route.fulfill({ json: { name: 'rescue/2026-12-23', display_name: 'Sort this out' } }))
  await page.getByRole('button', { name: 'Tidy…' }).click()
  const panel = page.getByRole('dialog', { name: 'Tidy project folder' })
  for (let i = 0; i < 2; i++) { // the first attempt is refused by the mock
    await panel.getByLabel('Tidy anyway').check()
    await panel.getByRole('button', { name: 'Tidy folder' }).click()
    if (i === 0) await expect(panel.getByRole('alert')).toBeVisible()
  }
  await expect(page.getByText('select a session')).toBeVisible()
  await panel.getByRole('button', { name: 'Review with agent' }).click()
  await expect(page.getByRole('dialog', { name: 'New session' })).toBeHidden()
  await expect(page.getByText('select a session')).toBeHidden()
})

test('Escape closes only the tidy panel', async ({ page }) => {
  await open(page)
  await page.getByRole('button', { name: 'Tidy…' }).click()
  await page.keyboard.press('Escape')
  await expect(page.getByRole('dialog', { name: 'Tidy project folder' })).toBeHidden()
  await expect(page.getByRole('dialog', { name: 'New session' })).toBeVisible()
})
