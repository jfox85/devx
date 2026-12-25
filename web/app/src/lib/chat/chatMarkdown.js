// Minimal, dependency-free Markdown → token tree for Pi chat.
//
// Safety model: this never produces HTML strings. It returns plain data that
// ChatView renders with Svelte text interpolation, so any `<tag>` in a
// message is displayed literally. The only attribute derived from message
// content is a link href, which must pass safeHref() (http/https/mailto or
// a scoped same-origin artifact path).
//
// Supported: fenced code (``` / ~~~, unterminated fences render as code so
// streaming output looks right), ATX headings, -/*/+ and 1. lists, > quotes,
// horizontal rules, paragraphs with hard line breaks, inline `code`,
// **strong**, *em*, [text](url), bare http(s) URLs and DevX artifact paths.

const FENCE = /^ {0,3}(`{3,}|~{3,})\s*([^\s`]*)[^`]*$/
const HEADING = /^ {0,3}(#{1,6})\s+(.*?)\s*#*\s*$/
const HR = /^ {0,3}([-*_])(?:\s*\1){2,}\s*$/
const QUOTE = /^ {0,3}>\s?(.*)$/
const BULLET = /^ {0,3}([-*+])\s+(.*)$/
const ORDERED = /^ {0,3}(\d{1,9})[.)]\s+(.*)$/
const CONTINUATION = /^ {2,}\S/

import { webLinkHref, unescapeLinkURL } from './chatLinks.js'
import { localFileHref } from './localFileLinks.js'

export function safeHref(raw) {
  if(typeof raw!=='string')return null
  // Only artifact-root relative paths are linkified; never arbitrary app routes.
  if (/^\/sessions\/[^/]+\/artifacts\//.test(raw) && !/[\u0000-\u0020\u007f\\]/.test(raw)) {
    try { const url = new URL(raw, 'https://devx.invalid'); if (/^\/sessions\/[^/]+\/artifacts\//.test(url.pathname)) return raw } catch {}
  }
  // Preserve existing explicit mail links; mail addresses are not autolinked.
  if(/^mailto:/i.test(raw)&&!/[\u0000-\u0020\u007f]/.test(raw)){try{return new URL(raw).href}catch{return null}}
  return webLinkHref(raw)
}

function pushText(tokens, text) {
  if (!text) return
  const last = tokens[tokens.length - 1]
  if (last && last.type === 'text') last.text += text
  else tokens.push({ type: 'text', text })
}
function bareURL(text,index) {
  const absolute=/^https?\\?:\/\//i.test(text.slice(index,index+9)), artifact=/^\/sessions\/[^/\s]+\/artifacts\//.test(text.slice(index))
  if ((!absolute && !artifact) || index>0 && (absolute ? /[\w@]/ : /[\w@/]/).test(text[index-1])) return null
  const match=/^[^\s<>"'`]+/.exec(text.slice(index));if(!match)return null
  let raw=match[0]
  const counts={};for(const ch of raw)if('()[]{}'.includes(ch))counts[ch]=(counts[ch]||0)+1
  while(raw){
    if(/[.,;:!?]$/.test(raw)){raw=raw.slice(0,-1);continue}
    const close=raw.at(-1),open={')':'(',']':'[','}':'{'}[close]
    if(open&&(counts[close]||0)>(counts[open]||0)){counts[close]--;raw=raw.slice(0,-1);continue}
    break
  }
  return raw?{raw,end:index+raw.length,href:safeHref(unescapeLinkURL(raw))}:null
}
function markdownLink(text,index,separator){
  if(text[index]!=='[')return null
  if(!separator)return null
  const {labelEnd,opening}=separator
  if(text.slice(index,labelEnd).includes('\n'))return null
  const escaped=opening.startsWith('\\'),rawStart=labelEnd+1+opening.length
  let depth=1,end=rawStart,rawEnd=end
  for(;end<text.length;end++){
    if(text[end]==='\\'){
      if(escaped&&text[end+1]==='(')depth++
      if(escaped&&text[end+1]===')'&&!--depth){rawEnd=end;end++;break}
      end++;continue
    }
    if(text[end]==='(')depth++
    if(text[end]===')'&&!--depth){rawEnd=end;break}
    if(/\s/.test(text[end]))return {end}
  }
  if(depth)return {end:text.length}
  const raw=text.slice(rawStart,rawEnd)
  // Explicit [label](file:///…) links become local-file tokens (never <a href>).
  const unescaped=unescapeLinkURL(raw)
  return {end:end+1,rawStart,rawEnd,text:text.slice(index+1,labelEnd),href:safeHref(unescaped)??localFileHref(unescaped)}
}
function parseInlineText(text,format=true,depth=0) {
  const tokens=[];if(typeof text!=='string')return tokens
  // Cache the next separator so repeated unmatched '[' characters do not
  // rescan the rest of a long streaming message on every character.
  let separator=null,searchedThrough=-1
  const linkAt=index=>{
    if(text[index]!=='[')return null
    if(index>searchedThrough){
      const match=/\]((?:\\)?\()/.exec(text.slice(index+1))
      separator=match?{labelEnd:index+1+match.index,opening:match[1]}:null
      searchedThrough=separator?.labelEnd??text.length
    }
    return markdownLink(text,index,separator)
  }
  for(let index=0;index<text.length;){
    if(text[index]==='\n'){tokens.push({type:'br'});index++;continue}
    // Recognize link wrappers before looking for emphasis delimiters: URLs may
    // themselves contain stars, and copied reports can escape the wrappers.
    if(format){
      const marker=text.startsWith('\\*\\*',index)?'\\*\\*':text.startsWith('**',index)?'**':text[index]==='*'?'*':null
      const wrapped=marker&&linkAt(index+marker.length)
      if(wrapped?.href&&text.startsWith(marker,wrapped.end)){
        tokens.push({type:marker==='*'?'em':'strong',text:text.slice(index+marker.length,wrapped.end),inline:[{type:'link',text:wrapped.text,href:wrapped.href}]})
        index=wrapped.end+marker.length;continue
      }
    }
    const link=linkAt(index)
    if(link){
      if(link.href){
        if(!format)pushText(tokens,text.slice(index,link.rawStart))
        tokens.push({type:'link',text:format?link.text:text.slice(link.rawStart,link.rawEnd),href:link.href})
        if(!format)pushText(tokens,text.slice(link.rawEnd,link.end))
      }else pushText(tokens,text.slice(index,link.end))
      index=link.end;continue
    }
    const bare=bareURL(text,index)
    if(bare){if(bare.href)tokens.push({type:'link',text:bare.raw,href:bare.href});else pushText(tokens,bare.raw);index=bare.end;continue}
    if(format&&text[index]==='\\'&&unescapeLinkURL(text.slice(index,index+2))!==text.slice(index,index+2)){pushText(tokens,text[index+1]);index+=2;continue}
    if(format&&text[index]==='*'){
      const strong=/^\*\*([^*\n]+?)\*\*/.exec(text.slice(index)),em=!strong&&/^\*([^*\s](?:[^*\n]*[^*\s])?)\*/.exec(text.slice(index))
      if(strong||em){const match=strong||em;const inline=depth<8?parseInline(match[1],depth+1):[];tokens.push({type:strong?'strong':'em',text:match[1],...(inline.some(t=>t.type!=='text')||inline.length&&inline.map(t=>t.text).join('')!==match[1]?{inline}:{})});index+=match[0].length;continue}
    }
    pushText(tokens,text[index++])
  }
  return tokens
}

