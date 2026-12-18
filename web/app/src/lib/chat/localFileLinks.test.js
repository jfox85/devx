import { describe, it, expect } from 'vitest'
import { localFileHref, localFilePath, localFileLinks, localFileItem, isPreviewableFile } from './localFileLinks.js'
import { parseMarkdown, parseInline, safeHref } from './chatMarkdown.js'

describe('local file links', () => {
  it('accepts absolute file:/// links only', () => {
    expect(localFileHref('file:///Users/me/a%20b.md#L3-L9')).toBe('devx-file:/Users/me/a b.md')
    for (const bad of ['file://host/a.md', 'file:///a/../b.md', 'file:///a/./b.md', 'file:///a.md?x=1', 'http://x/a.md', '/a.md', 'file:///a\\b.md', 'file:///a%00.md'])
      expect(localFileHref(bad), bad).toBeNull()
    expect(localFilePath('devx-file:/a.md')).toBe('/a.md')
    expect(localFilePath('https://x')).toBeNull()
    // Never a navigable href anywhere else.
    expect(safeHref('file:///etc/passwd')).toBeNull()
    expect(safeHref('devx-file:/etc/passwd')).toBeNull()
  })
  it('parses explicit links into tokens and collects previewable files once', () => {
    const tokens = parseInline('[plan](file:///w/plan.md) bare file:///w/x.md')
    expect(tokens[0]).toEqual({ type: 'link', text: 'plan', href: 'devx-file:/w/plan.md' })
    expect(tokens.some(t => t.type === 'link' && t.href.includes('x.md'))).toBe(false)
    const blocks = parseMarkdown('[a](file:///w/a.png) [a again](file:///w/a.png) [bin](file:///w/a.bin)\n\n```\n[c](file:///w/c.md)\n```')
    expect(localFileLinks(blocks)).toEqual([{ path: '/w/a.png', title: 'a' }])
    expect(isPreviewableFile('/w/x.PNG')).toBe(true)
    expect(isPreviewableFile('/w/x.exe')).toBe(false)
  })
  it('builds viewer items with the chat file endpoint', () => {
    const item = localFileItem('/w/docs/plan.md', 'file:///w/docs/plan.md', { name: 's', window: '1', instance: 'i' })
    expect(item).toMatchObject({ id: 'local:/w/docs/plan.md', title: 'plan.md', file: 'plan.md', type: 'markdown', localFile: '/w/docs/plan.md' })
    expect(item.url).toBe('/api/pi-chat/file?name=s&window=1&instance=i&path=%2Fw%2Fdocs%2Fplan.md')
    expect(item.chatFile).toEqual({ session: 's', window: '1', instance: 'i', path: '/w/docs/plan.md' })
  })
  it('classifies served code and config files as text previews', async () => {
    const { renderKind, isViewable } = await import('../artifacts/artifactKinds.js')
    const q = { name: 's', window: '0', instance: 'i' }
    for (const f of ['a.go', 'a.py', 'a.yaml', 'a.sql', 'a.tsx', 'a.jsx', 'a.html']) expect(renderKind(localFileItem('/w/' + f, '', q)), f).toBe('text')
    expect(renderKind(localFileItem('/w/a.md', '', q))).toBe('text')
    expect(renderKind(localFileItem('/w/a.png', '', q))).toBe('image')
    expect(renderKind(localFileItem('/w/a.pdf', '', q))).toBe('iframe')
    expect(isViewable(localFileItem('/w/a.tsx', '', q))).toBe(true)
  })
})
