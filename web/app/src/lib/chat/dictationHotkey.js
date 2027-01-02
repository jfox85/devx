// One shortcut for dictation. Tap it to start and again to finish, or hold it
// to talk and let go to finish.

const isMac = typeof navigator !== 'undefined' && /Mac|iPhone|iPad/.test(navigator.platform || navigator.userAgent || '')

// The shortcut is chosen per browser: { code, label, alt, ctrl, meta, shift }, or
// null when turned off.
const SHORTCUT_KEY = 'devx_dictation_shortcut'
const DEFAULT_SHORTCUT = { code: 'KeyD', label: 'D', alt: true, ctrl: false, meta: false, shift: false }
const MODIFIERS = ['ctrl', 'alt', 'shift', 'meta']

const KEY_NAMES = { Space: 'Space', Backquote: '`', Minus: '-', Equal: '=', BracketLeft: '[', BracketRight: ']', Backslash: '\\', Semicolon: ';', Quote: "'", Comma: ',', Period: '.', Slash: '/', ArrowUp: '↑', ArrowDown: '↓', ArrowLeft: '←', ArrowRight: '→' }
const isFunctionKey = code => /^F([1-9]|1[0-9]|2[0-4])$/.test(code)
/** What the key at a place is called on a US keyboard, or undefined for keys that cannot be used. */
const keyLabel = code => isFunctionKey(code) ? code : /^Key[A-Z]$/.test(code) ? code.slice(3) : /^Digit[0-9]$/.test(code) ? code.slice(5) : Object.hasOwn(KEY_NAMES, code) ? KEY_NAMES[code] : undefined
const isUsable = value => !!keyLabel(value.code) && (isFunctionKey(value.code) || value.alt || value.ctrl || value.meta)

function readShortcut() {
  try {
    const saved = localStorage.getItem(SHORTCUT_KEY)
    if (saved === 'off') return null
    const value = JSON.parse(saved)
    if (value && typeof value.code === 'string' && value.label && typeof value.label === 'string' && value.label.length <= 5 && MODIFIERS.every(name => typeof value[name] === 'boolean') && isUsable(value)) {
      const { code, label, alt, ctrl, meta, shift } = value
      return { code, label, alt, ctrl, meta, shift }
    }
  } catch { /* the default */ }
  return DEFAULT_SHORTCUT
}
let shortcut = readShortcut()
const listeners = new Set()
function announce(value) { shortcut = value; for (const listener of listeners) listener(value) }
/** A Svelte store of the shortcut. */
export const dictationShortcut = {
  subscribe(listener) { listeners.add(listener); listener(shortcut); return () => listeners.delete(listener) },
  set(value) {
    try { localStorage.setItem(SHORTCUT_KEY, value ? JSON.stringify(value) : 'off') } catch { /* until the page reloads */ }
    announce(value)
  },
  reset() {
    try { localStorage.removeItem(SHORTCUT_KEY) } catch { /* until the page reloads */ }
    announce(DEFAULT_SHORTCUT)
  },
}
// Chosen in another tab.
if (typeof window !== 'undefined') window.addEventListener('storage', event => { if (!event.key || event.key === SHORTCUT_KEY) announce(readShortcut()) })

/** The shortcut as people write it: ⌥D, or Alt+D. */
export function shortcutText(value, mac = isMac) {
  if (!value) return ''
  const names = mac ? { ctrl: '⌃', alt: '⌥', shift: '⇧', meta: '⌘' } : { ctrl: 'Ctrl', alt: 'Alt', shift: 'Shift', meta: 'Win' }
  return [...MODIFIERS.filter(name => value[name]).map(name => names[name]), value.label].join(mac ? '' : '+')
}
/** The same for aria-keyshortcuts. */
export function shortcutAria(value) {
  if (!value) return undefined
  const names = { ctrl: 'Control', alt: 'Alt', shift: 'Shift', meta: 'Meta' }
  return [...MODIFIERS.filter(name => value[name]).map(name => names[name]), value.label].join('+')
}

/**
 * What a pressed key makes of a shortcut: { shortcut }, { error } to show, or
 * null while only modifiers are down.
 */
