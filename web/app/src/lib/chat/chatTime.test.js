import { describe, it, expect } from 'vitest'
import { formatMessageTime } from './chatTime.js'

describe('message source timestamps', () => {
  it('omits missing, local-zone, incomplete and impossible calendar dates', () => {
    for (const value of [undefined, null, 0, '', 'today', '2026-11-26T20:30', '2026-11-26T20:30:00', '2026-02-30T12:00:00Z', '2026-11-26T24:00:00Z']) {
      expect(formatMessageTime(value)).toBeNull()
    }
  })
  it('retains the actual instant and exposes a full date for accessible display', () => {
    const source = '2026-11-26T12:30:15.123-08:00'
    const time = formatMessageTime(source)
    expect(time.iso).toBe('2026-11-26T20:30:15.123Z')
    expect(time.label).toBeTruthy()
    expect(time.title).toContain('2026')
    expect(formatMessageTime('2024-02-29T12:00:00Z')).not.toBeNull()
  })
})
