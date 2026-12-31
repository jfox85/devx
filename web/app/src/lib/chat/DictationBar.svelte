<script>
  // Replaces the composer's controls while the owner is dictating.
  import { onMount, onDestroy, tick } from 'svelte'
  import { CLEANUPS, DICTATION_MAX_SECONDS, DICTATION_WARN_SECONDS, loadCleanup, saveCleanup, startDictation } from './dictation.js'
  import { isCovered } from './dictationHotkey.js'

  /** Called once with ({ text?, original?, unchanged?, check?, error?, discarded? } | null, send). */
  export let onDone
  export let sendLabel = 'send'
  export let canSend = true
  /** Finish, rather than discard, a recording whose bar goes away. */
  export let keepOnClose = false
  /** What the text already in the box is called, when there is some. */
  export let addingTo = ''
  /** The shortcut is held down: letting go finishes. */
  export let held = false
  /** What clean up is told, from cleanupContext. */
  export let context = () => ({ context: '' })
  /** Test seam. */
  export let start = startDictation

  // Bars keep one size in pixels; a wider box shows more of them.
  const BAR = 2, PITCH = 4, HEIGHT = 32, HISTORY = 240
  let phase = 'starting', partial = '', levels = [], seconds = 0, width = 0
  let cleanup = loadCleanup()
  const group = 'dictation-cleanup-' + Math.random().toString(36).slice(2)
  let sendAfter = false, tooEarly = false, away = false, session, timer, leftTimer, root, stopButton, cancelButton, statusElement, preview

  $: sends = CLEANUPS.find(choice => choice.mode === cleanup)?.sends
  $: bars = Math.min(HISTORY, Math.floor(width / PITCH))
  $: left = Math.max(0, DICTATION_MAX_SECONDS - seconds)
  $: ending = phase === 'recording' && left <= DICTATION_WARN_SECONDS
  $: elapsed = Math.floor(seconds / 60) + ':' + String(seconds % 60).padStart(2, '0')

  function finish(send) {
    if (phase !== 'recording') return
    sendAfter = send
    session.stop()
  }
  function cancel() { session?.cancel() }
  /** The shortcut: finish into the box, or give up a recording not begun. */
  export function end(how) {
    if (phase !== 'starting') return finish(false)
    // The browser's question about the microphone also takes the page's focus.
    if (how === 'blur') { away = true; return }
    tooEarly = how === 'hold'
    cancel()
  }
  // Only one recording at a time: another one finishes this.
  const STARTED_EVENT = 'devx:dictation-started'
  function otherStarted(event) { if (event.detail !== group) end() }
  function chooseCleanup(mode) {
    cleanup = mode
    saveCleanup(mode)
    session?.setCleanup?.(mode)
  }
  function keydown(event) {
    // Escape discards a recording, but not one already being transcribed.
    if (event.key !== 'Escape' || event.defaultPrevented || !['starting', 'recording'].includes(phase)) return
    // A dialog over this bar has its own use for Escape, or its own recording.
    if (isCovered(root)) return
    event.preventDefault()
    cancel()
  }
  // While the words are on their way, the keys that the session list acts on,
  // with or without a modifier, do nothing: they could open another session.
  function waitingKeydown(event) {
    if (['Escape', 'Tab'].includes(event.key)) return
    const modified = event.altKey || event.ctrlKey || event.metaKey
    if (modified && !['Enter', 'ArrowUp', 'ArrowDown', '/'].includes(event.key) && !(event.shiftKey && event.key.toLowerCase() === 'p')) return
    event.preventDefault()
    event.stopPropagation()
  }
  // A hidden page must not keep listening. Keep the words said so far.
  function visibility() { if (document.hidden) session.stop(true) }

  // Never take the focus from a dialog that has come on top.
  function focus(element) { if (!isCovered(root)) element?.focus() }

  onMount(() => {
    focus(cancelButton)
    window.dispatchEvent(new CustomEvent(STARTED_EVENT, { detail: group }))
    session = start({
      cleanup,
      context: () => context(),
      onPhase(next) {
        phase = next
        // Keep the focus here (and inside a dialog) as buttons come and go, but
        // off those that a stray Enter must not press now.
        if (next !== 'recording') { clearInterval(timer); tick().then(() => focus(statusElement)); return }
        if (isCovered(root)) { cancel(); return }
        // The key was let go in another window. Focus comes back by itself after
        // the microphone question; when it does not, nobody means to record.
        if (away) leftTimer = setTimeout(() => {
          if (phase !== 'recording' || document.hasFocus()) return
          tooEarly = true
          cancel()
        }, 1000)
        const since = Date.now()
        timer = setInterval(() => {
          seconds = Math.floor((Date.now() - since) / 1000)
          // Never listen where the owner cannot see it.
          if (isCovered(root)) session.stop(true)
        }, 250)
        tick().then(() => focus(stopButton))
      },
      onLevel(level) { levels = [...levels.slice(1 - HISTORY), level] },
      onPartial(text) {
        partial = text
        tick().then(() => { const element = preview; if (element) element.scrollTop = element.scrollHeight })
      },
      onDone(result) {
        if (!result && tooEarly) result = { error: 'You let go before the microphone was ready. Try again.' }
        // Only words as spoken go out unseen.
        onDone(result, sendAfter && !cleanup && !result?.error)
      },
    })
    document.addEventListener('visibilitychange', visibility)
  })
  onDestroy(() => {
    clearInterval(timer)
    clearTimeout(leftTimer)
    if (typeof document !== 'undefined') document.removeEventListener('visibilitychange', visibility)
    if (keepOnClose) session?.stop()
    else session?.cancel()
  })
