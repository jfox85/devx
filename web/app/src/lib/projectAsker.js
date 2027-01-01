// createProjectAsker asks the server which project a prompt is about, once
// typing pauses. Only the answer for the newest prompt counts.
export function createProjectAsker({ ask, onAnswer, delay = 400 }) {
  let text = ''
  let timer = null
  let pending = null
  let controller = null

  function stop() {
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
    stop,
    // '' when there is nothing to ask.
    update(prompt) {
      const next = prompt.trim()
      if (next === text) return
      stop()
      text = next
      if (text) timer = setTimeout(run, delay)
    },
    waiting: () => !!(timer || pending),
    // Resolves once the answer is in, or after limit ms without it. A later
    // answer is dropped, so the project cannot change after that.
    async settle(limit = 1500) {
      if (timer) run()
      if (!pending) return
      let timeout
      await Promise.race([pending, new Promise(resolve => { timeout = setTimeout(resolve, limit) })])
      clearTimeout(timeout)
      stop()
    },
  }
}
