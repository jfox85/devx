// Draws Mermaid source for chat. The library is large, so it loads on first use.
//
// Safety model: the SVG is only ever returned as an image URL. Browsers run no
// scripts, follow no links and load no remote files inside an <img>, so message
// content never becomes live page markup.

let library = null

function loadMermaid() {
  library ??= import('mermaid').then(({ default: mermaid }) => {
    mermaid.initialize({ startOnLoad: false, securityLevel: 'strict', theme: 'dark' })
    return mermaid
  }).catch(error => { library = null; throw error })
  return library
}

export const isMermaid = block => block?.type === 'code' && !block.open && /^(mermaid|mmd)$/i.test(block.lang)

/** Resolves to {src, width, height}; rejects when the source is not a valid diagram. */
export async function renderMermaid(source) {
  const mermaid = await loadMermaid()
  const { svg, width, height } = await mermaid.render('chat-diagram', source)
  return { src: 'data:image/svg+xml;charset=utf-8,' + encodeURIComponent(svg), width: Math.ceil(width), height: Math.ceil(height) }
}
