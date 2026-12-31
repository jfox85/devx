import { test, expect } from '@playwright/test'

// Send and go to next: after answering one session, open the next that needs you.
const base = { branch: 'main', pinned: false, target_type: 'host', stale: {}, ports: {}, routes: {}, status: { priority: 5, color: 'green', badges: [], tmux_status: 'detached' } }
const waiting = (name, title, hour, extra = {}) => ({
  ...base, name, display_name: title, project_alias: 'devx', activity_at: `2026-09-04T${hour}:00:00Z`,
  attention_flag: true, attention_kind: 'question', attention_reason: `${title}?`, attention_at: `2026-09-04T${hour}:30:00Z`, ...extra,
})
const quiet = { ...base, name: 'quiet', display_name: 'Quiet one', project_alias: 'devx', activity_at: '2026-09-04T08:00:00Z' }

const binding = { instance: 'launch-1', session_id: 'pi-1', pane_id: '%1', window_id: '@1' }
const baseChatSnapshot = { ...binding, revision: 1, state: 'idle', model: 'devx-faux/faux-1', capabilities: { queue: true }, messages: [{ id: 'a1', role: 'assistant', text: 'Which one?' }] }
const chatSnapshot = baseChatSnapshot

async function mockAPI(page, sessions, { chatFor = null, sendStatus = 200, holdSend = null, chatState = 'idle' } = {}) {
  const sent = []
  const chatPosts = []
  const chatSnapshot = { ...baseChatSnapshot, state: chatState }
  await page.addInitScript(() => localStorage.setItem('devx_authed', '1'))
  if (chatFor) {
    await page.addInitScript(data => {
      window.EventSource = class {
        constructor() { this.closed = false }
        addEventListener(type, callback) { if (type === 'snapshot') setTimeout(() => { if (!this.closed) callback({ data: JSON.stringify(data) }) }, 0) }
        close() { this.closed = true }
      }
    }, chatSnapshot)
  }
  await page.route('**/api/**', route => {
    const url = new URL(route.request().url())
    const method = route.request().method()
    let json = {}
    if (url.pathname === '/api/sessions') json = { sessions, stale_summary: { total: sessions.length, clean: 0, needs_review: 0, broken: 0 } }
    if (url.pathname === '/api/asks/pending') json = { requests: [] }
    if (url.pathname === '/api/settings') json = { artifact_trigger_key: 'Ctrl+Space', default_session_target: 'host', usage_enabled: false }
    if (url.pathname === '/api/sessions/seen') json = { still_flagged: true }
    if (url.pathname === '/api/windows') json = { windows: chatFor && url.searchParams.get('name') === chatFor ? [{ index: 0, name: 'pi', active: true }] : [] }
    if (url.pathname === '/api/pi-chat') json = chatFor && url.searchParams.get('name') === chatFor ? { available: true, binding, snapshot: chatSnapshot } : { available: false }
    if (url.pathname === '/api/pi-chat/commands' && method === 'POST') { chatPosts.push(route.request().postDataJSON()); json = { state: 'accepted' } }
    if (url.pathname === '/api/pi-chat/events') return route.fulfill({ contentType: 'text/event-stream', body: 'event: snapshot\ndata: ' + JSON.stringify(chatSnapshot) + '\n\n' })
    if (url.pathname === '/api/events') return route.abort()
    if (url.pathname.includes('artifacts')) json = { artifacts: [] }
    if (url.pathname === '/api/terminal/activity-receipt') json = { receipt: 'fixture-receipt' }
    if (url.pathname === '/api/terminal/prewarm') json = { ready: false }
    if (url.pathname === '/api/terminal/send-input') {
      sent.push(route.request().postDataJSON())
      // A slow link: the send answers only when the test says so.
      if (holdSend) return holdSend.promise.then(() => route.fulfill({ json: {} }))
      if (sendStatus !== 200) return route.fulfill({ status: sendStatus, json: { error: 'tmux is not running' } })
    }
    return route.fulfill({ json })
  })
  await page.route(/^https?:\/\/[^/]+\/terminal\//, route => route.fulfill({ contentType: 'text/html', body: '<html><body></body></html>' }))
  return { sent, chatPosts }
}

const row = (page, title) => page.getByRole('listitem').filter({ hasText: title })
const composer = page => page.getByLabel('terminal input composer').and(page.locator(':visible'))

test.describe('send and go to next — desktop', () => {
  test.use({ viewport: { width: 1280, height: 800 } })

  test('Alt+Enter sends the prompt and opens the next session that needs you', async ({ page }) => {
    const api = await mockAPI(page, [waiting('alpha', 'Alpha', '12'), waiting('beta', 'Beta', '11'), waiting('gamma', 'Gamma', '10'), quiet])
    await page.goto('/')
    await page.getByRole('button', { name: /^Alpha/ }).click()
    await page.keyboard.press('Control+k')
    await composer(page).fill('use the second option')
    // The composer says where Alt+Enter will take you.
    const sendNext = page.getByRole('button', { name: 'Send, then open Beta' })
    await expect(sendNext).toBeVisible()
    await composer(page).press('Alt+Enter')
    await expect(row(page, 'Beta')).toHaveAttribute('aria-current', 'true')
    expect(api.sent).toEqual([expect.objectContaining({ session: 'alpha', text: 'use the second option', submit: true })])
    // The same from the button, in the session it moved to.
    await page.keyboard.press('Control+k')
    await composer(page).fill('yes')
    await page.getByRole('button', { name: 'Send, then open Gamma' }).click()
    await expect(row(page, 'Gamma')).toHaveAttribute('aria-current', 'true')
    expect(api.sent.map(body => body.session)).toEqual(['alpha', 'beta'])
  })

  test('with nothing else waiting there is no send-and-next, and Alt+Enter just sends', async ({ page }) => {
    const api = await mockAPI(page, [waiting('alpha', 'Alpha', '12'), quiet])
    await page.goto('/')
    await page.getByRole('button', { name: /^Alpha/ }).click()
    await page.keyboard.press('Control+k')
    await composer(page).fill('go ahead')
    await expect(page.getByRole('button', { name: /^Send, then open/ })).toHaveCount(0)
    await composer(page).press('Alt+Enter')
    await expect.poll(() => api.sent.length).toBe(1)
    await expect(row(page, 'Alpha')).toHaveAttribute('aria-current', 'true')
    await expect(page.locator('[aria-live="polite"]').filter({ hasText: 'Nothing else needs you' })).toHaveCount(1)
  })

  test('moving on says where it went', async ({ page }) => {
    await mockAPI(page, [waiting('alpha', 'Alpha', '12'), waiting('beta', 'Beta', '11')])
    await page.goto('/')
    await page.getByRole('button', { name: /^Alpha/ }).click()
    await page.keyboard.press('Control+k')
    await composer(page).fill('yes')
    await composer(page).press('Alt+Enter')
    await expect(row(page, 'Beta')).toHaveAttribute('aria-current', 'true')
    await expect(page.locator('[aria-live="polite"]').filter({ hasText: 'Sent. Opened Beta.' })).toHaveCount(1)
  })

  test('a slow send does not pull you out of a session you opened meanwhile', async ({ page }) => {
    let release
    const holdSend = { promise: new Promise(resolve => { release = resolve }) }
    await mockAPI(page, [waiting('alpha', 'Alpha', '12'), waiting('beta', 'Beta', '11'), waiting('gamma', 'Gamma', '10')], { holdSend })
    await page.goto('/')
    await page.getByRole('button', { name: /^Alpha/ }).click()
    await page.keyboard.press('Control+k')
    await composer(page).fill('use the second option')
    await composer(page).press('Alt+Enter')
    // While the send is in flight the owner opens Gamma themselves.
    await page.getByRole('button', { name: /^Gamma/ }).click()
    await expect(row(page, 'Gamma')).toHaveAttribute('aria-current', 'true')
    release()
    await page.waitForResponse(response => response.url().includes('/api/terminal/send-input'))
    // Gamma stays open; nothing jumps to the session after it.
    await page.waitForTimeout(300)
    await expect(row(page, 'Gamma')).toHaveAttribute('aria-current', 'true')
  })

  test('from the middle of the list it opens the session the button names', async ({ page }) => {
    await mockAPI(page, [waiting('alpha', 'Alpha', '12'), waiting('beta', 'Beta', '11'), waiting('gamma', 'Gamma', '10'), quiet])
    await page.goto('/')
    await page.getByRole('button', { name: /^Beta/ }).click()
    await page.keyboard.press('Control+k')
    await composer(page).fill('go on')
    await page.getByRole('button', { name: 'Send, then open Gamma' }).click()
    await expect(row(page, 'Gamma')).toHaveAttribute('aria-current', 'true')
    // Beta is answered, so the last one wraps round to Alpha.
    await page.keyboard.press('Control+k')
    await composer(page).fill('go on')
    await page.getByRole('button', { name: 'Send, then open Alpha' }).click()
    await expect(row(page, 'Alpha')).toHaveAttribute('aria-current', 'true')
  })

  test('next does not lead back to the session you just answered', async ({ page }) => {
    // Alpha and Beta both wait. Their flags stay set until the next poll.
    await mockAPI(page, [waiting('alpha', 'Alpha', '12'), waiting('beta', 'Beta', '11')])
    await page.goto('/')
    await page.getByRole('button', { name: /^Alpha/ }).click()
    await page.keyboard.press('Control+k')
    await composer(page).fill('yes')
    await composer(page).press('Alt+Enter')
    await expect(row(page, 'Beta')).toHaveAttribute('aria-current', 'true')
    // In Beta, Alpha was just answered: it is not offered as next.
    await page.keyboard.press('Control+k')
    await composer(page).fill('no')
    await expect(page.getByRole('button', { name: /^Send, then open/ })).toHaveCount(0)
    await composer(page).press('Alt+Enter')
    await expect(row(page, 'Beta')).toHaveAttribute('aria-current', 'true')
    await expect(page.locator('[aria-live="polite"]').filter({ hasText: 'Nothing else needs you' })).toHaveCount(1)
  })

  test('a send that fails keeps you where you are with your text', async ({ page }) => {
    await mockAPI(page, [waiting('alpha', 'Alpha', '12'), waiting('beta', 'Beta', '11')], { sendStatus: 500 })
    await page.goto('/')
    await page.getByRole('button', { name: /^Alpha/ }).click()
    await page.keyboard.press('Control+k')
    await composer(page).fill('use the second option')
    await composer(page).press('Alt+Enter')
    await expect(page.getByText('tmux is not running')).toBeVisible()
    await expect(composer(page)).toHaveValue('use the second option')
    await expect(row(page, 'Alpha')).toHaveAttribute('aria-current', 'true')
  })

  test('in Pi chat, Alt+Enter sends the message and opens the next session', async ({ page }) => {
    const api = await mockAPI(page, [waiting('alpha', 'Alpha', '12'), waiting('beta', 'Beta', '11')], { chatFor: 'alpha' })
    await page.goto('/')
    await page.getByRole('button', { name: /^Alpha/ }).click()
    const input = page.getByRole('combobox', { name: 'Message Pi', exact: true })
    await expect(input).toBeVisible()
    await input.fill('the second one')
    await expect(page.getByRole('button', { name: 'Send, then open Beta' })).toBeVisible()
    await input.press('Alt+Enter')
    await expect(row(page, 'Beta')).toHaveAttribute('aria-current', 'true')
    expect(api.chatPosts.map(post => [post.action, post.text])).toEqual([['send', 'the second one']])
  })

  test('in Pi chat with nothing else waiting, Alt+Enter sends and stays', async ({ page }) => {
    const api = await mockAPI(page, [waiting('alpha', 'Alpha', '12'), quiet], { chatFor: 'alpha' })
    await page.goto('/')
    await page.getByRole('button', { name: /^Alpha/ }).click()
    const input = page.getByRole('combobox', { name: 'Message Pi', exact: true })
    await expect(input).toBeVisible()
    await input.fill('go ahead')
    await input.press('Alt+Enter')
    await expect.poll(() => api.chatPosts.map(post => [post.action, post.text])).toEqual([['send', 'go ahead']])
    await expect(page.locator('[aria-live="polite"]').filter({ hasText: 'Nothing else needs you' })).toHaveCount(1)
    await expect(row(page, 'Alpha')).toHaveAttribute('aria-current', 'true')
  })

  test('in Pi chat, Alt+Enter queues the message and moves on while Pi is working', async ({ page }) => {
    const api = await mockAPI(page, [waiting('alpha', 'Alpha', '12'), waiting('beta', 'Beta', '11')], { chatFor: 'alpha', chatState: 'running' })
    await page.goto('/')
    await page.getByRole('button', { name: /^Alpha/ }).click()
    const input = page.getByRole('combobox', { name: 'Message Pi', exact: true })
    await expect(input).toBeVisible()
    await input.fill('also check the tests')
    await expect(page.getByRole('button', { name: 'Queue, then open Beta' })).toBeVisible()
    await input.press('Alt+Enter')
    await expect(row(page, 'Beta')).toHaveAttribute('aria-current', 'true')
    expect(api.chatPosts.map(post => [post.action, post.text, post.delivery])).toEqual([['send', 'also check the tests', 'followUp']])
  })
})

test.describe('send and go to next — phone', () => {
  test.use({ viewport: { width: 390, height: 844 } })

  test('the docked composer has a 44px send-and-next button', async ({ page }) => {
    const api = await mockAPI(page, [waiting('alpha', 'Alpha', '12'), waiting('beta', 'Beta', '11')])
    await page.goto('/')
    await page.getByRole('button', { name: /^Alpha/ }).click()
    await composer(page).fill('use the second option')
    const sendNext = page.getByRole('button', { name: 'Send, then open Beta' })
    const box = await sendNext.boundingBox()
    expect(box.height).toBeGreaterThanOrEqual(44)
    expect(box.width).toBeGreaterThanOrEqual(44)
    await sendNext.click()
    await expect.poll(() => api.sent.length).toBe(1)
    // Beta is now the open session. With an empty box there is no extra
    // button taking room from the text field.
    await expect(composer(page)).toHaveAttribute('placeholder', 'message beta…')
    await expect(composer(page)).toHaveValue('')
    await expect(page.getByRole('button', { name: /^Send, then open/ })).toHaveCount(0)
    expect(await page.evaluate(() => document.documentElement.scrollWidth <= document.documentElement.clientWidth)).toBe(true)
  })
})

test.describe('send and go to next in Pi chat — phone', () => {
  test.use({ viewport: { width: 390, height: 844 }, isMobile: true, hasTouch: true })

  const openChat = async page => {
    await page.goto('/')
    await page.getByRole('button', { name: /^Alpha/ }).tap()
    const input = page.getByRole('combobox', { name: 'Message Pi', exact: true })
    await expect(input).toBeVisible()
    return input
  }

  for (const [chatState, delivery, verb] of [['idle', undefined, 'Send'], ['running', 'followUp', 'Queue'], ['running', 'steer', 'Redirect']]) {
    test(`tapping ${verb} + next delivers the message and opens the next session`, async ({ page }) => {
      const api = await mockAPI(page, [waiting('alpha', 'Alpha', '12'), waiting('beta', 'Beta', '11')], { chatFor: 'alpha', chatState })
      const input = await openChat(page)
      await input.fill('the second one')
      if (delivery === 'steer') await page.getByLabel('Message delivery').selectOption('steer')
      await page.getByRole('button', { name: `${verb}, then open Beta` }).tap()
      // Beta has no Pi chat here, so its docked terminal composer shows.
      await expect(composer(page)).toHaveAttribute('placeholder', 'message beta…')
      expect(api.chatPosts.map(post => [post.action, post.text, post.delivery])).toEqual([['send', 'the second one', delivery]])
    })
  }

  test('the button is a 44px target that fits a narrow screen with a long session name', async ({ page }) => {
    await page.setViewportSize({ width: 320, height: 568 })
    await mockAPI(page, [waiting('alpha', 'Alpha', '12'), waiting('beta', 'Investigate the flaky checkout redirect on staging', '11')], { chatFor: 'alpha', chatState: 'running' })
    const input = await openChat(page)
    await input.fill('also check the tests')
    const next = page.getByRole('button', { name: /^Queue, then open Investigate/ })
    await expect(next).toBeInViewport({ ratio: 1 })
    const box = await next.boundingBox()
    expect(box.height).toBeGreaterThanOrEqual(44)
    expect(box.width).toBeGreaterThanOrEqual(44)
    expect(await page.evaluate(() => document.documentElement.scrollWidth <= document.documentElement.clientWidth)).toBe(true)
  })
})

test.describe('a prompt handed back to a Pi chat', () => {
  test.use({ viewport: { width: 1280, height: 800 } })

  test('comes with the may-already-have-been-sent warning when DevX does not know', async ({ page }) => {
    await page.addInitScript(() => sessionStorage.setItem('devx_undelivered_prompts_v1', JSON.stringify({ alpha: { prompt: 'Fix the login redirect', unconfirmed: true } })))
    await mockAPI(page, [waiting('alpha', 'Alpha', '12')], { chatFor: 'alpha' })
    await page.goto('/')
    await page.getByRole('button', { name: /^Alpha/ }).click()
    const input = page.getByRole('combobox', { name: 'Message Pi', exact: true })
    await expect(input).toHaveText('Fix the login redirect')
    await expect(page.getByText(/may already have been sent/)).toBeVisible()
  })
})
