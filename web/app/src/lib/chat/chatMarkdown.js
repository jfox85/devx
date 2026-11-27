// Minimal, dependency-free Markdown → token tree for Pi chat.
//
// Safety model: this never produces HTML strings. It returns plain data that
// ChatView renders with Svelte text interpolation, so any `<tag>` in a
// message is displayed literally. The only attribute derived from message
// content is a link href, which must pass safeHref() (http/https/mailto).
//
// Supported: fenced code (``` / ~~~, unterminated fences render as code so
// streaming output looks right), ATX headings, -/*/+ and 1. lists, > quotes,
// horizontal rules, paragraphs with hard line breaks, inline `code`,
// **strong**, *em*, [text](url) and bare http(s) URLs.

const FENCE = /^ {0,3}(`{3,}|~{3,})\s*([^\s`]*)[^`]*$/
const HEADING = /^ {0,3}(#{1,6})\s+(.*?)\s*#*\s*$/
const HR = /^ {0,3}([-*_])(?:\s*\1){2,}\s*$/
const QUOTE = /^ {0,3}>\s?(.*)$/
const BULLET = /^ {0,3}([-*+])\s+(.*)$/
const ORDERED = /^ {0,3}(\d{1,9})[.)]\s+(.*)$/
const CONTINUATION = /^ {2,}\S/

const INLINE = /`([^`\n]+)`|\*\*([^*\n]+?)\*\*|\*([^*\s](?:[^*\n]*[^*\s])?)\*|\[([^\]\n]+)\]\(([^)\s]+)\)|(https?:\/\/[^\s<>()]*[^\s<>().,;:!?'"\]])|\n/g

export function safeHref(raw) {
  if (typeof raw !== 'string') return null
  let url
  try { url = new URL(raw.trim()) } catch { return null }
  return url.protocol === 'http:' || url.protocol === 'https:' || url.protocol === 'mailto:' ? url.href : null
}

function pushText(tokens, text) {
  if (!text) return
  const last = tokens[tokens.length - 1]
  if (last && last.type === 'text') last.text += text
  else tokens.push({ type: 'text', text })
}

export function parseInline(text) {
  const tokens = []
  if (typeof text !== 'string' || !text) return tokens
  let last = 0
  INLINE.lastIndex = 0
  let m
  while ((m = INLINE.exec(text)) !== null) {
    pushText(tokens, text.slice(last, m.index))
    last = INLINE.lastIndex
    if (m[0] === '\n') tokens.push({ type: 'br' })
    else if (m[1] !== undefined) tokens.push({ type: 'code', text: m[1] })
    else if (m[2] !== undefined) tokens.push({ type: 'strong', text: m[2] })
    else if (m[3] !== undefined) tokens.push({ type: 'em', text: m[3] })
    else if (m[4] !== undefined) {
      const href = safeHref(m[5])
      if (href) tokens.push({ type: 'link', text: m[4], href })
      else pushText(tokens, m[0])
    } else if (m[6] !== undefined) {
      const href = safeHref(m[6])
      if (href) tokens.push({ type: 'link', text: m[6], href })
      else pushText(tokens, m[0])
    }
  }
  pushText(tokens, text.slice(last))
  return tokens
}

function startsBlock(line) {
  return FENCE.test(line) || HEADING.test(line) || HR.test(line) || QUOTE.test(line) || BULLET.test(line) || ORDERED.test(line)
}

export function parseMarkdown(source) {
  const blocks = []
  if (typeof source !== 'string' || !source) return blocks
  const lines = source.replace(/\r\n?/g, '\n').split('\n')
  let i = 0

  while (i < lines.length) {
    const line = lines[i]

    if (!line.trim()) { i++; continue }

    const fence = FENCE.exec(line)
    if (fence) {
      const marker = fence[1]
      const body = []
      i++
      while (i < lines.length) {
        const close = lines[i].trim()
        if (close.startsWith(marker[0].repeat(marker.length)) && /^[`~]+$/.test(close) && close[0] === marker[0]) { i++; break }
        body.push(lines[i])
        i++
      }
      blocks.push({ type: 'code', lang: fence[2] || '', text: body.join('\n') })
      continue
    }

    const heading = HEADING.exec(line)
    if (heading) {
      blocks.push({ type: 'heading', level: heading[1].length, inline: parseInline(heading[2]) })
      i++
      continue
    }

    if (HR.test(line)) { blocks.push({ type: 'hr' }); i++; continue }

    if (QUOTE.test(line)) {
      const body = []
      while (i < lines.length && QUOTE.test(lines[i])) { body.push(QUOTE.exec(lines[i])[1]); i++ }
      blocks.push({ type: 'quote', inline: parseInline(body.join('\n')) })
      continue
    }

    const bullet = BULLET.exec(line)
    const ordered = !bullet && ORDERED.exec(line)
    if (bullet || ordered) {
      const re = bullet ? BULLET : ORDERED
      const items = []
      while (i < lines.length) {
        const m = re.exec(lines[i])
        if (m) { items.push([m[2]]); i++; continue }
        if (items.length && CONTINUATION.test(lines[i]) && !BULLET.test(lines[i]) && !ORDERED.test(lines[i])) {
          items[items.length - 1].push(lines[i].trim())
          i++
          continue
        }
        break
      }
      blocks.push({
        type: 'list',
        ordered: !bullet,
        start: ordered ? Number(ordered[1]) : 1,
        items: items.map(parts => parseInline(parts.join('\n'))),
      })
      continue
    }

    const para = []
    while (i < lines.length && lines[i].trim() && (para.length === 0 || !startsBlock(lines[i]))) {
      para.push(lines[i])
      i++
    }
    blocks.push({ type: 'para', inline: parseInline(para.join('\n')) })
  }
  return blocks
}

// Collapse consecutive tool messages into a single group so streaming tool
// activity stays compact. Group ids derive from the first tool's id so the
// group's open/closed state survives snapshot replacement.
export function groupMessages(messages) {
  const items = []
  const used = new Set()
  // Keyed {#each} blocks throw on duplicate keys; a malformed snapshot must
  // never take the view down, so keys are made unique here.
  const uniqueKey = base => {
    let key = base
    for (let n = 2; used.has(key); n++) key = `${base}#${n}`
    used.add(key)
    return key
  }
  let index = 0
  for (const message of Array.isArray(messages) ? messages : []) {
    index++
    if (!message || typeof message !== 'object') continue
    if (message.role === 'tool') {
      const prev = items[items.length - 1]
      if (prev && prev.kind === 'tools') {
        prev.tools.push(message)
        prev.running = prev.running || !!message.streaming
        prev.errors += message.error ? 1 : 0
        continue
      }
      items.push({ kind: 'tools', id: uniqueKey(`tools:${message.id ?? `@${index}`}`), tools: [message], running: !!message.streaming, errors: message.error ? 1 : 0 })
      continue
    }
    items.push({ kind: 'message', id: uniqueKey(`msg:${message.id ?? `@${index}`}`), message })
  }
  return items
}
