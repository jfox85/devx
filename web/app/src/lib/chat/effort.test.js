import { expect, it } from 'vitest'
import { fitEffort } from './effort.js'

it('fits an effort to the levels a model has', () => {
  expect(fitEffort('high', ['low', 'high'])).toBe('high')
  expect(fitEffort('minimal', ['low', 'high'])).toBe('low')
  expect(fitEffort('max', ['off', 'low', 'high'])).toBe('high')
  expect(fitEffort('off', ['low', 'medium', 'high'])).toBe('medium')
  expect(fitEffort('high', ['off'])).toBe('off')
  expect(fitEffort('high', undefined)).toBe('high')
})
