import {owner} from './worker.js'
import {pilotEventsConnected} from './events.js'

function createStore(initial) {
  let value = initial
  const listeners = new Set()
  return {
    subscribe(fn) {
      listeners.add(fn)
      fn(value)
      return () => listeners.delete(fn)
    },
    set(next) {
      value = next
      for (const fn of listeners) fn(value)
    },
  }
}

export const leasesStore = createStore([])
export const boatsErrorStore = createStore('')
export const boatsLoadedStore = createStore(false)

let boatSubscribers = 0
let boatTimer = null
let boatPollPending = false
let boatRefreshQueued = false
let lastBoatRefresh = 0

export function seedBoats(rows) {
  if (Array.isArray(rows)) {
    leasesStore.set(rows)
    boatsLoadedStore.set(true)
    boatsErrorStore.set('')
  }
}

export async function refreshBoats() {
  if (typeof document !== 'undefined' && document.hidden) return
  if (boatPollPending) {
    boatRefreshQueued = true
    return
  }
  boatPollPending = true
  lastBoatRefresh = Date.now()
  try {
    const rows = await owner('boat/state')
    leasesStore.set(rows)
    boatsLoadedStore.set(true)
    boatsErrorStore.set('')
  } catch {
    let hadRows = false
    const unsub = leasesStore.subscribe(v => { hadRows = v.length > 0 })
    unsub()
    if (hadRows) boatsErrorStore.set('Could not refresh Boat status.')
  } finally {
    boatPollPending = false
    if (boatRefreshQueued) {
      boatRefreshQueued = false
      if (typeof document === 'undefined' || !document.hidden) {
        void refreshBoats()
      }
    }
  }
}

function handleBoatsVisibility() {
  if (!document.hidden) refreshBoats()
}

export function startBoatPolling(intervalMs = 10000) {
  boatSubscribers++
  if (boatSubscribers === 1) {
    boatTimer = setInterval(() => {
      if (pilotEventsConnected.get() && Date.now() - lastBoatRefresh < 60000) return
      refreshBoats()
    }, intervalMs)
    window.addEventListener('devx:boats', refreshBoats)
    window.addEventListener('devx:pilot-boats', refreshBoats)
    document.addEventListener('visibilitychange', handleBoatsVisibility)
  }
  return () => {
    boatSubscribers = Math.max(0, boatSubscribers - 1)
    if (boatSubscribers === 0) {
      boatRefreshQueued = false
      clearInterval(boatTimer)
      boatTimer = null
      window.removeEventListener('devx:boats', refreshBoats)
      window.removeEventListener('devx:pilot-boats', refreshBoats)
      document.removeEventListener('visibilitychange', handleBoatsVisibility)
    }
  }
}

const stages = {paused:'Snapshot saved',resuming:'Restoring snapshot','resume-failed':'Resume unconfirmed',creating:'Creating private VM',installing:'Installing DevX and Pi',connected:'Waiting for worker enrollment',ready:'Ready',stopping:'Saving snapshot',failed:'Setup failed','stop-failed':'Stop unconfirmed'}
export const stage = lease => stages[lease.State] || 'Checking worker'
export const label = id => id.replace(/^Boat-([0-9a-f]{6})[0-9a-f]{18}$/,'Boat · $1')
export const deadline = lease => new Date(lease.Deadline*1000).toLocaleTimeString([], {hour:'numeric',minute:'2-digit'})
export const refresh = () => window.dispatchEvent(new Event('devx:boats'))

export const jobStatus = job => job.Detail || ({
  queued:'Queued on Hermes', enrolling:'Waiting for worker', creating:'Creating worktree',
  layout:'Checking layout', starting:'Starting Pi', sending:'Checking delivery',
  sent:'Pi accepted the prompt', created:'Worktree ready'
}[job.Stage] || job.Stage)

export async function queueBoat(input,api=owner){
  let job
  try{job=await api('boat/jobs',input)}
  catch{
    const jobs=await api('boat/jobs').catch(()=>[])
    job=jobs.find(j=>j.Request===input.Request)
  }
  if(job?.Request!==input.Request || job.Name!==input.Name || job.Project!==input.Project ||
     (input.Worker!=='new-boat' && job.Worker!==input.Worker))
    throw Error('Launch unconfirmed. Check Boat VMs or retry here with the same request.')
  return job
}

export async function restoreVM(worker, status, api=owner, wait=ms=>new Promise(resolve=>setTimeout(resolve,ms))){
  if(!/^Boat-[a-f0-9]{24}$/.test(worker)) throw Error('This worker has no managed snapshot.')
  let rows
  try { rows=await api('boat/resume',{Worker:worker}) }
  catch { rows=await api('boat/state') }
  for(let n=0;n<140;n++){
    const lease=rows.find(l=>l.Worker===worker)
    if(lease?.State==='ready')return
    if(!['resuming','connected'].includes(lease?.State))
      throw Error(lease?.Detail || 'Resume unavailable. Check the snapshot and repository access.')
    status(stage(lease))
    await wait(3000)
    rows=await api('boat/state')
  }
  throw Error('Worker enrollment is taking longer than expected. Reconnect to check again.')
}
