<!-- Phone-only menu in the session's title row (see MobileSessionHeader). -->
<script>
  import { tick } from 'svelte'
  import SidebarIcon from '../SidebarIcon.svelte'

  export let open = false
  export let pinned = false
  export let pinPending = false
  export let onTogglePin = () => {}
  export let onRename = () => {}
  export let artifactsIsVisible = false
  export let onToggle = () => {}
  export let onView = () => {}
  export let onAttachImage = () => {}
  export let onNewArtifact = () => {}
  export let onInsertArtifact = () => {}
  export let onToggleArtifacts = () => {}
  export let usageEnabled = false
  export let onShowUsage = () => {}
  export let onStatus = () => {}
  // attention_flag puts an orange dot on the menu. Unseen artifacts are dotted
  // on the header's artifacts button, and counted beside the item in here.
  export let attention = false
  export let unseenArtifacts = 0

  let trigger

  // Focus goes into the menu, and back to its button unless the chosen action
  // took it somewhere else.
  function menuFocus(node) {
    node.querySelector('[role="menuitem"]:not(:disabled)')?.focus()
    return {
      destroy() {
        tick().then(() => { if (!document.activeElement || document.activeElement === document.body) trigger?.focus() })
      },
    }
  }

  function handleKeydown(event) {
    if (event.key === 'Escape') {
      event.preventDefault()
      event.stopPropagation()
      onToggle()
      return
    }
    const items = Array.from(event.currentTarget.querySelectorAll('[role="menuitem"]:not(:disabled)'))
    const at = items.indexOf(document.activeElement)
    const next = { ArrowDown: (at + 1) % items.length, ArrowUp: (at - 1 + items.length) % items.length, Home: 0, End: items.length - 1 }[event.key]
    if (next === undefined) return
    event.preventDefault()
    items[next]?.focus()
  }
</script>

<div class="lg:hidden relative shrink-0" data-actions-menu>
  <button
    type="button"
    bind:this={trigger}
    on:click={onToggle}
    title="session actions"
    aria-label={attention ? 'Session actions, needs attention' : 'Session actions'}
    class="relative grid place-items-center w-11 h-11 text-gray-400 hover:text-cyan-300 transition-colors"
    aria-expanded={open}
    aria-haspopup="menu"
  ><SidebarIcon name="more" size={18} />{#if attention}<span class="absolute top-2 right-2 w-1.5 h-1.5 rounded-full bg-orange-400" aria-hidden="true"></span>{/if}</button>
  {#if open}
    <div class="absolute right-1 top-full z-[70] w-64 max-h-[calc(100dvh-8rem)] overflow-y-auto bg-[#0b1020] border border-[#1e2d4a] rounded-lg shadow-2xl" role="menu" tabindex="-1" use:menuFocus on:keydown={handleKeydown}>
      <div class="px-3 py-2 text-[10px] uppercase tracking-wide font-mono text-cyan-500 border-b border-[#1e2d4a]">session</div>
      <button class="w-full text-left px-4 py-3 text-sm font-mono text-gray-200 hover:bg-cyan-950/30 border-b border-[#111a2e] disabled:opacity-50" role="menuitem" disabled={pinPending} on:click={onTogglePin}>{pinned ? 'Unpin session' : 'Pin session'}</button>
      <button class="w-full text-left px-4 py-3 text-sm font-mono text-gray-200 hover:bg-cyan-950/30 border-b border-[#111a2e]" role="menuitem" on:click={onRename}>Rename session</button>
      <button class="w-full text-left px-4 py-3 text-sm font-mono text-gray-200 hover:bg-cyan-950/30 border-b border-[#111a2e] flex items-center gap-2" role="menuitem" on:click={onStatus}>
        <span>Session status &amp; routes</span>
        {#if attention}<span class="w-1.5 h-1.5 rounded-full bg-orange-400 shrink-0" aria-hidden="true"></span><span class="sr-only">needs attention</span>{/if}
      </button>
      <div class="px-3 py-2 text-[10px] uppercase tracking-wide font-mono text-cyan-500 border-b border-[#1e2d4a]">terminal</div>
      <button class="w-full text-left px-4 py-3 text-sm font-mono text-gray-200 hover:bg-cyan-950/30 border-b border-[#111a2e]" role="menuitem" on:click={onView}>View terminal output</button>
      <button class="w-full text-left px-4 py-3 text-sm font-mono text-gray-200 hover:bg-cyan-950/30 border-b border-[#111a2e]" role="menuitem" on:click={onAttachImage}>Attach image</button>
      <div class="px-3 py-2 text-[10px] uppercase tracking-wide font-mono text-cyan-500 border-b border-[#1e2d4a]">artifacts</div>
      <button class="w-full text-left px-4 py-3 text-sm font-mono text-gray-200 hover:bg-cyan-950/30 border-b border-[#111a2e]" role="menuitem" on:click={onNewArtifact}>New artifact</button>
      <button class="w-full text-left px-4 py-3 text-sm font-mono text-gray-200 hover:bg-cyan-950/30 border-b border-[#111a2e]" role="menuitem" on:click={onInsertArtifact}>Insert artifact reference</button>
      <button class="w-full text-left px-4 py-3 text-sm font-mono text-gray-200 hover:bg-cyan-950/30 {usageEnabled ? 'border-b border-[#111a2e]' : ''} flex items-center gap-2" role="menuitem" on:click={onToggleArtifacts}>
        <span>{artifactsIsVisible ? 'Hide artifacts panel' : 'Show artifacts panel'}</span>
        {#if unseenArtifacts > 0}<span class="text-[10px] font-mono text-cyan-300 bg-cyan-950/60 border border-cyan-800 rounded-full px-1.5 shrink-0">{unseenArtifacts} new</span>{/if}
      </button>
      {#if usageEnabled}
        <div class="px-3 py-2 text-[10px] uppercase tracking-wide font-mono text-cyan-500 border-b border-[#1e2d4a]">usage</div>
        <button class="w-full text-left px-4 py-3 text-sm font-mono text-gray-200 hover:bg-cyan-950/30" role="menuitem" on:click={onShowUsage}>Provider usage</button>
      {/if}
    </div>
  {/if}
</div>