// User prose keeps its formatting literal, while code fences/spans stay unlinked.
export function parseUserText(source) {
  if(typeof source!=='string'||!source)return []
  const tokens=[];let fence=null,span=0
  const literal=text=>{for(const [index,part] of text.split('\n').entries()){if(index)tokens.push({type:'br'});pushText(tokens,part)}}
  const lines=source.split('\n')
  for(let lineIndex=0;lineIndex<lines.length;lineIndex++){
    if(lineIndex)tokens.push({type:'br'})
    const line=lines[lineIndex],marker=FENCE.exec(line)
    let start=0,index=0
    if(span){const end=codeEnd(line,0,span);if(end<0){literal(line);continue};start=index=end+span;literal(line.slice(0,start));span=0}
    if(fence){literal(line);if(new RegExp('^ {0,3}'+fence[0]+'{'+fence.length+',} *$').test(line))fence=null;continue}
    if(marker&&start===0){fence=marker[1];literal(line);continue}
    while(index<line.length){
      if(line[index]!=='`'){index++;continue}
      let length=1;while(line[index+length]==='`')length++
      const end=codeEnd(line,index+length,length)
      tokens.push(...parseInlineText(line.slice(start,index),false))
      if(end<0)span=length
      const next=end<0?line.length:end+length;literal(line.slice(index,next));index=next;start=next
    }
    tokens.push(...parseInlineText(line.slice(start),false))
  }
  return tokens
}
export function extractDraftLinks(text) {
  const links=[],seen=new Set()
  for(const token of parseUserText(typeof text==='string'?text.slice(0,262144):''))if(token.type==='link'&&!seen.has(token.href)){seen.add(token.href);links.push(token);if(links.length===8)break}
  return links
}

