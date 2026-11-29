// web/app/src/lib/edgeFade.js
//
// Svelte action for compact horizontal strips (session facts, provider usage)
// that scroll sideways with their scrollbar hidden. A visible scrollbar looks
// out of place in a 48px header row — and in WKWebView (the desktop app) it
// renders as a thick grey bar — so instead the strip fades whichever edge has
// more content beyond it. Pair it with the `edge-fade-strip` class in app.css.
//
// Sets data-fade="left" | "right" | "both" on the node (absent when everything
// fits) and calls onChange(overflowing) whenever that changes.
export function edgeFade(node, onChange = () => {}) {
  let last = null
  function update() {
    const { scrollLeft, scrollWidth, clientWidth } = node
    const left = scrollLeft > 1
    const right = scrollLeft + clientWidth < scrollWidth - 1
    const fade = left && right ? 'both' : left ? 'left' : right ? 'right' : ''
    if (fade === last) return
    last = fade
    if (fade) node.dataset.fade = fade
    else delete node.dataset.fade
    onChange(fade !== '')
  }
  const ro = new ResizeObserver(update)
  ro.observe(node)
  // Children resizing (text/gauges added) changes scrollWidth without
  // resizing the strip itself.
  const mo = new MutationObserver(() => {
    for (const child of node.children) ro.observe(child)
    update()
  })
  mo.observe(node, { childList: true })
  for (const child of node.children) ro.observe(child)
  node.addEventListener('scroll', update, { passive: true })
  update()
  return {
    update(next) { onChange = next || (() => {}); update() },
    destroy() {
      ro.disconnect()
      mo.disconnect()
      node.removeEventListener('scroll', update)
    },
  }
}
