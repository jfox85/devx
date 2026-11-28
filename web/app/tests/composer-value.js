import { expect } from '@playwright/test'

// The Pi composer exposes raw text independently of its inline URL presentation.
export function expectComposerValue(locator, expected) {
  return expect.poll(() => locator.evaluate(element => element.value)).toBe(expected)
}
