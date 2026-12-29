// Serialize HTTP writes. Switching sessions starts a fresh queue, but a
// request already in flight can still settle. Only the current generation
// may show an error or clear the consecutive failure count.
export function createKeyboardProxyQueue(reportFailure) {
  let pending = Promise.resolve()
  let failures = 0
  let generation = 0

  return {
    get pending() { return pending },
    enqueue(sessionName, send) {
      const current = generation
      pending = pending
        .then(() => send(sessionName))
        .then(() => {
          if (current === generation) failures = 0
        })
        // Keep the queue usable after a rejection so later input still runs.
        .catch(error => {
          if (current === generation) reportFailure(error, ++failures)
        })
      return pending
    },
    switchSession() {
      generation++
      pending = Promise.resolve()
      failures = 0
    },
    // Chat hides the terminal without changing sessions. Preserve write order.
    invalidateReports() {
      generation++
    },
  }
}
