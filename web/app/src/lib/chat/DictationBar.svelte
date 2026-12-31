<script>
  // Replaces the composer's controls while the owner is dictating.
  import { onMount, onDestroy, tick } from 'svelte'
  import { startDictation } from './dictation.js'

  /** Called once with ({ text } | { error } | null, send). */
  export let onDone
  export let sendLabel = 'send'
  export let canSend = true
  /** Finish, rather than discard, a recording whose bar goes away. */
  export let keepOnClose = false
  /** Test seam. */
  export let start = startDictation

  // Bars keep one size in pixels; a wider box shows more of them.
  const BAR = 2, PITCH = 4, HEIGHT = 32, HISTORY = 240
  let phase = 'starting', partial = '', levels = [], seconds = 0, width = 0
  let sendAfter = false, session, timer, root, stopButton, cancelButton, preview

  $: bars = Math.min(HISTORY, Math.floor(width / PITCH))
  $: elapsed = Math.floor(seconds / 60) + ':' + String(seconds % 60).padStart(2, '0')

  function finish(send) {
    if (phase !== 'recording') return
    sendAfter = send
    session.stop()
  }
  function keydown(event) {
    // Escape discards a recording, but not one already being transcribed.
    if (event.key !== 'Escape' || event.defaultPrevented || phase === 'transcribing') return
    // A dialog over this bar has its own use for Escape, or its own recording.
    const dialogs = [...document.querySelectorAll('[aria-modal="true"]')]
    if (dialogs.length && !dialogs.some(dialog => dialog.contains(root))) return
    event.preventDefault()
    session.cancel()
  }
  // A hidden page must not keep listening. Keep the words said so far.
  function visibility() { if (document.hidden) session.stop() }

  onMount(() => {
    cancelButton?.focus()
    session = start({
      onPhase(next) {
        phase = next
        // Keep the focus here (and inside a dialog) as buttons come and go.
        if (next !== 'recording') { clearInterval(timer); cancelButton?.focus(); return }
        const since = Date.now()
        timer = setInterval(() => { seconds = Math.floor((Date.now() - since) / 1000) }, 250)
        tick().then(() => stopButton?.focus())
      },
      onLevel(level) { levels = [...levels.slice(1 - HISTORY), level] },
      onPartial(text) {
        partial = text
        tick().then(() => { const element = preview; if (element) element.scrollTop = element.scrollHeight })
      },
      onDone(result) { onDone(result, sendAfter) },
    })
    document.addEventListener('visibilitychange', visibility)
  })
  onDestroy(() => {
    clearInterval(timer)
    if (typeof document !== 'undefined') document.removeEventListener('visibilitychange', visibility)
    if (keepOnClose) session?.stop()
    else session?.cancel()
  })
</script>

<svelte:window on:keydown={keydown} />

<div bind:this={root} class="dictation" role="group" aria-label="Voice dictation">
  {#if partial}<div bind:this={preview} class="dictation-text" role="status" aria-label="Live transcript">{partial}</div>{/if}
  <div class="dictation-row">
    <button bind:this={cancelButton} type="button" class="dictation-button" aria-label="Cancel dictation" title="Cancel dictation (Esc)" on:click={() => session?.cancel()}>
      <span class="face"><svg aria-hidden="true" viewBox="0 0 24 24"><path d="m6 6 12 12M18 6 6 18" /></svg></span>
    </button>
    {#if phase === 'recording'}
      <div class="dictation-levels" bind:clientWidth={width}>
        <svg {width} height={HEIGHT} role="img" aria-label="Microphone level">
          {#each { length: bars } as _, index}
            {@const level = levels[levels.length - bars + index] ?? 0}
            {@const height = BAR + (HEIGHT - BAR) * level}
            <rect x={width - (bars - index) * PITCH} y={(HEIGHT - height) / 2} width={BAR} {height} rx={BAR / 2} opacity={0.4 + 0.6 * level} />
          {/each}
        </svg>
      </div>
      <span class="dictation-time">{elapsed}</span>
      <button bind:this={stopButton} type="button" class="dictation-button" aria-label="Finish dictation" title="Finish and review the text" on:click={() => finish(false)}>
        <span class="face outlined"><svg aria-hidden="true" viewBox="0 0 24 24"><rect x="7" y="7" width="10" height="10" rx="2" fill="currentColor" stroke="none" /></svg></span>
      </button>
      <button type="button" class="dictation-button" disabled={!canSend} aria-label={'Finish and ' + sendLabel} title={'Finish and ' + sendLabel} on:click={() => finish(true)}>
        <span class="face filled"><svg aria-hidden="true" viewBox="0 0 24 24"><path d="M12 19V5m-6 6 6-6 6 6" /></svg></span>
      </button>
    {:else}
      <span class="dictation-status" role="status">{phase === 'starting' ? 'Starting microphone…' : 'Transcribing…'}</span>
    {/if}
  </div>
</div>

<style>
  .dictation { flex:1; display:flex; flex-direction:column; min-width:0; }
  .dictation-text { max-height:96px; overflow-y:auto; padding:6px 8px 2px; color:#f3f4f6; font-size:16px; line-height:24px; white-space:pre-wrap; overflow-wrap:anywhere; }
  .dictation-row { display:flex; align-items:center; gap:4px; min-width:0; margin-top:auto; }
  .dictation-button { display:flex; align-items:center; justify-content:center; flex-shrink:0; width:44px; height:44px; border-radius:50%; color:#d1d5db; }
  .dictation-button:focus-visible { outline:2px solid rgb(34 211 238 / .55); outline-offset:1px; }
  .face { display:flex; align-items:center; justify-content:center; width:36px; height:36px; border-radius:50%; }
  .face svg { width:20px; height:20px; fill:none; stroke:currentColor; stroke-width:1.8; stroke-linecap:round; stroke-linejoin:round; }
  .dictation-button:hover .face { background:rgb(255 255 255 / .06); }
  .face.outlined { border:1px solid rgb(255 255 255 / .2); }
  .face.filled, .dictation-button:hover .face.filled { color:#0a0e1a; background:#f3f4f6; }
  .dictation-button:disabled .face.filled { color:#6b7280; background:rgb(255 255 255 / .1); }
  .dictation-levels { flex:1; min-width:0; height:32px; overflow:hidden; }
  .dictation-levels svg { display:block; fill:#67e8f9; }
  .dictation-time { flex-shrink:0; padding:0 4px; color:#9ca3af; font-size:12px; font-variant-numeric:tabular-nums; }
  .dictation-status { flex:1; color:#9ca3af; font-size:14px; }
</style>
