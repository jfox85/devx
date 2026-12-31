<script>
  // The dictation choices in a + menu: clean up, and the shortcut.
  import { CLEANUPS, loadCleanup, saveCleanup } from './dictation.js'
  import { dictationShortcut, shortcutFromKey, shortcutText } from './dictationHotkey.js'

  let choosing = false, message = '', button

  function choose() {
    choosing = !choosing
    message = ''
    button.focus() // Safari does not focus a clicked button
  }
  function keydown(event) {
    if (!choosing || event.key === 'Tab') return
    // Every key is for this button: not for the dialog, the page or the browser.
    event.preventDefault()
    event.stopPropagation()
    if (event.repeat) return
    const plain = !event.altKey && !event.ctrlKey && !event.metaKey && !event.shiftKey
    if (plain && event.key === 'Escape') { choosing = false; message = ''; return }
    if (plain && ['Backspace', 'Delete'].includes(event.key)) return save(null)
    const result = shortcutFromKey(event)
    if (result?.error) message = result.error
    else if (result) save(result.shortcut)
  }
  function save(value) {
    dictationShortcut.set(value)
    choosing = false
    message = ''
  }
</script>

<div class="settings" role="group" aria-label="Dictation settings">
  <label>Dictation<select aria-label="Dictation clean up" value={loadCleanup()} on:change={event => saveCleanup(event.currentTarget.value)}>{#each CLEANUPS as choice}<option value={choice.mode} title={choice.title}>{choice.label}</option>{/each}</select></label>
  <button bind:this={button} type="button" data-shortcut-input class:choosing aria-label={choosing ? 'Press the new dictation shortcut' : 'Dictation shortcut: ' + (shortcutText($dictationShortcut) || 'off') + '. Change'} title="Change the dictation shortcut in this browser"
    on:click={choose} on:keydown={keydown} on:blur={() => { choosing = false; message = '' }}>{choosing ? 'Press keys…' : 'Shortcut ' + (shortcutText($dictationShortcut) || 'off')}</button>
  {#if choosing}<span role="status">{message || 'Esc keeps it, Delete turns it off'}</span>{/if}
</div>

<style>
  .settings { display:flex; flex-wrap:wrap; align-items:center; gap:6px; color:#d1d5db; font-size:13px; }
  label, button { display:flex; align-items:center; gap:4px; min-height:44px; padding:0 12px; border:1px solid rgb(255 255 255 / .1); border-radius:8px; }
  label { padding-right:4px; }
  select { min-height:42px; background:#141b2b; color:#d1d5db; }
  button:hover { color:#fff; background:rgb(255 255 255 / .05); }
  button:focus-visible { outline:2px solid rgb(34 211 238 / .55); outline-offset:1px; }
  button.choosing { color:#67e8f9; border-color:#0891b2; }
  span { color:#9ca3af; font-size:12px; }
  @media (min-width:1024px) and (pointer:fine) { label, button { min-height:32px; } select { min-height:30px; } }
</style>
