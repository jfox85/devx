import { consumeGrant, evictGrant, consumeSessionOpen } from './grantCache.js'

export async function owner(path, data, signal) {
  const res = await fetch('/pilot/api/' + path, {
    method: data ? 'POST' : 'GET', credentials:'same-origin', redirect:'error', cache: data ? 'no-store' : 'no-cache',
    signal: AbortSignal.any([AbortSignal.timeout(12000), ...(signal ? [signal] : [])]),
    headers: {'X-DevX-Pilot':'1','Content-Type':'application/json'},
    body: data ? JSON.stringify(data) : undefined,
  })
  if (!res.ok) {
    if (res.status === 401) window.dispatchEvent(new Event('devx-signout'))
    throw Error(({
      401:'Sign in to Hermes again.',403:'Connect using your owner Tailscale account.',
      404:'This session was removed or replaced.',409:'Managed access is unavailable on this worker.',
      503:'Worker offline. Check its last heartbeat in Sessions.',
    })[res.status] || 'Hermes is unavailable.')
  }
  return res.json()
}

function scopedStorage(name, id) {
  const prefix = 'pilot:' + id + ':'
  return {
    getItem: k => globalThis[name].getItem(prefix+k),
    setItem: (k,v) => globalThis[name].setItem(prefix+k,v),
    removeItem: k => globalThis[name].removeItem(prefix+k),
  }
}

// EventSource cannot send bearer headers. The existing chat controller owns
// rediscovery and backoff after EOF, including the server's grant deadline.
export class Events {
  listeners = new Map()
  controller = new AbortController()
  constructor(request,path) {
    this.run(request,path).catch(() => {
      if (!this.controller.signal.aborted) this.onerror?.()
    })
  }
  addEventListener(name,fn) {this.listeners.set(name,fn)}
  close() {this.controller.abort()}
  async run(request,path) {
    const signal = this.controller.signal
    const res = await request(path,{signal})
    if(!res.ok || !res.headers.get('Content-Type')?.startsWith('text/event-stream')) throw Error('Stream unavailable')
    const reader = res.body.pipeThrough(new TextDecoderStream()).getReader()
    let buffer = ''
    while (!signal.aborted) {
      const {value,done} = await reader.read()
      if(done) throw Error('Stream ended')
      buffer += value
      const blocks=buffer.split(/\r?\n\r?\n/)
      buffer=blocks.pop()
      for(const block of blocks){
        if(signal.aborted) return
        const lines=block.split(/\r?\n/)
        const name=lines.find(l=>l.startsWith('event:'))?.slice(6).trim()
        const data=lines.filter(l=>l.startsWith('data:')).map(l=>l.slice(5).trimStart()).join('\n')
        if(name) this.listeners.get(name)?.({data})
      }
    }
  }
}

const legacyOpenOrigins = new Set()
const legacyToolSummaryOrigins = new Set()

