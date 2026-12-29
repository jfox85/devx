// Match only a registered file, on this origin. A lookalike URL on another
// host must remain an ordinary external link, never open a trusted preview.
export function artifactForHref(href, artifacts, origin) {
  try {
    const target = new URL(href, origin)
    if (!['http:', 'https:'].includes(target.protocol) || target.origin !== origin) return null
    return artifacts.find(artifact => {
      const registered = new URL(artifact.linkURL || artifact.url, origin)
      return registered.origin === origin && target.pathname === registered.pathname && target.search === registered.search
    }) || null
  } catch { return null }
}

// Prose/inline-code local references only. Callers exclude fenced code and use
// artifactForHref for URLs. Match complete registered paths, never a basename
// guess; an external URL containing the same suffix is deliberately rejected.
export function artifactReferences(text, artifacts) {
  if (typeof text !== 'string' || !Array.isArray(artifacts)) return []
  const paths = new Map()
  for (const artifact of artifacts) {
    const file = artifact?.file
    if (typeof file !== 'string' || !validLocalPath(file) || file.startsWith('/')) continue
    paths.set('.artifacts/' + file, artifact)
    // A directory-qualified registered file is unambiguous enough to reference
    // directly. A plain filename could be ordinary prose, so never infer it.
    if (file.includes('/')) paths.set(file, artifact)
  }
  const found = [], seen = new Set()
  for (const chunk of text.matchAll(/[^\s`"'<>]+/gu)) {
    // Brackets in an external URL must not expose a matching local suffix.
    if (/[a-z][a-z\d+.-]*:/iu.test(chunk[0])) continue
    for (const match of chunk[0].matchAll(/[^()[\]{},;!]+/gu)) {
      let candidate = match[0]
      // Sentence punctuation may immediately follow a referenced filename.
      // Try the literal first so names ending with a dot still work.
      let artifact = matchLocal(candidate, paths)
      if (!artifact) artifact = matchLocal(candidate.replace(/[.:]+$/u, ''), paths)
      if (artifact && !seen.has(artifact.id || artifact)) {
        seen.add(artifact.id || artifact)
        found.push(artifact)
      }
    }
  }
  return found
}

function validLocalPath(path) {
  if (!path || /[\\:%?#\u0000-\u0020\u007f]/u.test(path)) return false
  const parts = path.startsWith('/') ? path.slice(1).split('/') : path.split('/')
  return parts.every(part => part && part !== '.' && part !== '..')
}

function matchLocal(path, paths) {
  if (path.startsWith('./')) path = path.slice(2)
  if (!validLocalPath(path)) return null
  // The list API does not expose a trusted worktree root. An absolute
  // suffix could refer to another session's file, so leave it literal.
  if (path.startsWith('/')) return null
  return paths.get(path) || null
}