export function shortcutFromKey(event, mac = isMac) {
  if (['Alt', 'AltGraph', 'Control', 'Meta', 'Shift', 'CapsLock', 'Fn'].includes(event.key)) return null
  const { code } = event
  const label = keyLabel(code)
  if (!label) return { error: 'That key cannot be used.' }
  // The letter this keyboard types, which code does not say.
  const typed = /^[a-z]$/i.test(event.key) && !event.altKey ? event.key.toUpperCase() : label
  const value = { code, label: typed, alt: event.altKey, ctrl: event.ctrlKey, meta: event.metaKey, shift: event.shiftKey }
  const text = shortcutText(value, mac)
  if (!isUsable(value)) return { error: 'Add ' + (mac ? '⌃, ⌥ or ⌘' : 'Ctrl or Alt') + ', or use a function key.' }
  if (event.key === 'Dead' || event.isComposing || event.keyCode === 229 || (!mac && event.getModifierState?.('AltGraph'))) return { error: text + ' types an accent or a letter.' }
  const only = (...names) => MODIFIERS.every(name => !!value[name] === names.includes(name))
  const command = only('meta') || only('ctrl')
  const used = (command && 'ACVXZYKPRTWNQLF0-='.includes(typed)) || (only('ctrl', 'shift') && 'SCAO'.includes(typed)) || ((only('meta', 'shift') || only('ctrl', 'shift')) && 'ZTNRV='.includes(typed)) ||
    (only('ctrl') && code === 'Space') || (only('alt') && /^(Digit[1-9]|Arrow)/.test(code)) || (command && /^Arrow/.test(code))
  return used ? { error: text + ' is already used by DevX or the browser.' } : { shortcut: value }
}

// Keys of a real keyboard: those on a screen do not come with modifiers.
let keyboardSeen = false
const keyboardListeners = new Set()
if (typeof window !== 'undefined') window.addEventListener('keydown', event => {
  if (keyboardSeen || !(event.altKey || event.ctrlKey || event.metaKey || event.key === 'Tab')) return
  keyboardSeen = true
  for (const listener of keyboardListeners) listener(true)
}, true)
/** A Svelte store: whether a hardware keyboard was used on this page. */
export const hasKeyboard = {
  subscribe(listener) { keyboardListeners.add(listener); listener(keyboardSeen); return () => keyboardListeners.delete(listener) },
}

export const HOLD_MS = 400
const KEY_OF = { ctrl: /^Control/, alt: /^Alt/, shift: /^Shift/, meta: /^(Meta|OS)/ }

/** True when a dialog or another overlay is on top of the element. */
export function isCovered(element) {
  // The page makes a view inert while another one covers it.
  if (!element || element.closest('[inert]')) return true
  const overlays = '[aria-modal="true"], [data-overlay]'
  // Overlays fill the page or the pane, so the nearest visible point will do.
  const box = element.getBoundingClientRect()
  const clamp = (value, size) => Math.max(1, Math.min(size - 1, value))
  const x = clamp(box.left + box.width / 2, innerWidth), y = clamp(box.top + box.height / 2, innerHeight)
  const hits = document.elementsFromPoint?.(x, y) ?? []
  // Without layout, as in tests, the last overlay is on top.
  if (!hits.length) hits.push(...[...document.querySelectorAll(overlays)].slice(-1))
  // From the front to the element: a toast may lie over an overlay.
  for (const hit of hits) {
    if (element.contains(hit)) return false
    const overlay = hit.closest(overlays)
    if (overlay && !overlay.contains(element)) return true
  }
  return false
}

/**
 * Returns window listeners. Use keydown in the capture phase: the editor has
 * its own meaning for this key.
 * available(event) says whether the shortcut may act now; recording() whether a
 * recording is open; start() and end(how) act, where
 * how is 'hold' for a key let go and 'blur' for a page left while holding;
 * onHold(held) reports a hold.
 * Call reset() when a recording ends in another way.
 */
export function createDictationHotkey({ available, recording, start, end, onHold = () => {}, mac = isMac }) {
  let down = false, held = false, timer
  function release(how) {
    if (!down) return
    down = false
    clearTimeout(timer)
    if (!held) return // a tap: it goes on until the next one
    held = false
    end(how)
    onHold(false)
  }
  return {
    keydown(event) {
      if (!shortcut || event.code !== shortcut.code || event.isComposing) return
      if (event.altKey !== shortcut.alt || event.ctrlKey !== shortcut.ctrl || event.metaKey !== shortcut.meta || event.shiftKey !== shortcut.shift) return
      if (event.target?.closest?.('[data-shortcut-input]')) return // choosing a new one
      // Those type a letter or an accent on some keyboards. On a Mac, Option can
      // count as AltGraph.
      if (event.key === 'Dead' || event.keyCode === 229 || (!mac && event.getModifierState?.('AltGraph'))) return
      if (!down && !available(event)) return
      event.preventDefault()
      event.stopPropagation()
      if (event.repeat || down) return
      if (recording()) { end(); return }
      down = true
      timer = setTimeout(() => { held = true; onHold(true) }, HOLD_MS)
      start()
    },
    // Letting go of any of its keys ends a hold. With Command down, a Mac does
    // not say when the other key comes up.
    keyup(event) {
      if (!shortcut || event.code === shortcut.code || MODIFIERS.some(name => shortcut[name] && KEY_OF[name].test(event.code || event.key))) release('hold')
    },
    // The key may come up in another window, where this page cannot see it.
    blur: () => release('blur'),
    reset() {
      clearTimeout(timer)
      if (held) onHold(false)
      down = held = false
    },
  }
}
