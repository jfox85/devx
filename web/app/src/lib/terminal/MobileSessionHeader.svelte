<!-- web/app/src/lib/terminal/MobileSessionHeader.svelte -->
<!--
  Phone-only top row of an open session: back, the session's name (tap it to
  rename) over its worker, the Chat/Terminal switch when the window has a chat,
  the artifacts panel toggle, and the actions menu (slot). The panel covers
  everything below this row, so the toggle here also closes it. Managed sessions
  (pilot/Session) have no menu: they pass onTogglePin and onStatus for buttons
  instead. Desktop has SessionTopbar and the sidebar. The session prop can be a
  minimal stub ({name}) when opened from a notification.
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
  export let onTogglePin = null
  export let pinPending = false
  // 'chat' or 'terminal'; null hides the switch (no chat in this window).
  export let view = null
  export let onView = () => {}
  export let artifactsOpen = false
  export let unseenArtifacts = 0
  export let onToggleArtifacts = null
  // Called with (session name, new display name or '') once a rename is saved.
  export let onRenamed = () => {}

  let editing = null // name of the session being renamed
  let value = ''
  let saving = false
  let error = ''
  let titleEl
  let artifactsEl

  const views = [
    { id: 'chat', label: 'Chat' },
    { id: 'terminal', label: 'Terminal' },
  ]

  $: title = session.display_name || session.name
  // Another session opened meanwhile: never apply this edit to that one.
  $: if (editing && editing !== session.name) { editing = null; error = '' }

  // After the panel closes from inside, which drops focus with it.
  export function focusArtifactsButton() {
    if (!document.activeElement || document.activeElement === document.body) artifactsEl?.focus()
  }

  // Also called by the actions menu's Rename item.
  export function startRename() {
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

<div class="lg:hidden shrink-0 bg-[#0a0e1a]" role="group" aria-label="Session header">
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
    <!-- Above an open artifacts panel, which starts right under the 44px row. -->
    {#if error}<p role="alert" class="relative z-[35] bg-[#0a0e1a] px-3 pb-2 text-[12px] font-sans text-red-300">{error}</p>{/if}
  {:else}
    <div class="flex items-center h-11">
      <button
        type="button"
        on:click={onBack}
        class="grid place-items-center min-w-11 h-11 shrink-0 text-gray-400 hover:text-cyan-400"
        aria-label="Back to session list"
        title="back to session list"
      ><SidebarIcon name="back" size={18} /></button>
      {#if readOnly}
        <span class="flex flex-1 min-w-0 flex-col justify-center pr-3 leading-tight">
          <span class="truncate text-[15px] font-sans font-semibold text-gray-100">{title}</span>
          {#if workerID}<span class="truncate text-[11px] text-cyan-300" title={workerID}>{workerID}</span>{/if}
        </span>
      {:else}
      <button
        type="button"
        bind:this={titleEl}
        on:click={startRename}
        aria-label={`Rename ${title}${workerID ? ` on ${workerID}` : ''}`}
        title="rename session"
        class="flex flex-1 min-w-0 h-11 flex-col justify-center text-left leading-tight focus-visible:outline focus-visible:outline-2 focus-visible:outline-cyan-500"
      >
        <span class="max-w-full truncate text-[15px] font-sans font-semibold text-gray-100">{title}</span>
        {#if workerID}<span class="max-w-full truncate text-[11px] text-cyan-300" title={workerID}>{workerID}</span>{/if}
      </button>
      {/if}
      {#if view}
        <!-- The track is drawn shorter than the 44px touch targets on it. -->
        <div class="relative flex shrink-0 ml-2" role="group" aria-label="Workspace view">
          <span class="absolute inset-x-0 inset-y-1 rounded-[10px] bg-white/[0.06]" aria-hidden="true"></span>
          {#each views as option}
            <button
              type="button"
              on:click={() => onView(option.id)}
              aria-pressed={view === option.id}
              aria-label={option.label}
              title={option.label}
              class="relative grid place-items-center w-11 h-11"
            ><span class="grid place-items-center w-[38px] h-[30px] rounded-[7px] {view === option.id ? 'bg-white/[0.13] text-gray-100' : 'text-[#8597b2]'}"><SidebarIcon name={option.id} size={16} /></span></button>
          {/each}
        </div>
      {/if}
      {#if onStatus}<button class="min-h-11 px-2 text-cyan-300 text-xs" on:click={onStatus}>Status</button>{/if}
      {#if onTogglePin && !readOnly}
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
      {#if onToggleArtifacts}
      <button
        type="button"
        bind:this={artifactsEl}
        on:click={onToggleArtifacts}
        aria-label={unseenArtifacts > 0 && !artifactsOpen ? `Artifacts, ${unseenArtifacts} new` : 'Artifacts'}
        aria-expanded={artifactsOpen}
        title={artifactsOpen ? 'close artifacts' : 'open artifacts'}
        class="relative grid place-items-center w-11 h-11 shrink-0 {artifactsOpen ? 'text-cyan-300' : 'text-gray-400 hover:text-cyan-300'}"
      ><span class="grid place-items-center w-9 h-9 rounded-[10px] {artifactsOpen ? 'bg-cyan-400/15' : ''}"><SidebarIcon name="panel" size={18} /></span>{#if unseenArtifacts > 0 && !artifactsOpen}<span class="absolute top-2 right-2 w-1.5 h-1.5 rounded-full bg-cyan-400" aria-hidden="true"></span>{/if}</button>
      {/if}
      <slot name="actions" />
    </div>
  {/if}
</div>