</script>

<svelte:window on:keydown={keydown} on:devx:dictation-started={otherStarted} />

<div bind:this={root} class="dictation" role="group" aria-label="Voice dictation">
  <div class="dictation-top">
    <span class="dictation-adding">{[addingTo && 'Adding to ' + addingTo, held && phase === 'recording' && 'Let go to finish'].filter(Boolean).join(' · ')}</span>
    <div class="dictation-cleanup" role="radiogroup" aria-label="Clean up">
      {#each CLEANUPS as choice (choice.mode)}
        <span hidden id={group + choice.mode}>{choice.title} {choice.sends}</span>
        <label class:on={cleanup === choice.mode} title={choice.title}><input type="radio" aria-describedby={group + choice.mode} class="sr-only" name={group} value={choice.mode} checked={cleanup === choice.mode} disabled={!['starting', 'recording'].includes(phase)} on:change={() => chooseCleanup(choice.mode)} />{choice.label}</label>
      {/each}
    </div>
  </div>
  {#if sends}<p class="dictation-sends">{sends}</p>{/if}
  <!-- Not a live region: it would be read out, into the microphone, as it grows. -->
  {#if partial}<div bind:this={preview} class="dictation-text" class:added={!!addingTo} role="group" aria-label="Live transcript">{partial}</div>{/if}
  <div class="dictation-row">
    <button bind:this={cancelButton} type="button" class="dictation-button" aria-label="Cancel dictation" title={phase === 'recording' ? 'Discard this recording (Esc)' : 'Discard this recording'} on:click={cancel}>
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
      <span class="dictation-time" class:ending>{ending ? left + 's left' : elapsed}</span>
      <span class="sr-only" role="status">{ending ? 'Recording stops in ' + DICTATION_WARN_SECONDS + ' seconds' : ''}</span>
      <button bind:this={stopButton} type="button" class="dictation-button" aria-label="Finish dictation" title={cleanup ? 'Finish, clean up, and review the text' : 'Finish and review the text'} on:click={() => finish(false)}>
        <span class="face" class:outlined={!cleanup} class:filled={!!cleanup}><svg aria-hidden="true" viewBox="0 0 24 24"><rect x="7" y="7" width="10" height="10" rx="2" fill="currentColor" stroke="none" /></svg></span>
      </button>
      {#if !cleanup}
      <button type="button" class="dictation-button" disabled={!canSend} aria-label={'Finish and ' + sendLabel} title={'Finish and ' + sendLabel} on:click={() => finish(true)}>
        <span class="face filled"><svg aria-hidden="true" viewBox="0 0 24 24"><path d="M12 19V5m-6 6 6-6 6 6" /></svg></span>
      </button>
      {/if}
    {:else}
      <!-- svelte-ignore a11y_no_noninteractive_element_interactions -->
      <span bind:this={statusElement} on:keydown={waitingKeydown} tabindex="-1" class="dictation-status" role="status">{phase === 'starting' ? 'Starting microphone…' : phase === 'fixing' ? (cleanup === 'rewrite' ? 'Tidying…' : 'Fixing names…') : 'Transcribing…'}</span>
      {#if phase === 'fixing'}<button type="button" class="dictation-skip" on:click={() => session?.skipCleanup?.()}>Use as spoken</button>{/if}
    {/if}
  </div>
</div>

<style>
  .dictation { flex:1; display:flex; flex-direction:column; min-width:0; }
  .dictation-text { max-height:96px; overflow-y:auto; padding:6px 8px 2px; color:#f3f4f6; font-size:16px; line-height:24px; white-space:pre-wrap; overflow-wrap:anywhere; }
  .dictation-text.added { margin:2px 8px 4px; padding:2px 0 2px 10px; border-left:2px solid #67e8f9; }
  .dictation-top { display:flex; flex-wrap:wrap; align-items:center; justify-content:space-between; gap:8px; padding:0 4px 0 8px; }
  .dictation-adding { min-width:0; color:#67e8f9; font-size:12px; }
  .dictation-cleanup { display:flex; margin-left:auto; border-radius:14px; background:rgb(255 255 255 / .05); }
  .dictation-cleanup label { position:relative; display:flex; align-items:center; min-height:28px; padding:0 10px; border-radius:14px; color:#9ca3af; font-size:12px; white-space:nowrap; cursor:pointer; }
  .dictation-sends { padding:4px 8px 0; color:#9ca3af; font-size:12px; line-height:16px; }
  .dictation-cleanup label:hover { color:#f3f4f6; }
  .dictation-cleanup label.on { color:#67e8f9; background:rgb(103 232 249 / .12); }
  .dictation-cleanup label:has(:focus-visible) { outline:2px solid rgb(34 211 238 / .55); outline-offset:1px; }
  .dictation-cleanup label:has(:disabled) { cursor:default; opacity:.5; }
  .dictation-skip { flex-shrink:0; min-height:44px; padding:0 12px; border-radius:22px; color:#d1d5db; font-size:13px; text-decoration:underline; text-underline-offset:3px; }
  .dictation-skip:hover { color:#f3f4f6; }
  .dictation-skip:focus-visible { outline:2px solid rgb(34 211 238 / .55); outline-offset:1px; }
  @media (pointer: coarse) { .dictation-cleanup label { min-height:44px; } }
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
  .dictation-time.ending { color:#fbbf24; font-weight:600; }
  .dictation-status { flex:1; outline:none; color:#9ca3af; font-size:14px; }
</style>
