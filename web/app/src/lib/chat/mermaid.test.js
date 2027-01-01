import { describe, it, expect } from 'vitest'
import { parseMarkdown } from './chatMarkdown.js'
import { cachedMermaid, isMermaid, isSourceError, renderMermaid } from './mermaid.js'

describe('mermaid chat blocks', () => {
  it('recognizes only finished mermaid fences', () => {
    const block = text => isMermaid(parseMarkdown(text)[0])
    expect(block('```mermaid\nflowchart TD\nA-->B\n```')).toBe(true)
    expect(block('```mermaid\nflowchart TD\nA--')).toBe(false)
    expect(block('```js\nconst a = 1\n```')).toBe(false)
    expect(block('```MMD\nflowchart TD\nA-->B\n```')).toBe(true)
    expect(block('```mermaid\n\n```')).toBe(false)
  })

  it('returns an image URL with its size', async () => {
    const result = await renderMermaid('flowchart TD\n  V[Voice input] --> M[Coordinator]')
    expect(result.src).toMatch(/^data:image\/svg\+xml/)
    expect(decodeURIComponent(result.src)).toContain('Voice input')
    expect(result.width).toBeGreaterThan(0)
    expect(result.height).toBeGreaterThan(0)
  })

  it('rejects invalid source, then still draws valid source', async () => {
    for (const source of ['flowchart TD\n  A[open -->', 'flowchart TD\n  A@{ shape: NONEXISTENT } --> B', 'not a diagram']) {
      expect(isSourceError(await renderMermaid(source).catch(error => error))).toBe(true)
    }
    expect(isSourceError(new TypeError('Failed to fetch dynamically imported module'))).toBe(false)
    await expect(renderMermaid('sequenceDiagram\n  A->>B: hi')).resolves.toBeTruthy()
  })

  it('keeps diagrams drawn together separate and remembers them', async () => {
    const sources = ['flowchart TD\n  A[First one] --> B', '%%{init: {"theme": "forest"}}%%\npie\n  "Second one": 1', 'flowchart TD\n  A[broken -->', 'flowchart LR\n  C[Fourth one] --> D']
    const results = await Promise.allSettled(sources.map(source => renderMermaid(source)))
    expect(results.map(result => result.status)).toEqual(['fulfilled', 'fulfilled', 'rejected', 'fulfilled'])
    expect(decodeURIComponent(results[0].value.src)).toContain('First one')
    expect(decodeURIComponent(results[3].value.src)).toContain('Fourth one')
    expect(cachedMermaid(sources[0])).toBe(results[0].value)
    expect(cachedMermaid(sources[2])).toBe(null)
  })

  it('skips a diagram cancelled while it waited', async () => {
    const source = 'flowchart TD\n  A[Left behind] --> B'
    const [skipped, drawn] = await Promise.all([renderMermaid(source, () => true), renderMermaid('flowchart TD\n  A[Still here] --> B')])
    expect(skipped).toBe(null)
    expect(cachedMermaid(source)).toBe(null)
    expect(drawn.src).toContain('Still%20here')
  })

  it('drops characters that would break the image', async () => {
    const { src } = await renderMermaid('flowchart TD\n  A[red \u001b text \ud800] --> B')
    expect(decodeURIComponent(src)).not.toMatch(/[\u0000-\u0008\u000b\u000c\u000e-\u001f]/)
  })
})
