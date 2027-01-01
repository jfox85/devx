<script>
  // The dictation choices in a + menu: clean up, and the shortcut. ComposerMenu
  // styles the rows.
  import { tick } from 'svelte'
  import { CLEANUPS, dictationCleanup } from './dictation.js'
  import { dictationShortcut, hasKeyboard, shortcutFromKey, shortcutText } from './dictationHotkey.js'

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
  <hr />
  <label>
    <svg aria-hidden="true" viewBox="0 0 24 24"><rect x="9" y="2" width="6" height="13" rx="3" /><path d="M5 11v1a7 7 0 0 0 14 0v-1M12 19v3" /></svg>
    Dictation
    <select aria-label="Dictation clean up" aria-describedby={sendsId} bind:value={$dictationCleanup} on:change={event => say(sentBy(event.currentTarget.value))}>{#each CLEANUPS as choice}<option value={choice.mode} title={choice.title}>{choice.label}</option>{/each}</select>
  </label>
  <p id={sendsId} class:none={!sends}>{sends}</p>
  <button bind:this={button} type="button" class="shortcut" class:keyboard={$hasKeyboard} data-shortcut-input={choosing ? '' : undefined} class:choosing title="Change the dictation shortcut in this browser"
    on:click={choose} on:keydown={keydown} on:blur={() => { if (choosing) stop('') }}>
    <svg aria-hidden="true" viewBox="0 0 24 24"><rect x="2" y="6" width="20" height="12" rx="2" /><path d="M6 10h.01M10 10h.01M14 10h.01M18 10h.01M8 14h8" /></svg>
    {#if choosing}Press keys…{:else}Shortcut <span class="value">{shortcutText($dictationShortcut) || 'off'}</span>{/if}
  </button>
  <span role="status" class="status" class:sr-only={!choosing}>{message}</span>
</div>

<style>
  /* The select covers its row, so that all of the row opens it. */
  label { position:relative; }
  select { position:absolute; inset:0; width:100%; height:100%; padding:0 28px 0 120px; border-radius:inherit; appearance:none; border:0; outline:none; color:#9ca3af; font:inherit; text-align:right; text-align-last:right; cursor:pointer;
    background:url("data:image/svg+xml,%3Csvg xmlns='http://www.w3.org/2000/svg' viewBox='0 0 24 24' fill='none' stroke='%239ca3af' stroke-width='2' stroke-linecap='round' stroke-linejoin='round'%3E%3Cpath d='m8 9 4-4 4 4M8 15l4 4 4-4'/%3E%3C/svg%3E") no-repeat right 10px center / 14px; }
  option { background:#1c2638; color:#e5e7eb; }
  .value { margin-left:auto; color:#9ca3af; }
  button.choosing { color:#67e8f9; }
  .status:not(.sr-only), p { display:block; padding:0 10px 8px 42px; color:#9ca3af; font-size:12px; line-height:16px; }
  p.none { display:none; }
  @media (min-width:1024px) and (pointer:fine) { .status:not(.sr-only), p { padding-left:40px; } }
  /* Still there while empty: screen readers miss a region that comes with its text. */
  .status:empty { padding:0 !important; }
  /* A phone has no keys to press, unless one was. */
  @media not all and (any-pointer:fine) { .shortcut:not(.keyboard) { display:none !important; } }
</style>
