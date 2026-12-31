<script>
  // The dictation choices in a + menu: clean up, and the shortcut.
  import { tick } from 'svelte'
  import { CLEANUPS, dictationCleanup } from './dictation.js'
  import { dictationShortcut, shortcutFromKey, shortcutText } from './dictationHotkey.js'

  const sendsId = 'dictation-sends-' + Math.random().toString(36).slice(2)
  const sentBy = mode => CLEANUPS.find(choice => choice.mode === mode)?.sends ?? ''
  $: sends = sentBy($dictationCleanup)
  let choosing = false, message = '', button

  // Emptied first, so that the same message twice is also read out twice.
  async function say(text) {
    message = ''
    await tick()
    message = text
  }
  function stop(text) {
    choosing = false
    say(text)
  }
  const current = value => value ? 'Dictation shortcut is ' + shortcutText(value) : 'Dictation shortcut is off'

  function choose() {
    if (choosing) return stop(current($dictationShortcut))
    choosing = true
    say('Press the new keys. Esc keeps the old ones, Delete turns it off.')
    button.focus() // Safari does not focus a clicked button
  }
  function keydown(event) {
    if (!choosing || event.key === 'Tab') return
    // Every key is for this button: not for the dialog, the page or the browser.
    event.preventDefault()
    event.stopPropagation()
    if (event.repeat) return
    const plain = !event.altKey && !event.ctrlKey && !event.metaKey && !event.shiftKey
    if (plain && event.key === 'Escape') return stop(current($dictationShortcut))
    if (plain && ['Backspace', 'Delete'].includes(event.key)) return save(null)
    const result = shortcutFromKey(event)
    if (result?.error) say(result.error)
    else if (result) save(result.shortcut)
  }
  function save(value) {
    dictationShortcut.set(value)
    stop(current(value))
  }
</script>

<div class="settings" role="group" aria-label="Dictation settings">
  <label>Dictation<select aria-label="Dictation clean up" aria-describedby={sendsId} bind:value={$dictationCleanup} on:change={event => say(sentBy(event.currentTarget.value))}>{#each CLEANUPS as choice}<option value={choice.mode} title={choice.title}>{choice.label}</option>{/each}</select></label>
  <button bind:this={button} type="button" data-shortcut-input={choosing ? '' : undefined} class:choosing title="Change the dictation shortcut in this browser"
    on:click={choose} on:keydown={keydown} on:blur={() => { if (choosing) stop('') }}>{choosing ? 'Press keys…' : 'Shortcut ' + (shortcutText($dictationShortcut) || 'off')}</button>
  <span role="status" class:sr-only={!choosing}>{message}</span>
  <p id={sendsId} class:none={!sends}>{sends}</p>
</div>

<style>
  .settings { display:flex; flex-wrap:wrap; align-items:center; gap:6px; color:#d1d5db; font-size:13px; }
  label, button { display:flex; align-items:center; gap:4px; min-height:44px; padding:0 12px; border:1px solid rgb(255 255 255 / .1); border-radius:8px; }
  label { padding-right:4px; }
  select { min-height:42px; background:#141b2b; color:#d1d5db; }
  button:hover { color:#fff; background:rgb(255 255 255 / .05); }
  button:focus-visible { outline:2px solid rgb(34 211 238 / .55); outline-offset:1px; }
  button.choosing { color:#67e8f9; border-color:#0891b2; }
  span, p { color:#9ca3af; font-size:12px; }
  p { flex-basis:100%; }
  p.none { display:none; }
  @media (min-width:1024px) and (pointer:fine) { label, button { min-height:32px; } select { min-height:30px; } }
</style>
