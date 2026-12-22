// guessProject returns the project a prompt names, or '' when it names none or
// several. Measured on 544 of the owner's real prompts: the last-used project
// was right for 30%; following a single named project fixed 88 and broke 14.
//
// names maps alias -> display name. skip lists catch-all projects (scratch),
// which nobody names. "devx" is skipped too: prompts mention it as the tool.
const words = s => (s || '').toLowerCase().replace(/[^a-z0-9]+/g, ' ').trim()

export function guessProject(prompt, projects, names = {}, skip = []) {
  // Links, paths and file names mention projects without being about them.
  const text = ` ${words((prompt || '').replace(/https?:\/\/\S+|\S*[/@]\S*|\.\w+/g, ' '))} `
  const hits = []
  for (const alias of projects) {
    if (alias === 'devx' || skip.includes(alias)) continue
    const forms = new Set()
    for (const form of [words(alias), words(names[alias])]) {
      if (form) forms.add(form).add(form.replaceAll(' ', ''))
    }
    for (const form of forms) {
      for (let at = text.indexOf(` ${form} `); at >= 0; at = text.indexOf(` ${form} `, at + 1)) {
        hits.push({ alias, start: at, end: at + form.length + 1 })
      }
    }
  }
  // "ToneClone CLI" is that project, not ToneClone as well.
  hits.sort((a, b) => (b.end - b.start) - (a.end - a.start))
  const kept = []
  for (const hit of hits) {
    if (!kept.some(k => k.alias !== hit.alias && hit.start < k.end && k.start < hit.end)) kept.push(hit)
  }
  const found = new Set(kept.map(k => k.alias))
  return found.size === 1 ? [...found][0] : ''
}
