import { describe, it, expect } from 'vitest'
import { parseMarkdown } from './chatMarkdown.js'
import { isMermaid, renderMermaid } from './mermaid.js'

describe('mermaid chat blocks', () => {
  it('recognizes only finished mermaid fences', () => {
    const block = text => isMermaid(parseMarkdown(text)[0])
    expect(block('```mermaid\nflowchart TD\nA-->B\n```')).toBe(true)
    expect(block('```mermaid\nflowchart TD\nA--')).toBe(false)
    expect(block('```js\nconst a = 1\n```')).toBe(false)
  })

  it('returns an image URL with its size', async () => {
    const result = await renderMermaid('flowchart TD\n  V[Voice input] --> M[Coordinator]')
    expect(result.src).toMatch(/^data:image\/svg\+xml/)
    expect(decodeURIComponent(result.src)).toContain('Voice input')
    expect(result.width).toBeGreaterThan(0)
    expect(result.height).toBeGreaterThan(0)
  })

  it('rejects invalid source, then still draws valid source', async () => {
    await expect(renderMermaid('flowchart TD\n  A[open -->')).rejects.toThrow()
    await expect(renderMermaid('sequenceDiagram\n  A->>B: hi')).resolves.toBeTruthy()
  })
})
