import { afterEach, beforeEach, expect, it, vi } from 'vitest'
import { HOLD_MS, createDictationHotkey, dictationShortcut, isCovered, shortcutAria, shortcutFromKey, shortcutText } from './dictationHotkey.js'

let calls, open, usable, hotkey
beforeEach(() => {
  vi.useFakeTimers()
  calls = []; open = false; usable = true
  hotkey = createDictationHotkey({
    available: () => usable,
    recording: () => open,
    start: () => { open = true; calls.push('start') },
    end: how => { open = false; calls.push(how ? 'end ' + how : 'end') },
    onHold: held => calls.push(held ? 'held' : 'let go'),
    mac: true,
  })
})
afterEach(() => { dictationShortcut.reset(); vi.useRealTimers(); document.body.innerHTML = '' })

const press = (more = {}) => {
  const event = new KeyboardEvent('keydown', { code: 'KeyD', key: '∂', altKey: true, cancelable: true, ...more })
  hotkey.keydown(event)
  return event.defaultPrevented
}
const letGo = (key = { code: 'KeyD' }) => hotkey.keyup(new KeyboardEvent('keyup', key))

it('starts on a tap and finishes on the next', () => {
  expect(press()).toBe(true)
  vi.advanceTimersByTime(HOLD_MS - 50); letGo()
  vi.advanceTimersByTime(5000)
  expect(calls).toEqual(['start'])
  press(); letGo()
  expect(calls).toEqual(['start', 'end'])
})
it('records while held, ignoring key repeat, whichever key comes up first', () => {
  for (const key of [{ code: 'KeyD' }, { key: 'Alt', code: 'AltLeft' }]) {
    calls.length = 0
    press()
    for (let i = 0; i < 20; i++) { vi.advanceTimersByTime(50); expect(press({ repeat: true })).toBe(true) }
    letGo(key); letGo({ code: 'KeyD' })
    expect(calls).toEqual(['start', 'held', 'end hold', 'let go'])
  }
})
it('does not keep recording when a held key comes up in another window', () => {
  press(); vi.advanceTimersByTime(HOLD_MS); hotkey.blur()
  expect(calls).toContain('end blur')
})
it('leaves other keys alone, and its own when dictation is not available', () => {
  for (const more of [{ altKey: false }, { ctrlKey: true }, { metaKey: true }, { shiftKey: true }, { code: 'KeyF' }, { key: 'Dead' }]) expect(press(more)).toBe(false)
  usable = false
  expect(press()).toBe(false)
  expect(calls).toEqual([])
})
it('leaves AltGr alone, which types letters, except on a Mac', () => {
  const event = () => Object.assign(new KeyboardEvent('keydown', { code: 'KeyD', key: 'ð', altKey: true, cancelable: true }), { getModifierState: key => key === 'AltGraph' })
  const other = createDictationHotkey({ available: () => true, recording: () => false, start: () => calls.push('other'), end() {}, mac: false })
  other.keydown(event())
  expect(calls).toEqual([])
  hotkey.keydown(event())
  expect(calls).toEqual(['start'])
})
it('forgets a held key when the recording ended in another way', () => {
  press(); vi.advanceTimersByTime(HOLD_MS); open = false; hotkey.reset(); calls.length = 0
  open = true // the next one, by the button
  letGo()
  expect(calls).toEqual([])
})
it('knows when a dialog covers an element', () => {
  document.body.innerHTML = '<p id="page"></p><div aria-modal="true"><p id="inside"></p></div>'
  expect(isCovered(document.getElementById('page'))).toBe(true)
  expect(isCovered(document.getElementById('inside'))).toBe(false)
  document.body.insertAdjacentHTML('afterbegin', '<div inert><p id="under"></p></div>')
  expect(isCovered(document.getElementById('under'))).toBe(true)
  document.body.insertAdjacentHTML('beforeend', '<div aria-modal="true"></div>') // on top of the first
  expect(isCovered(document.getElementById('inside'))).toBe(true)
})

const pressed = (code, key, more = {}) => ({ code, key, altKey: false, ctrlKey: false, metaKey: false, shiftKey: false, ...more })
it('takes a chosen shortcut, and none when it is off', () => {
  dictationShortcut.set(shortcutFromKey(pressed('KeyJ', 'j', { metaKey: true, shiftKey: true }), true).shortcut)
  expect(press()).toBe(false)
  expect(press({ altKey: false, metaKey: true, shiftKey: true, code: 'KeyJ' })).toBe(true)
  vi.advanceTimersByTime(HOLD_MS)
  letGo({ code: 'MetaLeft', key: 'Meta' }) // a Mac says nothing about J
  expect(calls).toEqual(['start', 'held', 'end hold', 'let go'])
  dictationShortcut.set(null)
  expect(press()).toBe(false)
})
it('writes shortcuts as people do', () => {
  const { shortcut } = shortcutFromKey(pressed('KeyM', 'µ', { altKey: true, ctrlKey: true }), true)
  expect(shortcutText(shortcut, true)).toBe('⌃⌥M')
  expect(shortcutText(shortcut, false)).toBe('Ctrl+Alt+M')
  expect(shortcutAria(shortcut)).toBe('Control+Alt+M')
  expect(shortcutText(shortcutFromKey(pressed('F5', 'F5'), true).shortcut, true)).toBe('F5')
  // Dvorak: the key that types H.
  expect(shortcutText(shortcutFromKey(pressed('KeyJ', 'h', { ctrlKey: true, metaKey: true }), true).shortcut, true)).toBe('⌃⌘H')
  expect(shortcutText(null)).toBe('')
})
it('refuses keys that type, or that DevX and the browser use', () => {
  expect(shortcutFromKey(pressed('AltLeft', 'Alt', { altKey: true }))).toBeNull()
  for (const event of [pressed('KeyD', 'd'), pressed('KeyD', 'D', { shiftKey: true }), pressed('KeyE', 'Dead', { altKey: true }), pressed('KeyM', 'Process', { altKey: true, ctrlKey: true, keyCode: 229 }), pressed('KeyM', 'm', { altKey: true, ctrlKey: true, isComposing: true }), pressed('KeyC', 'c', { metaKey: true }), pressed('KeyK', 'k', { ctrlKey: true }), pressed('KeyS', 'S', { ctrlKey: true, shiftKey: true }), pressed('Digit1', '¡', { altKey: true }), pressed('Enter', 'Enter', { altKey: true })]) {
    expect(shortcutFromKey(event, true).error, event.code).toBeTruthy()
  }
})
it('falls back to the default for a stored shortcut that makes no sense', () => {
  let now
  const stop = dictationShortcut.subscribe(value => { now = value })
  const store = value => { localStorage.setItem('devx_dictation_shortcut', value); window.dispatchEvent(new Event('storage')) }
  const good = { code: 'KeyM', label: 'M', alt: true, ctrl: true, meta: false, shift: false }
  store(JSON.stringify(good))
  expect(now).toEqual(good)
  for (const bad of ['{', 'null', '{"code":"KeyM","label":"M"}', JSON.stringify({ ...good, alt: 1 }), JSON.stringify({ ...good, alt: false, ctrl: false }), JSON.stringify({ ...good, code: 'Enter' }), JSON.stringify({ ...good, code: 'toString' }), JSON.stringify({ ...good, label: '' })]) {
    store(bad)
    expect(shortcutText(now, true), bad).toBe('⌥D')
  }
  store('off')
  expect(now).toBeNull()
  stop()
})
