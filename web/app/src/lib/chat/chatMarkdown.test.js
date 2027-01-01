import { describe, it, expect } from 'vitest'
import { parseMarkdown, parseInline, safeHref, groupMessages, parseUserText } from './chatMarkdown.js'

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
    expect(blocks).toEqual([{ type: 'code', lang: '', text: 'partial line', open: true }])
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

describe('table blocks',()=>{
 const flatten=inline=>inline.map(token=>token.text||'').join('')
 it('parses GFM alignment, inline markup, code pipes and escaped pipes without HTML',()=>{
  const blocks=parseMarkdown(['| **Name** | Value | Code |','| :--- | ---: | :---: |','| [docs](https://example.com) | a \\| b | `x|y` |'].join('\n'))
  expect(blocks).toHaveLength(1);expect(blocks[0].type).toBe('table');expect(blocks[0].align).toEqual(['left','right','center']);expect(blocks[0].headers[0]).toEqual([{type:'strong',text:'Name'}]);expect(flatten(blocks[0].rows[0][1])).toBe('a | b');expect(blocks[0].rows[0][2]).toEqual([{type:'code',text:'x|y'}]);expect(blocks[0].rows[0][0][0].href).toBe('https://example.com/')
 })
 it('handles optional outside pipes, single columns and short rows conservatively',()=>{
  expect(parseMarkdown('A | B\n--- | ---\none | two')[0].rows[0].map(flatten)).toEqual(['one','two'])
  const one=parseMarkdown('| Only |\n| --- |\n| value |')[0];expect(one.headers).toHaveLength(1);expect(one.rows[0].map(flatten)).toEqual(['value'])
  const short=parseMarkdown('| A | B | C |\n| --- | --- | --- |\n| one | two |')[0];expect(short.rows[0].map(flatten)).toEqual(['one','two',''])
 })
 it('preserves extra columns and overly wide tables verbatim rather than silently dropping data',()=>{
  const ragged='| A | B |\n| --- | --- |\n| one | two | EXTRA |';expect(parseMarkdown(ragged)).toEqual([{type:'preformatted',text:ragged}])
  const header='|'+Array.from({length:65},(_,i)=>' c'+i+' |').join(''),separator='|'+Array(65).fill(' --- |').join(''),wide=header+'\n'+separator;expect(parseMarkdown(wide)).toEqual([{type:'preformatted',text:wide}])
 })
 it('separates adjacent prose, streams incomplete delimiters safely and preserves fenced code',()=>{
  const blocks=parseMarkdown('Before\n| A | B |\n| --- | --- |\n| 1 | 2 |\n\nAfter');expect(blocks.map(block=>block.type)).toEqual(['para','table','para'])
  expect(parseMarkdown('| A | B |\n| --- | :')[0].type).toBe('para');expect(parseMarkdown('| A | B |\n| --- | --- |')[0].rows).toEqual([])
  const code='| A | B |\n| --- | --- |\n| 1 | 2 |';expect(parseMarkdown('```text\n'+code+'\n```')).toEqual([{type:'code',lang:'text',text:code}])
  expect(parseMarkdown('Title\n---').some(block=>block.type==='table')).toBe(false)
 })
 it('preserves clear ASCII and Unicode boxes and aligned dashed tables as exact monospaced text',()=>{
  for(const text of ['+------+-------+\n| Name | State |\n+------+-------+\n| A    | ready |\n+------+-------+','┌──────┬───────┐\n│ Name │ State │\n├──────┼───────┤\n│ A    │ ready │\n└──────┴───────┘','Name      State\n--------  ------\nreviewer  ready '])expect(parseMarkdown(text)).toEqual([{type:'preformatted',text}])
  expect(parseMarkdown('Alice  likes coffee\nBob    prefers tea')[0].type).toBe('para')
 })
 it('bounds semantic row counts and keeps overflow content intact',()=>{
  const rows=Array.from({length:520},(_,i)=>'| value-'+i+' |'),blocks=parseMarkdown(['| Header |','| --- |',...rows].join('\n'));expect(blocks[0].rows).toHaveLength(512);expect(blocks[1]).toEqual({type:'preformatted',text:rows.slice(512).join('\n')})
 })
})

describe('table and code edge cases',()=>{
 it('keeps multi-backtick literal pipes and embedded backticks as one code span',()=>{
  const table=parseMarkdown('| Name | Code |\n| --- | --- |\n| a | ``x`|y`` |')[0];expect(table.rows[0][1]).toEqual([{type:'code',text:'x`|y'}]);expect(parseInline('``x`y')).toEqual([{type:'text',text:'``x`y'}]);expect(parseInline('` a `')).toEqual([{type:'code',text:'a'}])
 })
 it('recognizes rounded box borders and a streaming box ending at a newline',()=>{
  const rounded='╭───┬───╮\n│ A │ B │\n╰───┴───╯';expect(parseMarkdown(rounded)).toEqual([{type:'preformatted',text:rounded}]);const partial='+---+---+\n| A | B |';expect(parseMarkdown(partial+'\n')[0]).toEqual({type:'preformatted',text:partial})
 })
 it('bounds total semantic cells as well as rows while preserving overflow',()=>{
  const columns=32,head='|'+Array(columns).fill(' Head |').join(''),separator='|'+Array(columns).fill(' --- |').join(''),row='|'+Array(columns).fill(' value |').join('');const blocks=parseMarkdown([head,separator,...Array(140).fill(row)].join('\n'));expect(blocks[0].rows.length*columns).toBeLessThanOrEqual(4096);expect(blocks[1].text.split('\n')).toHaveLength(12)
 })
})

// GFM example 199 permits delimiter cells containing a single hyphen.
it('accepts short GFM delimiters with optional alignment colons',()=>{
 const table=parseMarkdown('| abc | defghi |\n:-: | -----------:\nbar | baz')[0]
 expect(table.type).toBe('table');expect(table.align).toEqual(['center','right'])
 expect(table.rows[0]).toEqual([[{type:'text',text:'bar'}],[{type:'text',text:'baz'}]])
})


describe('artifact-root relative links', () => {
  it('links bare and markdown artifact paths without accepting arbitrary relative routes', () => {
    const path='/sessions/demo/artifacts/report.html'
    expect(parseInline(`[Report](${path})`)).toEqual([{type:'link',text:'Report',href:path}])
    expect(parseUserText(path)).toEqual([{type:'link',text:path,href:path}])
    expect(safeHref('/api/settings')).toBeNull()
    expect(safeHref('//evil.example/sessions/demo/artifacts/a.png')).toBeNull()
    expect(safeHref('/sessions/demo/artifacts/../../../api/settings')).toBeNull()
  })
})

it('parses border-only runs without rescanning the entire suffix',()=>{
 const text='+--+\n'.repeat(20000),started=performance.now()
 const blocks=parseMarkdown(text)
 expect(blocks.map(block=>block.text||block.inline?.map(t=>t.text||'').join('')).join('\n')+'\n').toBe(text)
 expect(performance.now()-started).toBeLessThan(1200)
})