function codeEnd(text,start,length) {
  const marker='`'.repeat(length)
  let end=text.indexOf(marker,start)
  while(end>=0&&(text[end-1]==='`'||text[end+length]==='`'))end=text.indexOf(marker,end+length)
  return end
}

export function parseInline(text,depth=0) {
  if(typeof text!=='string'||!text)return []
  const tokens=[];let start=0,index=0
  while(index<text.length){
    if(text[index]!=='`'){index++;continue}
    let escapes=0;for(let before=index-1;before>=0&&text[before]==='\\';before--)escapes++
    let length=1;while(text[index+length]==='`')length++
    if(escapes%2){index+=length;continue}
    const end=codeEnd(text,index+length,length)
    if(end<0){index+=length;continue}
    tokens.push(...parseInlineText(text.slice(start,index),true,depth))
    let code=text.slice(index+length,end).replace(/\r\n?|\n/g,' ')
    if(code.startsWith(' ')&&code.endsWith(' ')&&!/^ *$/.test(code))code=code.slice(1,-1)
    // A standalone preview address is actionable even when an agent formats
    // it as inline code. Commands, code fences and multi-backtick spans stay literal.
    const href=length===1?webLinkHref(unescapeLinkURL(code)):null
    tokens.push(href?{type:'link',text:code,href}:{type:'code',text:code})
    index=end+length;start=index
  }
  tokens.push(...parseInlineText(text.slice(start),true,depth))
  return tokens
}

