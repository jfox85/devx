import {owner} from './worker.js'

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
