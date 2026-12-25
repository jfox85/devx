// Ranks project aliases against a typed query for the new-session project
// picker. Every project matches an empty query (original order). Otherwise a
// project matches when the query's characters appear in order; prefix matches
// rank first, then substring matches, then scattered (subsequence) matches.
export function filterProjects(projects, query) {
  const q = (query || '').trim().toLowerCase()
  if (!q) return projects.slice()
  const scored = []
  projects.forEach((p, index) => {
    const name = p.toLowerCase()
    let rank
    if (name.startsWith(q)) rank = 0
    else if (name.includes(q)) rank = 1
    else if (isSubsequence(q, name)) rank = 2
    else return
    scored.push({ p, rank, index })
  })
  scored.sort((a, b) => a.rank - b.rank || a.index - b.index)
  return scored.map(s => s.p)
}

function isSubsequence(q, s) {
  let i = 0
  for (const ch of s) {
    if (ch === q[i]) i++
    if (i === q.length) return true
  }
  return false
}

// Agent hotkey: Alt/Option + 1-9 picks the Nth agent. Uses e.code because
// Option+digit on macOS reports a symbol (¡, ™, …) as e.key. Cmd/Ctrl+digit
// are left alone: browsers reserve them for switching tabs.
export function agentHotkeyIndex(e) {
  if (!e.altKey || e.metaKey || e.ctrlKey || e.shiftKey) return -1
  const m = /^Digit([1-9])$/.exec(e.code || '')
  return m ? Number(m[1]) - 1 : -1
}
