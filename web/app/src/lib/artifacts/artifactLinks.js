// Match only a registered file, on this origin. A lookalike URL on another
// host must remain an ordinary external link, never open a trusted preview.
export function artifactForHref(href, artifacts, origin) {
  try {
    const target = new URL(href, origin)
    if (!['http:', 'https:'].includes(target.protocol) || target.origin !== origin) return null
    return artifacts.find(artifact => {
      const registered = new URL(artifact.url, origin)
      return registered.origin === origin && target.pathname === registered.pathname && target.search === registered.search
    }) || null
  } catch { return null }
}
