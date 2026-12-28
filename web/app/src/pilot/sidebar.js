import {owner, WorkerClient} from './worker.js'

// Remote rows use ~worker~instance as their key. Never send it as a local name.
export async function changeSession(key, action, value = '') {
  const id = key.slice(1)
  const grant = await owner('sidebar', {ID:id, Action:action})
  if (grant.session.id !== id) throw Error('This session has changed.')
  const res = await fetch(grant.origin+'/api/sidebar', {
    method:'POST', headers:{Authorization:'Bearer '+grant.token,'Content-Type':'application/json'},
    body:JSON.stringify({value:action==='delete'?grant.session.name:value}),
    redirect:'error', cache:'no-store', credentials:'omit', signal:AbortSignal.timeout(30000)
  })
  if (!res.ok) throw Error(res.status===410?'Session or undo expired. Refresh the list.':'Could not confirm '+action+'. Check the worker before retrying.')
  const result = await res.json()
  window.dispatchEvent(new CustomEvent('devx:row',{detail:{key,...result}}))
  if(action==='delete' && result.deleted && result.empty && /^Boat-[a-f0-9]{24}~/.test(id))
    window.dispatchEvent(new CustomEvent('devx:empty-boat',{detail:id.split('~')[0]}))
  return result
}

export async function sessionDetails(key, status=false) {
  const client = new WorkerClient(key.slice(1),()=>{})
  try {
    const grant = await client.authorize()
    return await client.json('/api/details?name='+encodeURIComponent(grant.session.name)+(status?'&status=1':''))
  } finally { client.close() }
}
export const sidebarActions = {changeSession,sessionDetails}
