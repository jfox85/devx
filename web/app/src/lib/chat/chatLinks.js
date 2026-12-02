// Pure presentation: no network requests and no message-derived favicon paths.
const KNOWN_SERVICES = new Map([
  ...['github.com','www.github.com'].map(host=>[host,{label:'GitHub',icon:'github.svg'}]),
  ...['toneclone.ai','www.toneclone.ai','app.toneclone.ai'].map(host=>[host,{label:'ToneClone',icon:'toneclone.ico'}]),
  ...['mystorymates.com','www.mystorymates.com'].map(host=>[host,{label:'MyStoryMates',icon:'mystorymates.png'}]),
  ...['croutoncreations.com','www.croutoncreations.com'].map(host=>[host,{label:'CroutonCreations',icon:'croutoncreations.ico'}]),
  ...['nibit.app','www.nibit.app'].map(host=>[host,{label:'Nibit',icon:'nibit.svg'}]),
  ['agentlibrary.croutonhq.com',{label:'Agent Library',icon:'agent-library.png'}],
])
function publicIconOrigin(url) {
  const host=url.hostname.toLowerCase()
  if(url.port||!host.includes('.')||host.includes(':')||/^[\d.]+$/.test(host)||/(?:^|\.)(?:localhost|local|internal|test|invalid|example|home|lan|onion)$/.test(host))return null
  return url.origin+'/favicon.ico'
}

export function webLinkHref(raw) {
  if(typeof raw!=='string'||raw.length>8192||/[\u0000-\u0020\u007f\\]/.test(raw))return null
  try {const url=new URL(raw);return ['http:','https:'].includes(url.protocol)&&!url.username&&!url.password?url.href:null}catch{return null}
}

// Decode Markdown punctuation only; URL validation remains strict after decoding.
export function unescapeLinkURL(raw) {
  return typeof raw==='string'?raw.replace(/\\([!"#$%&'()*+,\-./:;<=>?@[\\\]^_`{|}~])/g,'$1'):raw
}

export function linkPresentation(tokenOrHref,label) {
  const raw=typeof tokenOrHref==='string'?tokenOrHref:tokenOrHref?.href
  const href=webLinkHref(raw)
  if(!href)return null
  const url=new URL(href),service=(['github.com','www.github.com'].includes(url.hostname)&&url.port)?undefined:KNOWN_SERVICES.get(url.hostname),text=label??(typeof tokenOrHref==='object'?tokenOrHref.text:undefined)
  const custom=typeof text==='string'&&text!==raw&&text!==href&&webLinkHref(unescapeLinkURL(text))!==href
  let compact=service?.label
  if(service?.label==='GitHub'){
    const parts=url.pathname.split('/').filter(Boolean).map(part=>{try{return decodeURIComponent(part)}catch{return part}})
    if(!parts.length)compact='GitHub'
    else if(parts.length===1)compact='GitHub / '+parts[0]
    else {
      compact=parts[0]+'/'+parts[1]
      if(parts[2]==='pull'&&/^\d+$/.test(parts[3]||''))compact+=' / PR #'+parts[3]
      else if(parts[2]==='issues'&&/^\d+$/.test(parts[3]||''))compact+=' / Issue #'+parts[3]
      else if(parts[2]==='commit'&&/^[a-f0-9]{7,64}$/i.test(parts[3]||''))compact+=' / '+parts[3].slice(0,7)
      else if(parts[2])compact+=' / '+parts[2]
    }
    if(compact.length>64)compact=compact.slice(0,63)+'…'
  } else if(service){
    const artifact=url.hostname==='agentlibrary.croutonhq.com'&&(/^#\/p\/[^/?#]+\/a\/art_([^/?#]+)/.exec(url.hash)||/^\/[^/?#]+\/[^/?#]+\/a\/art_([^/?#]+)\/?$/.exec(url.pathname))
    let tail=artifact?artifact[1].slice(0,6)+(artifact[1].length>6?'…':''):url.pathname.split('/').filter(Boolean).pop()||''
    if(!artifact){try{tail=decodeURIComponent(tail)}catch{}}
    if(tail){compact+=' · '+tail;if(compact.length>40)compact=compact.slice(0,39)+'…'}
  }
  if(!compact){
    const tail=url.pathname.split('/').filter(Boolean).pop()
    let readable=tail||'';try{readable=decodeURIComponent(readable)}catch{}
    let host=url.host
    if(host.length>64)host=host.slice(0,24)+'…'+host.slice(-39)
    const remaining=64-host.length-3
    if(readable&&remaining>0){if(readable.length>remaining)readable=remaining===1?'…':readable.slice(0,remaining-1)+'…';compact=host+' / '+readable}else compact=host
  }
  const iconURL=service?'/service-icons/'+service.icon:publicIconOrigin(url)
  return {label:custom?text:compact,href,...(iconURL?{iconURL}:{}),...(service?{service:service.label}:{})}
}
