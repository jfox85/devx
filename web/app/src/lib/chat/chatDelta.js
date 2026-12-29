// Applies an incremental Pi Chat delta emitted by GET /api/pi-chat/events?delta=1.
// Returns the next complete snapshot object, or null if the base state does not
// match (signaling the controller to fall back to full discovery).
export function applyPiChatDelta(current, delta) {
  if (!current || !delta || typeof delta !== 'object') return null
  if (
    delta.instance !== current.instance ||
    delta.session_id !== current.session_id ||
    delta.base_revision !== current.revision ||
    (delta.history_generation ?? 0) !== (current.history_generation ?? 0)
  ) {
    return null
  }

  let messages
  if (delta.messages_unchanged) {
    messages = current.messages
  } else if (delta.append_text && typeof delta.append_text.id === 'string') {
    const patch = delta.append_text
    const idx = current.messages.findIndex(m => m && m.id === patch.id)
    if (idx < 0) return null
    const prev = current.messages[idx]
    const updated = {
      ...prev,
      text: (prev.text || '') + (patch.chunk || ''),
    }
    if (patch.streaming) updated.streaming = true
    else delete updated.streaming
    if (patch.truncated) updated.truncated = true
    else delete updated.truncated
    if (patch.timestamp) updated.timestamp = patch.timestamp
    if (patch.error_message) updated.error_message = patch.error_message
    else delete updated.error_message
    messages = current.messages.slice()
    messages[idx] = updated
  } else if (Array.isArray(delta.message_ids)) {
    const byID = new Map()
    for (const m of current.messages) {
      if (m && typeof m.id === 'string') byID.set(m.id, m)
    }
    if (Array.isArray(delta.upsert_messages)) {
      for (const m of delta.upsert_messages) {
        if (m && typeof m.id === 'string') byID.set(m.id, m)
      }
    }
    messages = []
    for (const id of delta.message_ids) {
      const m = byID.get(id)
      if (!m) return null
      messages.push(m)
    }
  } else {
    return null
  }

  const next = {
    ...current,
    revision: delta.revision,
    state: delta.state,
    model: delta.model,
    messages,
  }

  if (delta.activity) next.activity = delta.activity
  else delete next.activity
  if (delta.run_id) next.run_id = delta.run_id
  else delete next.run_id
  if (delta.thinking_level) next.thinking_level = delta.thinking_level
  else delete next.thinking_level
  if (delta.catalog_revision) next.catalog_revision = delta.catalog_revision
  else delete next.catalog_revision
  if (delta.truncated) next.truncated = true
  else delete next.truncated
  if (delta.history_cursor) next.history_cursor = delta.history_cursor
  else delete next.history_cursor
  if (delta.history_has_more) next.history_has_more = true
  else delete next.history_has_more
  if (delta.queue_paused) next.queue_paused = true
  else delete next.queue_paused
  if (delta.queue_paused_by) next.queue_paused_by = delta.queue_paused_by
  else delete next.queue_paused_by
  if (delta.native_pending) next.native_pending = true
  else delete next.native_pending
  if (delta.queue_error) next.queue_error = delta.queue_error
  else delete next.queue_error

  if (delta.clear_waiting) delete next.waiting
  else if (delta.waiting !== undefined) next.waiting = delta.waiting
  if (delta.clear_subagents) delete next.subagents
  else if (delta.subagents !== undefined) next.subagents = delta.subagents
  if (delta.clear_bridge_update) delete next.bridge_update
  else if (delta.bridge_update !== undefined) next.bridge_update = delta.bridge_update
  if (delta.queued_followups !== undefined) next.queued_followups = delta.queued_followups
  if (delta.queue !== undefined) next.queue = delta.queue
  if (delta.capabilities !== undefined) next.capabilities = delta.capabilities
  if (delta.managed !== undefined) next.managed = delta.managed

  return next
}
