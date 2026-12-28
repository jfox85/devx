<!-- web/app/src/lib/terminal/MobileSessionHeader.svelte -->
<!--
  Phone-only top row of an open session: back, the session's name (tap it to
  rename) and pin. Desktop has SessionTopbar and the sidebar instead. The
  session prop can be a minimal stub ({name}) when opened from a notification.
-->
<script>
  import { tick } from 'svelte'
  import { renameSession } from '../../api.js'
  import SidebarIcon from '../SidebarIcon.svelte'

  export let rename = renameSession
  export let onStatus = null
  export let session
  export let readOnly = false
  export let workerID = ''
  export let onBack = () => {}
  export let onTogglePin = () => {}
  export let pinPending = false
  // Called with (session name, new display name or '') once a rename is saved.
  export let onRenamed = () => {}

  let editing = null // name of the session being renamed
  let value = ''
  let saving = false
  let error = ''
  let titleEl

  $: title = session.display_name || session.name
  // Another session opened meanwhile: never apply this edit to that one.
  $: if (editing && editing !== session.name) { editing = null; error = '' }

  function start() {
    value = title
    error = ''
    editing = session.name
  }

  async function close() {
    editing = null
    error = ''
    await tick()
    titleEl?.focus()
  }

  async function save() {
    if (saving) return
    const name = editing
    const typed = value.trim()
    // Empty, or the session's own name, clears the display name.
    const displayName = typed === name ? '' : typed
    saving = true
    error = ''
    try {
      await rename(name, displayName || null)
      onRenamed(name, displayName)
      if (editing === name) await close()
    } catch (e) {
      // Keep what was typed so it can be tried again.
      if (editing === name) error = e.message || 'Rename failed'
    } finally {
      saving = false
    }
  }

  function handleKeydown(event) {
    event.stopPropagation()
    if (event.isComposing || event.keyCode === 229) return
    if (event.key === 'Escape') { event.preventDefault(); if (!saving) close() }
  }

  function focusAndSelect(node) {
    node.focus()
    node.select()
  }
</script>

<div class="lg:hidden shrink-0 bg-[#0a0e1a] border-b border-[#1e2d4a]" role="group" aria-label="Session header">
  {#if editing}
    <form class="flex items-center h-11 pl-3" data-keeps-focus on:submit|preventDefault={save}>
      <input
        bind:value
        readonly={saving}
        use:focusAndSelect
        on:keydown={handleKeydown}
        aria-label={`Rename ${title}`}
        aria-invalid={error ? 'true' : undefined}
        maxlength="100"
        enterkeyhint="done"
        autocomplete="off"
        class="flex-1 min-w-0 h-9 bg-transparent text-base font-sans text-gray-100 outline-none border-b border-cyan-600"
      />
      <button type="submit" disabled={saving} class="min-w-11 h-11 px-3 text-[13px] font-sans font-semibold text-cyan-300 disabled:opacity-50">{saving ? 'Saving…' : 'Save'}</button>
      <button type="button" on:click={close} disabled={saving} aria-label="Cancel rename" class="min-w-11 h-11 text-lg text-gray-400 disabled:opacity-50">×</button>
    </form>
    {#if error}<p role="alert" class="px-3 pb-2 text-[12px] font-sans text-red-300">{error}</p>{/if}
  {:else}
    <div class="flex items-center h-11">
      <button
        type="button"
        on:click={onBack}
        class="min-w-11 h-11 shrink-0 text-gray-400 hover:text-cyan-400 font-mono"
        aria-label="Back to session list"
        title="back to session list"
      >←</button>
      {#if readOnly}
        <span class="flex-1 truncate text-[15px] font-sans font-semibold text-gray-100">{title}</span>
      {:else}
      <button
        type="button"
        bind:this={titleEl}
        on:click={start}
        aria-label={`Rename ${title}`}
        title="rename session"
        class="flex flex-1 min-w-0 h-11 items-center gap-2 text-left focus-visible:outline focus-visible:outline-2 focus-visible:outline-cyan-500"
      >
        <span class="truncate text-[15px] font-sans font-semibold text-gray-100">{title}</span>
        <SidebarIcon name="pencil" size={13} class="text-[#8597b2]" />
      </button>
      {/if}
      {#if workerID}<span class="max-w-[30%] truncate text-[11px] text-cyan-300" class:mr-3={readOnly} title={workerID}>{workerID}</span>{/if}
      {#if onStatus}<button class="min-h-11 px-2 text-cyan-300 text-xs" on:click={onStatus}>Status</button>{/if}
      {#if !readOnly}
      <button
        type="button"
        on:click={onTogglePin}
        disabled={pinPending}
        aria-pressed={!!session.pinned}
        aria-label={`${session.pinned ? 'Unpin' : 'Pin'} ${title}`}
        title={session.pinned ? 'unpin session' : 'pin session'}
        class="grid place-items-center min-w-11 h-11 shrink-0 {session.pinned ? 'text-cyan-300' : 'text-[#8597b2] hover:text-cyan-300'}"
      >{#if pinPending}<span aria-hidden="true">…</span>{:else}<SidebarIcon name="pin" size={16} />{/if}</button>
      {/if}
    </div>
  {/if}
</div>
