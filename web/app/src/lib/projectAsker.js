// createProjectAsker asks the server which project a prompt is about, once the
// prompt has been left alone for a while or the owner goes on to another field,
// not at every pause in typing. Only the answer for the newest prompt counts.
export function createProjectAsker({ ask, onAnswer, delay = 1500 }) {
  let text = ''
  let timer = null
  let pending = null
  let controller = null

  function cancel() {
    clearTimeout(timer)
    controller?.abort()
    timer = pending = controller = null
  }
  function run() {
    clearTimeout(timer)
    timer = null
    const mine = controller = new AbortController()
    pending = (async () => {
      let answer = ''
      try { answer = await ask(text, mine.signal) } catch { /* only a guess: the usual project stays */ }
      if (controller !== mine) return
      pending = controller = null
      onAnswer(answer)
    })()
  }
  return {
    // Forgets the prompt too, so that the same words can be asked about again.
    stop() {
      cancel()
      text = ''
    },
    // '' when there is nothing to ask.
    update(prompt) {
      const next = prompt.trim()
      if (next === text) return
      cancel()
      text = next
      if (text) timer = setTimeout(run, delay)
    },
    // No more typing is expected, so there is no need to wait for it.
    flush() { if (timer) run() },
    waiting: () => !!(timer || pending),
    // Resolves once the answer is in. After limit ms it counts as no guess, so
    // neither an answer for older words nor a late one is used.
    async settle(limit = 1500) {
      if (timer) run()
      const mine = pending
      if (!mine) return
      let timeout
      await Promise.race([mine, new Promise(resolve => { timeout = setTimeout(resolve, limit) })])
      clearTimeout(timeout)
      if (pending !== mine) return // answered, or newer words took over
      cancel()
      onAnswer('')
    },
  }
}
