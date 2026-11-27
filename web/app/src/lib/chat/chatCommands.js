// A slash command is never implicitly downgraded into model input.
export function slashName(text) { return /^\s*\/([^\s]*)/.exec(text || '')?.[1] ?? null }
export function commandMatches(text, commands = []) {
 const name=slashName(text) ?? String(text || '').replace(/^\//,'')
 const query=name.toLowerCase()
 return commands.filter(command=>command.name?.toLowerCase().includes(query)).sort((a,b)=>Number(!a.name.toLowerCase().startsWith(query))-Number(!b.name.toLowerCase().startsWith(query))).slice(0,6)
}
export function classifySlash(text,commands=[]) {
 const name=slashName(text)
 if(name===null)return 'message'
 const command=commands.find(c=>c.name===name)
 return !command?'unknown':command.native?'native':'terminal'
}

// Show name completions only before arguments, never inside a multiline prompt.
export function isCommandPrefix(text) { return /^[ \t]*\/[^\s]*$/.test(text || '') }
export function commandDocumentation(text, commands=[]) {
 const name=slashName(text)
 return name ? commands.find(command=>command.name===name) || null : null
}