// Pipe splitting is structural only: code spans and escaped pipes stay in
// their cells, and all cell rendering still goes through safe inline tokens.
function pipeRow(line) {
  const text=line.trim(),cells=[];let cell='',pipe=false,lastPipe=-1
  for(let i=0;i<text.length;){
    const ch=text[i]
    if(ch==='\\'&&i+1<text.length){const next=text[i+1];cell+=next==='|'?'|':ch+next;i+=2;continue}
    if(ch==='`'){
      let n=1;while(text[i+n]==='`')n++
      const marker='`'.repeat(n),end=codeEnd(text,i+n,n)
      if(end>=0){cell+=text.slice(i,end+n).replace(/(\\+)\|/g,(_match,slashes)=>slashes.length%2?slashes.slice(0,-1)+'|':slashes+'|');i=end+n;continue}
      cell+=marker;i+=n;continue
    }
    if(ch==='|'){cells.push(cell.trim());cell='';pipe=true;lastPipe=i;i++;continue}
    cell+=ch;i++
  }
  cells.push(cell.trim())
  if(text.startsWith('|'))cells.shift()
  if(lastPipe===text.length-1)cells.pop()
  return {cells,pipe}
}
function pipeHeader(line,next) {
  if(typeof next!=='string'||/^ {4}/.test(line))return null
  const header=pipeRow(line),separator=pipeRow(next)
  if(!header.pipe&&!separator.pipe||!header.cells.length||header.cells.length!==separator.cells.length||!separator.cells.every(cell=>/^:?-+:?$/.test(cell)))return null
  return {header:header.cells,align:separator.cells.map(cell=>cell.startsWith(':')&&cell.endsWith(':')?'center':cell.startsWith(':')?'left':cell.endsWith(':')?'right':null)}
}
function ordinaryBlock(line){return FENCE.test(line)||HEADING.test(line)||HR.test(line)||QUOTE.test(line)||BULLET.test(line)||ORDERED.test(line)}
function pipeTable(lines,start) {
  const head=pipeHeader(lines[start],lines[start+1]);if(!head)return null
  const rows=[],raw=[];let end=start+2,extra=false
  while(end<lines.length&&lines[end].trim()&&!ordinaryBlock(lines[end])){
    const row=pipeRow(lines[end]);if(!row.pipe)break
    if(row.cells.length>head.header.length)extra=true
    rows.push(row.cells);raw.push(lines[end]);end++
  }
  if(head.header.length>64||extra)return {end,blocks:[{type:'preformatted',text:lines.slice(start,end).join('\n')}]}
  const rowLimit=Math.min(512,Math.floor(4096/head.header.length))
  const table={type:'table',headers:head.header.map(text=>parseInline(text)),align:head.align,rows:rows.slice(0,rowLimit).map(row=>Array.from({length:head.header.length},(_,index)=>parseInline(row[index]??'')))}
  return {end,blocks:[table,...(rows.length>rowLimit?[{type:'preformatted',text:raw.slice(rowLimit).join('\n')}]:[])]}
}
function boxBorder(line) {
  const text=line.trim()
  return /^\+(?:[-=]{2,}\+)+$/.test(text)||/^[┌┬┐├┼┤└┴┘┏┳┓┣╋┫┗┻┛╔╦╗╠╬╣╚╩╝╭╮╰╯][─━═┌┬┐├┼┤└┴┘┏┳┓┣╋┫┗┻┛╔╦╗╠╬╣╚╩╝╭╮╰╯]+[┌┬┐├┼┤└┴┘┏┳┓┣╋┫┗┻┛╔╦╗╠╬╣╚╩╝╭╮╰╯]$/.test(text)
}
function boxTop(line){return /^\+/.test(line.trim())?boxBorder(line):/^[┌┏╔╭]/.test(line.trim())&&boxBorder(line)}
function alignedHeader(line,next){
  if(typeof next!=='string'||!/^ *-{2,}(?:[ \t]{2,}-{2,})+ *$/.test(next))return false
  const count=next.trim().split(/[ \t]{2,}/).length
  return count>=2&&line.trim().split(/[ \t]{2,}/).length===count
}
function plainTable(lines,start,scan) {
  if(start>=scan.failedBoxEnd&&boxTop(lines[start])){
    let end=start+1,rows=0,lastBorder=true
    while(end<lines.length){const border=boxBorder(lines[end]),row=/^[|│┃║].*[|│┃║]$/.test(lines[end].trim());if(!border&&!row)break;if(row)rows++;lastBorder=border;end++}
    if(rows&&(lastBorder||end>scan.lastNonblank))return {end,block:{type:'preformatted',text:lines.slice(start,end).join('\n')}}
    // Every later border in this rejected run shares the same ending.
    // Skip repeated scans of border-only or unterminated table runs.
    scan.failedBoxEnd=end
  }
  if(alignedHeader(lines[start],lines[start+1])){
    const count=lines[start].trim().split(/[ \t]{2,}/).length;let end=start+2
    while(end<lines.length&&lines[end].trim()&&!FENCE.test(lines[end])){const parts=lines[end].trim().split(/[ \t]{2,}/);if(parts.length<2||parts.length>count)break;end++}
    if(end>start+2||end===lines.length)return {end,block:{type:'preformatted',text:lines.slice(start,end).join('\n')}}
  }
  return null
}
function startsBlock(line,next) {
  return ordinaryBlock(line)||!!pipeHeader(line,next)||boxTop(line)||alignedHeader(line,next)
}

