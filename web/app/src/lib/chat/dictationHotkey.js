// One shortcut for dictation. Tap it to start and again to finish, or hold it
// to talk and let go to finish.

const isMac = typeof navigator !== 'undefined' && /Mac|iPhone|iPad/.test(navigator.platform || navigator.userAgent || '')
export const DICTATION_KEY = isMac ? '⌥D' : 'Alt+D'
export const HOLD_MS = 400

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
 * how is 'hold' for a key let go and 'blur' for a page left while holding; onHold(held) reports a hold.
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
      if (event.code !== 'KeyD' || !event.altKey || event.ctrlKey || event.metaKey || event.shiftKey || event.isComposing) return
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
    keyup(event) { if (event.code === 'KeyD' || event.key === 'Alt' || /^Alt/.test(event.code)) release('hold') },
    // The key may come up in another window, where this page cannot see it.
    blur: () => release('blur'),
    reset() {
      clearTimeout(timer)
      if (held) onHold(false)
      down = held = false
    },
  }
}
