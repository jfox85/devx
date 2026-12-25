// A handoff is a prompt an agent wrote for a new session (see `devx handoff`).

// The attention reason DevX gives a session with a handoff waiting for you.
const REASON = 'Handoff ready: '

export function handoffWaiting(session) {
  return !!session?.attention_flag && session.attention_kind === 'review' && (session.attention_reason || '').startsWith(REASON)
}

// waitingHandoff picks the handoff a session is flagged for: the newest one
// not started yet.
export function waitingHandoff(artifacts) {
  return (artifacts || [])
    // An older devx can drop the handoff field; the folder and tag stay.
    .filter(a => (a.handoff || (a.folder === 'handoffs' && a.tags?.includes('handoff'))) && !a.handoff?.started_as?.length && !a.tags?.includes('handoff-started'))
    .sort((a, b) => Date.parse(b.created) - Date.parse(a.created))[0] || null
}

// startFromHandoff is what the start box opens with.
export function startFromHandoff(sessionName, artifact, prompt) {
  const { project = '', agent = '', model = '', target = '', name = '' } = artifact.handoff || {}
  return { prompt, project, agent, model, target, name, title: artifact.title, handoff: { session: sessionName, id: artifact.id } }
}