export function parseMarkdown(source) {
  const blocks = []
  if (typeof source !== 'string' || !source) return blocks
  const lines = source.replace(/\r\n?/g, '\n').split('\n')
  let lastNonblank=lines.length-1
  while(lastNonblank>=0&&!lines[lastNonblank].trim())lastNonblank--
  const tableScan={failedBoxEnd:0,lastNonblank}
  let i = 0

  while (i < lines.length) {
    const line = lines[i]

    if (!line.trim()) { i++; continue }

    const fence = FENCE.exec(line)
    if (fence) {
      const marker = fence[1]
      const body = []
      i++
      while (i < lines.length) {
        const close = lines[i].trim()
        if (close.startsWith(marker[0].repeat(marker.length)) && /^[`~]+$/.test(close) && close[0] === marker[0]) { i++; break }
        body.push(lines[i])
        i++
      }
      blocks.push({ type: 'code', lang: fence[2] || '', text: body.join('\n') })
      continue
    }

    const heading = HEADING.exec(line)
    if (heading) {
      blocks.push({ type: 'heading', level: heading[1].length, inline: parseInline(heading[2]) })
      i++
      continue
    }

    if (HR.test(line)) { blocks.push({ type: 'hr' }); i++; continue }

    if (QUOTE.test(line)) {
      const body = []
      while (i < lines.length && QUOTE.test(lines[i])) { body.push(QUOTE.exec(lines[i])[1]); i++ }
      blocks.push({ type: 'quote', inline: parseInline(body.join('\n')) })
      continue
    }

    const bullet = BULLET.exec(line)
    const ordered = !bullet && ORDERED.exec(line)
    if (bullet || ordered) {
      const re = bullet ? BULLET : ORDERED
      const items = []
      while (i < lines.length) {
        const m = re.exec(lines[i])
        if (m) { items.push([m[2]]); i++; continue }
        if (items.length && CONTINUATION.test(lines[i]) && !BULLET.test(lines[i]) && !ORDERED.test(lines[i])) {
          items[items.length - 1].push(lines[i].trim())
          i++
          continue
        }
        break
      }
      blocks.push({
        type: 'list',
        ordered: !bullet,
        start: ordered ? Number(ordered[1]) : 1,
        items: items.map(parts => parseInline(parts.join('\n'))),
      })
      continue
    }

    const table=pipeTable(lines,i)
    if(table){blocks.push(...table.blocks);i=table.end;continue}
    const plain=plainTable(lines,i,tableScan)
    if(plain){blocks.push(plain.block);i=plain.end;continue}

    const para = []
    while (i < lines.length && lines[i].trim() && (para.length === 0 || !startsBlock(lines[i],lines[i+1]))) {
      para.push(lines[i])
      i++
    }
    blocks.push({ type: 'para', inline: parseInline(para.join('\n')) })
  }
  return blocks
}

// Collapse consecutive tool messages into a single group so streaming tool
// activity stays compact. Group ids derive from the first tool's id so the
// group's open/closed state survives snapshot replacement.
export function groupMessages(messages) {
  const items = []
  const used = new Set()
  // Keyed {#each} blocks throw on duplicate keys; a malformed snapshot must
  // never take the view down, so keys are made unique here.
  const uniqueKey = base => {
    let key = base
    for (let n = 2; used.has(key); n++) key = `${base}#${n}`
    used.add(key)
    return key
  }
  let index = 0
  for (const message of Array.isArray(messages) ? messages : []) {
    index++
    if (!message || typeof message !== 'object') continue
    if (message.role === 'tool') {
      const prev = items[items.length - 1]
      if (prev && prev.kind === 'tools') {
        prev.tools.push(message)
        prev.running = prev.running || !!message.streaming
        prev.errors += message.error ? 1 : 0
        continue
      }
      items.push({ kind: 'tools', id: uniqueKey(`tools:${message.id ?? `@${index}`}`), tools: [message], running: !!message.streaming, errors: message.error ? 1 : 0 })
      continue
    }
    items.push({ kind: 'message', id: uniqueKey(`msg:${message.id ?? `@${index}`}`), message })
  }
  return items
}