export class WorkerClient {
  controller = new AbortController()
  constructor(id, onError) {this.id=id;this.onError=onError}
  close(){this.controller.abort()}
  async openSession(name, { windowIndex = null, maxMessages = 40 } = {}) {
    if (windowIndex == null) {
      const prefetched = consumeSessionOpen(this.id)
      if (prefetched) {
        const hit = await prefetched
        if (hit && hit.protocol === 1 && Array.isArray(hit.windows)) return hit
      }
    }
    const grant = await this.authorize()
    if (legacyOpenOrigins.has(grant.origin)) return null
    const sendOpen = (includeToolSummary) => {
      const body = {
        name,
        ...(windowIndex != null ? { window: windowIndex } : {}),
        max_messages: maxMessages,
        include_capabilities: true,
        include_artifacts: true,
        ...(includeToolSummary ? { tool_summary: true } : {}),
      }
      return this.fetch('/api/session/open', {
        method: 'POST',
        headers: { 'Content-Type': 'application/json' },
        body: JSON.stringify(body),
      })
    }
    const useToolSummary = !legacyToolSummaryOrigins.has(grant.origin)
    let res = await sendOpen(useToolSummary)
    if (res.status === 400 && useToolSummary) {
      await res.body?.cancel()
      res = await sendOpen(false)
      if (res.ok) legacyToolSummaryOrigins.add(grant.origin)
    }
    if (res.status === 403 || res.status === 404) {
      legacyOpenOrigins.add(grant.origin)
      return null
    }
    if (!res.ok) throw Error('Worker request failed ('+res.status+').')
    const data = await res.json().catch(() => null)
    if (!data || data.protocol !== 1 || !Array.isArray(data.windows)) return null
    return data
  }
  async authorize(){
    if(this.controller.signal.aborted) throw Error('Closed')
    if(this.grant && this.grant.expires*1000-Date.now()>30000) return this.grant
    if(!this.renew) {
      const speculative = consumeGrant(this.id)
      const source = speculative ? Promise.resolve(speculative) : owner('grant',{ID:this.id},this.controller.signal)
      this.renew = source.then(grant=>{
        if(this.grant && (this.grant.origin!==grant.origin || this.grant.session.name!==grant.session.name)) throw Error('Session changed. Reopen it from Sessions.')
        this.grant=grant
        return grant
      }).finally(()=>{this.renew=null})
    }
    return this.renew
  }
  async terminal(handle, signal){
    const combined=AbortSignal.any([signal,this.controller.signal])
    const grant=await owner('terminal',{ID:this.id},combined)
    if(grant.origin!==this.grant.origin || grant.session.id!==this.id || grant.session.name!==this.grant.session.name)
      throw Error('Session changed. Reopen it from Sessions.')
    const post=async (action,body)=>{
      const url=grant.origin+'/api/terminal/'+action+'?window='+encodeURIComponent(handle)
      const res=await fetch(url,{method:'POST',headers:{Authorization:'Bearer '+grant.token},
        credentials:'omit',redirect:'error',mode:'cors',cache:'no-store',body,
        signal:AbortSignal.any([combined,AbortSignal.timeout(15000)])})
      if(res.status===410)throw Object.assign(Error('Window changed. Reopen the session.'),{stale:true})
      if(!res.ok)throw Error('Worker refused '+action+'.')
      return res.json()
    }
    const {ticket}=await post('ticket')
    return {url:grant.origin.replace(/^https:/,'wss:')+'/api/terminal/socket',ticket,
      upload:async file=>{
        const body=new FormData()
        body.append('image',file)
        const {path}=await post('image',body)
        if(!/^\/[a-zA-Z0-9_./-]+$/.test(path))throw Error('Unsupported upload path.')
        return path
      }}
  }
  async resume(layout){
    const current=this.grant
    if(!current?.canResume)throw Error('Resume is unavailable on this worker.')
    // Keep the one-use grant separate from the renewable read/chat grant.
    const action=layout?'resume-full':'resume'
    const permit=await owner(action,layout?{ID:this.id,Layout:layout}:{ID:this.id},this.controller.signal)
    if(permit.origin!==current.origin || permit.session.name!==current.session.name ||
       permit.session.agent!==current.session.agent || permit.session.id!==this.id)
      throw Error('Session changed. Reopen it from Sessions.')
    let res
    try{
      res=await fetch(permit.origin+'/api/'+action,{
        method:'POST',headers:{Authorization:'Bearer '+permit.token},
        redirect:'error',mode:'cors',credentials:'omit',cache:'no-store',
        signal:AbortSignal.any([this.controller.signal,AbortSignal.timeout(layout?25000:12000)]),
      })
    }catch{
      throw Error('Resume could not be confirmed. Check for chat before trying again.')
    }
    if(res.status===409)return // Another tab may already be starting it. Discover only.
    if(res.status===410)throw Error('Session was removed or replaced.')
    if(res.status===507){
      const error=Error(layout?'Not enough free terminals for this layout. Nothing started.':'No free terminals on this worker. Nothing started.')
      error.capacity=true
      throw error
    }
    if(res.status===424)throw Error('Only part of the layout started. Reconnect to check the running windows before retrying.')
    if(res.status===412)throw Error('The saved layout changed. Reconnect to review it again.')
    if(res.status===422)throw Error('This worker needs an existing Pi or agy chat worktree. Check it in worker Web.')
    if(res.status!==202)throw Error('The worker could not confirm startup. Check for chat again.')
  }
  async fetch(path,opts={},retryDiscovery=true){
    if(!/^\/(api|probe)\//.test(path)) throw Error('Unknown route')
    const grant=await this.authorize()
    const headers=new Headers(opts.headers)
    headers.set('Authorization','Bearer '+grant.token)
    const signals=[this.controller.signal]
    if(opts.signal)signals.push(opts.signal)
    if(!path.startsWith('/api/pi-chat/events'))signals.push(AbortSignal.timeout(30000))
    let res
    try{
      res=await fetch(grant.origin+path,{...opts,headers,redirect:'error',mode:'cors',credentials:'omit',cache:'no-store',signal:AbortSignal.any(signals)})
    }catch(e){
      if(e.name==='AbortError')throw e
      throw Error('Worker online, unreachable from this device. Check Tailscale and retry.')
    }
    if(res.status===401){
      // Retain the identity check on renewal. Never replay a mutation.
      if(this.grant===grant)grant.expires=0
      evictGrant(this.id)
      if(retryDiscovery && (opts.method||'GET')==='GET' && /^\/api\/(windows|pi-chat)\?/.test(path)){
        await res.body?.cancel()
        return this.fetch(path,opts,false)
      }
      this.onError('Access expired. Reconnect to renew.')
    }
    if(res.status===410)this.onError('Session was removed or replaced.')
    return res
  }
  async json(path,opts){
    const res=await this.fetch(path,opts)
    if(!res.ok)throw Error('Worker request failed ('+res.status+').')
    return res.json()
  }
  deps(index){
    const scope=this.id+':'+index
    const request=this.fetch.bind(this)
    return {managed:true,promptKey:'~'+this.id,fetch:request,EventSource:class extends Events{constructor(path){super(request,path)}},
      localStorage:scopedStorage('localStorage',scope),sessionStorage:scopedStorage('sessionStorage',scope),
      onUnauthorized:()=>this.onError('Access expired. Reconnect to renew.')}
  }
}

// A lost response can mean a worktree already exists. Never replay creation.
export async function createWorktree(worker,project,name,signal,{agent,model,yolo,target}={}){
  if(target && target!=='host')throw Error('Managed creation requires a host target.')
  const permit=await owner('create',{Worker:worker,Project:project,Name:name,Agent:agent,Model:model,Yolo:yolo},signal)
  let res
  try{
    res=await fetch(permit.origin+'/api/create',{
      method:'POST',headers:{Authorization:'Bearer '+permit.token},
      credentials:'omit',mode:'cors',cache:'no-store',redirect:'error',
      signal:AbortSignal.any([signal,AbortSignal.timeout(35000)]),
    })
  }catch{
    throw Error('Could not confirm creation. Check Sessions before trying again.')
  }
  if(res.status===409)throw Error('Name in use or worker busy. Check Sessions first.')
  if(res.status===424)throw Error('Worktree created, but layout setup failed. Check the worker.')
  if(!res.ok)throw Error('Check the branch name and worker status before retrying.')
  const {id}=await res.json()
  if(!id?.startsWith(worker+'~') || !/^[a-zA-Z0-9_-]+~si_[a-f0-9]{24}$/.test(id))throw Error('Unexpected worker response.')
  return id
}
