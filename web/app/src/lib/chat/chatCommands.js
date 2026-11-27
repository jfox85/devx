// A slash command is never implicitly downgraded into model input.
export function slashName(text) { return /^\s*\/([^\s]*)/.exec(text || '')?.[1] ?? null }
export function commandMatches(text, commands = []) {
 const name=slashName(text) ?? String(text || '').replace(/^\//,'')
 return commands.filter(command=>command.name?.toLowerCase().includes(name.toLowerCase())).slice(0,6)
}
export function classifySlash(text,commands=[]) {
 const name=slashName(text)
 if(name===null)return 'message'
 const command=commands.find(c=>c.name===name)
 return !command?'unknown':command.native?'native':'terminal'
}
