// Draws Mermaid source for chat. The library is large, so it loads on first use.
//
// Safety model: the SVG is only ever returned as an image URL. Browsers run no
// scripts, follow no links and load no remote files inside an <img>, so message
// content never becomes live page markup.

const CACHE_LIMIT = 50
const MAX_SIDE = 16384
// Errors that come from the diagram text, so trying again cannot help.
const SOURCE_ERRORS = new Set(['SYNTAX', 'SEMANTIC', 'UNSUPPORTED_DIAGRAM', 'LIMIT', 'SIZE'])
// SVG images are parsed as strict XML, which rejects these characters.
const INVALID_XML = /[\u0000-\u0008\u000b\u000c\u000e-\u001f\ufffe\uffff]|[\ud800-\udbff](?![\udc00-\udfff])|(?<![\ud800-\udbff])[\udc00-\udfff]/g

const cache = new Map()
let library = null
let queue = Promise.resolve()
let nextID = 0

function loadMermaid() {
  library ??= import('mermaid').then(({ default: mermaid }) => {
    mermaid.initialize({ startOnLoad: false, securityLevel: 'strict', theme: 'dark' })
    return mermaid
  }).catch(error => { library = null; throw error })
  return library
}

export const isMermaid = block => block?.type === 'code' && !block.open && /^(mermaid|mmd)$/i.test(block.lang) && !!block.text.trim()

export const isSourceError = error => SOURCE_ERRORS.has(error?.code)

/** An already drawn diagram, so a remounted message does not flash its source. */
export const cachedMermaid = source => cache.get(source) ?? null

async function draw(source) {
  const cached = cache.get(source)
  if (cached) return cached
  const mermaid = await loadMermaid()
  const { svg, width, height } = await mermaid.render(`chat-diagram-${++nextID}`, source.replace(INVALID_XML, ''))
  if (![width, height].every(side => side > 0 && side <= MAX_SIDE)) throw Object.assign(new Error('Diagram size is out of range'), { code: 'SIZE' })
  const result = { src: 'data:image/svg+xml;charset=utf-8,' + encodeURIComponent(svg), width: Math.ceil(width), height: Math.ceil(height) }
  cache.set(source, result)
  if (cache.size > CACHE_LIMIT) cache.delete(cache.keys().next().value)
  return result
}

/**
 * Resolves to {src, width, height}; rejects when the diagram cannot be drawn.
 * Diagrams are drawn one at a time with a pause between them, so a long
 * conversation full of diagrams does not freeze the page. One whose `cancelled`
 * returns true by its turn is skipped and resolves to null.
 */
export function renderMermaid(source, cancelled = () => false) {
  const result = queue.then(() => cancelled() ? null : draw(source))
  const pause = () => new Promise(resolve => setTimeout(resolve))
  queue = result.then(drawn => drawn && pause(), pause)
  return result
}
