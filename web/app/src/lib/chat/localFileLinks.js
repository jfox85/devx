// Local file links in chat replies. agy (and sometimes Pi) links files it
// wrote as [plan.md](file:///Users/…/plan.md). The browser can't open those,
// so the chat turns them into previews served by /api/pi-chat/file, which only
// allows files under the session worktree (and agy's conversation folder).
//
// The href kept in the token is a `devx-file:` marker carrying the absolute
// path. It is never put in an <a href>; ChatView renders a button instead.

const MARKER = 'devx-file:'
const PREVIEWABLE = /\.(png|jpe?g|gif|webp|mp4|webm|mov|pdf|md|txt|log|diff|patch|json|csv|ya?ml|toml|go|m?js|tsx?|jsx|py|sh|kt|swift|css|sql|svelte|html)$/i
// Served as text/plain by /api/pi-chat/file, so the viewer shows them as text.
const TEXT = /\.(txt|log|diff|patch|json|csv|ya?ml|toml|go|m?js|tsx?|jsx|py|sh|kt|swift|css|sql|svelte|html)$/i

// localFileHref accepts file:///abs/path (optionally with #L10-L20) and
// returns the marker href, or null for anything else.
export function localFileHref(raw) {
  if (typeof raw !== 'string' || raw.length > 4096 || !/^file:\/\/\//i.test(raw) || /[\u0000-\u001f\u007f\\]/.test(raw)) return null
  // URL parsing would silently resolve dot segments; refuse them instead.
  if (/\/\.{1,2}(?:[/#?]|$)/.test(raw.replace(/#.*$/, ''))) return null
  let url
  try { url = new URL(raw) } catch { return null }
  if (url.protocol !== 'file:' || url.host || url.search) return null
  let path
  try { path = decodeURIComponent(url.pathname) } catch { return null }
  if (!path.startsWith('/') || path.includes('\u0000') || path.split('/').some(part => part === '..' || part === '.')) return null
  return MARKER + path
}

export function localFilePath(href) {
  return typeof href === 'string' && href.startsWith(MARKER) ? href.slice(MARKER.length) : null
}

export function isPreviewableFile(path) {
  return typeof path === 'string' && PREVIEWABLE.test(path)
}

// localFileItem builds the artifact-viewer entry for a linked local file.
export function localFileItem(path, title, query) {
  const file = path.split('/').pop() || 'file'
  const params = new URLSearchParams(query)
  params.set('path', path)
  return {
    id: 'local:' + path,
    title: title && title !== path && !/^file:\/\//i.test(title) ? title : file,
    file,
    url: '/api/pi-chat/file?' + params.toString(),
    // 'log' makes the viewer render any served code/config file as text.
    type: /\.md$/i.test(file) ? 'markdown' : TEXT.test(file) ? 'log' : 'file',
    localFile: path,
    chatFile: { session: params.get('name'), window: params.get('window'), instance: params.get('instance'), path },
  }
}

// localFileLinks walks parsed markdown and returns each distinct previewable
// local file link, in order. Code blocks and spans are skipped.
export function localFileLinks(blocks, limit = 12) {
  const found = new Map()
  const visit = value => {
    if (found.size >= limit) return
    if (Array.isArray(value)) { value.forEach(visit); return }
    if (!value || typeof value !== 'object' || value.type === 'code') return
    if (value.type === 'link') {
      const path = localFilePath(value.href)
      if (path && isPreviewableFile(path) && !found.has(path)) found.set(path, { path, title: value.text })
      return
    }
    Object.values(value).forEach(visit)
  }
  visit(blocks)
  return [...found.values()]
}
