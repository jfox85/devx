import {it,expect} from 'vitest'
import {markdownPreview,MARKDOWN_PREVIEW_CHARACTERS} from '../artifacts/markdownPreview.js'
it('falls back to bounded plain text for large files and many-line documents',()=>{
 for(const source of ['x'.repeat(32*1024*1024),'+--+\n'.repeat(100000)]){
  const started=performance.now(),preview=markdownPreview(source)
  expect(preview.plain).toBe(true);expect(preview.truncated).toBe(true);expect(preview.blocks).toEqual([])
  expect(preview.text.length).toBeLessThanOrEqual(MARKDOWN_PREVIEW_CHARACTERS);expect(preview.text.split('\n').length).toBeLessThanOrEqual(2000)
  expect(performance.now()-started).toBeLessThan(300)
 }
})
it('keeps ordinary Markdown tables rendered and long inline input literal',()=>{
 expect(markdownPreview('| A | B |\n|---|---|\n| One | Two |').blocks[0].type).toBe('table')
 const source='['.repeat(20000),preview=markdownPreview(source)
 expect(preview.plain).toBe(true);expect(preview.truncated).toBe(false);expect(preview.text).toBe(source)
})
it('normalizes CR and CRLF before applying line budgets',()=>{
 const source=Array(8).fill('# x\r'.repeat(4095)).join('\n')
 const preview=markdownPreview(source)
 expect(preview.plain).toBe(true)
 expect(preview.text.split('\n').length).toBeLessThanOrEqual(2000)
 expect(preview.text).not.toContain('\r')
 expect(markdownPreview('# x\r\nparagraph').blocks).toEqual(markdownPreview('# x\nparagraph').blocks)
})
