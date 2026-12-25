import { describe, it, expect, vi } from 'vitest'
import { createKeyboardProxyQueue } from './keyboardProxyQueue.js'

const fail = () => Promise.reject(new Error('relay failed'))

describe('keyboard proxy queue', () => {
  it('reports the original error and counts consecutive failures', async () => {
    const report = vi.fn()
    const queue = createKeyboardProxyQueue(report)
    const error = new Error('rate limit exceeded')
    await queue.enqueue('alpha', () => Promise.reject(error))
    await queue.enqueue('alpha', fail)
    expect(report).toHaveBeenNthCalledWith(1, error, 1)
    expect(report).toHaveBeenNthCalledWith(2, expect.any(Error), 2)
  })

  it('delivers later input in order after a failed write', async () => {
    const queue = createKeyboardProxyQueue(vi.fn())
    const delivered = []
    let reject
    queue.enqueue('alpha', () => new Promise((_, r) => { reject = r }))
    queue.enqueue('alpha', name => delivered.push(name))
    await Promise.resolve()
    expect(delivered).toEqual([])
    reject(new Error('dropped'))
    await queue.pending
    expect(delivered).toEqual(['alpha'])
  })

  it('resets the failure count on success and on session switch', async () => {
    const report = vi.fn()
    const queue = createKeyboardProxyQueue(report)
    await queue.enqueue('alpha', fail)
    await queue.enqueue('alpha', () => {})
    await queue.enqueue('alpha', fail)
    queue.switchSession()
    await queue.enqueue('beta', fail)
    expect(report.mock.calls.map(([, count]) => count)).toEqual([1, 1, 1])
  })

  for (const outcome of ['success', 'failure']) {
    it(`ignores a late ${outcome} from a previous session`, async () => {
      const report = vi.fn()
      const queue = createKeyboardProxyQueue(report)
      let finish
      const old = queue.enqueue('alpha', () => new Promise((resolve, reject) => {
        finish = outcome === 'success' ? resolve : reject
      }))
      await Promise.resolve()
      queue.switchSession()
      await queue.enqueue('beta', fail)
      finish(new Error('stale'))
      await old
      await queue.enqueue('beta', fail)
      expect(report.mock.calls.map(([, count]) => count)).toEqual([1, 2])
    })
  }

  it('keeps writes ordered but suppresses stale reports when chat opens', async () => {
    const report = vi.fn()
    const queue = createKeyboardProxyQueue(report)
    const first = queue.enqueue('alpha', fail)
    queue.invalidateReports()
    expect(queue.pending).toBe(first)
    await first
    expect(report).not.toHaveBeenCalled()
  })
})
