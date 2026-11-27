import { describe, it, expect } from 'vitest'
import { parseMarkdown, parseInline, safeHref, groupMessages } from './chatMarkdown.js'

describe('parseMarkdown', () => {
  it('keeps HTML as literal text (never markup)', () => {
    const blocks = parseMarkdown('<img src=x onerror=alert(1)> **hi**')
    expect(blocks).toHaveLength(1)
    expect(blocks[0].type).toBe('para')
    expect(blocks[0].inline[0]).toEqual({ type: 'text', text: '<img src=x onerror=alert(1)> ' })
    expect(blocks[0].inline[1]).toEqual({ type: 'strong', text: 'hi' })
  })

  it('parses fenced code with a language and preserves content verbatim', () => {
    const blocks = parseMarkdown('before\n```js\nconst a = "<b>"\n  indented\n```\nafter')
    expect(blocks.map(b => b.type)).toEqual(['para', 'code', 'para'])
    expect(blocks[1]).toEqual({ type: 'code', lang: 'js', text: 'const a = "<b>"\n  indented' })
  })

  it('treats an unterminated fence (streaming) as code to the end', () => {
    const blocks = parseMarkdown('```\npartial line')
    expect(blocks).toEqual([{ type: 'code', lang: '', text: 'partial line' }])
  })

  it('parses headings, lists, quotes and rules', () => {
    const blocks = parseMarkdown('# Title\n\n- one\n- two\n\n1. first\n2. second\n\n> quoted\n\n---')
    expect(blocks.map(b => b.type)).toEqual(['heading', 'list', 'list', 'quote', 'hr'])
    expect(blocks[0].level).toBe(1)
    expect(blocks[1].ordered).toBe(false)
    expect(blocks[1].items).toHaveLength(2)
    expect(blocks[2].ordered).toBe(true)
  })

  it('preserves single line breaks inside a paragraph', () => {
    const [p] = parseMarkdown('line one\nline two')
    expect(p.inline.map(t => t.type)).toEqual(['text', 'br', 'text'])
  })

  it('handles empty / non-string input', () => {
    expect(parseMarkdown('')).toEqual([])
    expect(parseMarkdown(undefined)).toEqual([])
  })
})

describe('parseInline', () => {
  it('parses inline code without interpreting markdown inside it', () => {
    expect(parseInline('run `a **b**` now')).toEqual([
      { type: 'text', text: 'run ' },
      { type: 'code', text: 'a **b**' },
      { type: 'text', text: ' now' },
    ])
  })

  it('only links safe http(s)/mailto URLs', () => {
    expect(parseInline('[x](https://example.com/a)')).toEqual([{ type: 'link', text: 'x', href: 'https://example.com/a' }])
    expect(parseInline('[x](javascript:alert(1))')[0].type).toBe('text')
    expect(parseInline('[x](data:text/html,hi)')[0].type).toBe('text')
  })
})

describe('safeHref', () => {
  it('rejects non-web schemes', () => {
    expect(safeHref('https://a.b')).toBe('https://a.b/')
    expect(safeHref('mailto:a@b.c')).toBe('mailto:a@b.c')
    expect(safeHref('JaVaScRiPt:alert(1)')).toBe(null)
    expect(safeHref('/relative')).toBe(null)
  })
})

describe('groupMessages', () => {
  it('collapses consecutive tool messages into one group keyed by the first id', () => {
    const items = groupMessages([
      { id: 'u1', role: 'user', text: 'hi' },
      { id: 't1', role: 'tool', name: 'read', text: 'ok' },
      { id: 't2', role: 'tool', name: 'bash', text: 'boom', error: true, streaming: true },
      { id: 'a1', role: 'assistant', text: 'done' },
    ])
    expect(items.map(i => i.kind)).toEqual(['message', 'tools', 'message'])
    expect(items[1].id).toBe('tools:t1')
    expect(items[1].tools).toHaveLength(2)
    expect(items[1].running).toBe(true)
    expect(items[1].errors).toBe(1)
  })

  it('produces unique keys even for duplicate or missing ids', () => {
    const items = groupMessages([
      { id: 'x', role: 'user', text: 'a' },
      { id: 'x', role: 'assistant', text: 'b' },
      { role: 'assistant', text: 'c' },
      null,
    ])
    const keys = items.map(i => i.id)
    expect(new Set(keys).size).toBe(3)
  })
})
