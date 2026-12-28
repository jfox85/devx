import {readable} from 'svelte/store'
import {artifactExt, renderKind} from '../lib/artifacts/artifactKinds.js'

const limit = 32 * 1024 * 1024
const media = new Map(Object.entries({
  png:'image/png', jpg:'image/jpeg', jpeg:'image/jpeg', gif:'image/gif', webp:'image/webp',
  webm:'video/webm', mp4:'video/mp4', mov:'video/quicktime', pdf:'application/pdf',
}))

// A worker file is never a same-origin document. Ignore claimed MIME types
// and display active formats (HTML, JSX, SVG) as inert source.
function format(file) {
  const ext = artifactExt(file)
  const mime = media.get(ext)
  if (mime) return {mime, kind:renderKind({file:file.file})}
  if (['html','htm','jsx','tsx','svg','xml','markdown'].includes(ext) ||
      ['text','html','jsx'].includes(renderKind(file))) {
    return {mime:'text/plain;charset=utf-8', kind:'text'}
  }
  return {mime:'application/octet-stream', kind:'other'}
}

async function readBlob(client, path, mime, signal) {
  const res = await client.fetch(path, {signal})
  if (!res.ok || !res.body) throw Error('This file is unavailable.')
  const reader = res.body.getReader(), chunks = []
  let size = 0
  while (true) {
    const {done, value} = await reader.read()
    if (done) break
    size += value.byteLength
    if (size > limit || signal.aborted) {
      await reader.cancel()
      throw Error('Use worker Web for files over 32 MB in this pilot.')
    }
    chunks.push(value)
  }
  return new Blob(chunks, {type:mime})
}

// The pane and viewer share the same transfer. The last unsubscribe cancels
// it and releases the object URL, including on a worker/session switch.
function resource(client, path, file) {
  const {mime, kind} = format(file)
  const store = readable(null, set => {
    const controller = new AbortController()
    let url
    set(null)
    readBlob(client, path, mime, controller.signal).then(async blob => {
      const text = kind === 'text' ? await blob.text() : undefined
      if (controller.signal.aborted) return
      url = URL.createObjectURL(blob)
      set({url,text})
    }).catch(error => {
      if (!controller.signal.aborted) set({error:error.message || 'File unavailable.'})
    })
    return () => {
      controller.abort()
      if (url) URL.revokeObjectURL(url)
    }
  })
  return {kind, markdown:['md','markdown'].includes(artifactExt(file)), subscribe:store.subscribe}
}

export async function listWorkerArtifacts(client, session) {
  const name = encodeURIComponent(session)
  const response = await client.json('/api/artifacts?session='+name)
  if (response.session !== session) throw Error('Artifact session changed.')
  return (response.artifacts || []).filter(a => a?.id && a.file).map(a => {
    // Only copy presentation metadata. Never use worker-supplied URLs,
    // native bridge arguments or external library links.
    const {id, file, type, title, agent, folder, created, retention, focus} = a
    const path = '/api/artifacts/file?download=1&session='+name+'&id='+encodeURIComponent(id)
    const linkURL = '/sessions/'+name+'/artifacts/'+file.split('/').map(encodeURIComponent).join('/')
    return {id, file, type, title:title || file, agent, folder, created, retention, focus,
      linkURL, resource:resource(client, path, {file, type})}
  })
}
