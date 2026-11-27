<script>
  // Pi chat view for one DevX session window. The parent mounts it keyed by
  // session+window and owns discovery for the Chat/Terminal toggle; this
  // component owns its own SSE stream, rediscovery, commands and drafts via
  // chatController.js. All message content is rendered through Svelte text
  // interpolation (never {@html}), so HTML in messages displays literally.
  import { onMount, onDestroy, tick } from 'svelte'
  import { createPiChatController } from './chatController.js'
  import { parseMarkdown, groupMessages } from './chatMarkdown.js'

  export let sessionName
  export let windowIndex
  /** Discovery result from GET /api/pi-chat ({available, binding?, snapshot?}) or null. */
  export let initial = null
  export let onTerminal = () => {}
  export let onBindingChange = null
  /** Test seam: injected fetch/EventSource/storage/uuid. */
  export let deps = {}

  const chat = createPiChatController({
    sessionName,
    windowIndex,
    initial,
    onBindingChange: binding => onBindingChange?.(binding),
    deps,
  })
  chat.start()

  let listEl
  let inputEl
  let stickToBottom = true
  let copiedKey = ''

  const STATUS = {
    live: { label: 'Live', dot: 'bg-emerald-400' },
    connecting: { label: 'Connecting…', dot: 'bg-amber-400 animate-pulse' },
    reconnecting: { label: 'Reconnecting…', dot: 'bg-amber-400 animate-pulse' },
    offline: { label: 'Offline', dot: 'bg-red-500' },
    unavailable: { label: 'No Pi chat here', dot: 'bg-gray-500' },
    error: { label: 'Connection error', dot: 'bg-red-500' },
  }

  $: s = $chat
  $: snap = s.snapshot
  $: items = groupMessages(s.messages)
  $: status = STATUS[s.phase] || STATUS.connecting
  $: running = !!snap && snap.state === 'running'
  $: waiting = s.connected && snap?.state === 'waiting'
  $: showStop = !!snap && snap.state !== 'idle'
  $: sendHint = !s.connected
    ? 'Waiting for a live connection'
    : waiting ? 'Answer Pi in the terminal first'
    : running ? 'Pi is working'
    : s.pending ? 'Resolve the previous message first'
    : s.tooLong ? 'Message is over 64 KiB'
    : ''

  // Keep the view pinned to the newest message unless the reader scrolled up.
  $: if (listEl && (items || s.echo)) scrollIfPinned()

  async function scrollIfPinned() {
    if (!stickToBottom) return
    await tick()
    // Mutate a local alias: invalidating the bound listEl in legacy Svelte
    // would retrigger this reactive scroll effect indefinitely.
    const element = listEl
    if (element) element.scrollTop = element.scrollHeight
  }

  function handleScroll() {
    if (!listEl) return
    stickToBottom = listEl.scrollHeight - listEl.scrollTop - listEl.clientHeight < 48
  }

  function jumpToLatest() {
    stickToBottom = true
    scrollIfPinned()
  }

  function autoGrow() {
    if (!inputEl) return
    inputEl.style.height = 'auto'
    inputEl.style.height = Math.min(inputEl.scrollHeight, 200) + 'px'
  }

  function handleInput(e) {
    chat.setDraft(e.currentTarget.value)
    autoGrow()
  }

  async function submit() {
    if (!$chat.canSend) return
    stickToBottom = true
    await chat.send()
    await tick()
    autoGrow()
  }

  function handleKeydown(e) {
    if (e.key !== 'Enter' || e.isComposing) return
    const coarse = typeof window.matchMedia === 'function' && window.matchMedia('(pointer: coarse)').matches
    // Touch keyboards: Enter is a newline; send with the button. Desktop:
    // Enter sends, Shift+Enter is a newline. Cmd/Ctrl+Enter always sends.
    if (e.metaKey || e.ctrlKey || (!coarse && !e.shiftKey)) {
      e.preventDefault()
      submit()
    }
  }

  function restoreFailed() {
    chat.restoreFailed()
    tick().then(autoGrow)
  }

  function dismissPending() {
    chat.dismissPending()
    tick().then(() => { autoGrow(); inputEl?.focus() })
  }

  async function copyCode(key, text) {
    try {
      await navigator.clipboard.writeText(text)
      copiedKey = key
      setTimeout(() => { if (copiedKey === key) copiedKey = '' }, 1200)
    } catch { /* clipboard unavailable — ignore */ }
  }

  function toolSummary(group) {
    const names = [...new Set(group.tools.map(t => t.name || 'tool'))]
    const shown = names.slice(0, 3).join(', ') + (names.length > 3 ? ` +${names.length - 3}` : '')
    return `${group.tools.length} ${group.tools.length === 1 ? 'tool' : 'tools'} · ${shown}`
  }

  function handleVisibility() {
    if (document.hidden) chat.flushDrafts()
    else chat.wake()
  }
  const handlePageHide = () => chat.flushDrafts()
  const handleOnline = () => chat.wake()

  onMount(() => {
    document.addEventListener('visibilitychange', handleVisibility)
    window.addEventListener('pagehide', handlePageHide)
    window.addEventListener('online', handleOnline)
    tick().then(() => { autoGrow(); scrollIfPinned() })
  })

  onDestroy(() => {
    chat.destroy()
    if (typeof document !== 'undefined') document.removeEventListener('visibilitychange', handleVisibility)
    if (typeof window !== 'undefined') {
      window.removeEventListener('pagehide', handlePageHide)
      window.removeEventListener('online', handleOnline)
    }
  })
</script>

{#snippet inline(tokens)}
  {#each tokens as t}
    {#if t.type === 'text'}{t.text}{:else if t.type === 'br'}<br />{:else if t.type === 'code'}<code class="px-1 py-px rounded bg-[#111a2e] text-cyan-200 text-[0.92em] break-words">{t.text}</code>{:else if t.type === 'strong'}<strong class="font-semibold text-gray-100">{t.text}</strong>{:else if t.type === 'em'}<em>{t.text}</em>{:else if t.type === 'link'}<a href={t.href} target="_blank" rel="noopener noreferrer nofollow" class="text-cyan-300 underline decoration-cyan-800 underline-offset-2 break-all hover:text-cyan-100">{t.text}</a>{/if}
  {/each}
{/snippet}

{#snippet markdown(text, key)}
  {#each parseMarkdown(text) as block, bi}
    {#if block.type === 'code'}
      <div class="relative group my-2 rounded-md border border-[#1e2d4a] bg-[#050913]">
        <div class="flex items-center justify-between px-2.5 py-1 border-b border-[#13213a] text-[10px] text-gray-500">
          <span>{block.lang || 'text'}</span>
          <button type="button" class="px-1.5 py-0.5 rounded text-gray-500 hover:text-cyan-300" on:click={() => copyCode(`${key}:${bi}`, block.text)}>
            {copiedKey === `${key}:${bi}` ? 'Copied' : 'Copy'}
          </button>
        </div>
        <pre class="overflow-x-auto p-2.5 text-[12px] leading-relaxed text-gray-200"><code>{block.text}</code></pre>
      </div>
    {:else if block.type === 'heading'}
      <p class="mt-3 mb-1 font-semibold text-gray-100 {block.level <= 2 ? 'text-[15px]' : 'text-[14px]'}">{@render inline(block.inline)}</p>
    {:else if block.type === 'list'}
      {#if block.ordered}
        <ol start={block.start} class="my-1.5 pl-5 list-decimal space-y-0.5 marker:text-gray-500">
          {#each block.items as item}<li>{@render inline(item)}</li>{/each}
        </ol>
      {:else}
        <ul class="my-1.5 pl-5 list-disc space-y-0.5 marker:text-gray-500">
          {#each block.items as item}<li>{@render inline(item)}</li>{/each}
        </ul>
      {/if}
    {:else if block.type === 'quote'}
      <blockquote class="my-1.5 pl-3 border-l-2 border-[#2a3b5c] text-gray-400">{@render inline(block.inline)}</blockquote>
    {:else if block.type === 'hr'}
      <hr class="my-3 border-[#1e2d4a]" />
    {:else}
      <p class="my-1.5 first:mt-0 last:mb-0">{@render inline(block.inline)}</p>
    {/if}
  {/each}
{/snippet}

<section class="flex flex-col h-full min-h-0 bg-[#0a0e1a] text-gray-300 font-mono" aria-label="Pi chat for {sessionName}">
  <!-- Header: connection state, model, escape hatch to the terminal. -->
  <header class="flex items-center gap-2 px-3 py-2 border-b border-[#1e2d4a] bg-[#07101f] shrink-0">
    <span class="w-2 h-2 rounded-full shrink-0 {status.dot}" aria-hidden="true"></span>
    <div class="min-w-0 flex-1" role="status" aria-live="polite">
      <div class="text-[12px] text-gray-200 truncate">
        {status.label}{#if s.connected && snap?.state === 'running'}<span class="text-cyan-300"> · working</span>{:else if waiting}<span class="text-amber-300"> · needs you</span>{/if}
      </div>
      {#if snap?.model}<div class="text-[10px] text-gray-500 truncate">{snap.model}</div>{/if}
    </div>
    <button
      type="button"
      on:click={() => onTerminal?.()}
      class="shrink-0 px-3 py-1.5 min-h-[36px] text-[12px] rounded-md border border-[#1e2d4a] text-gray-300 hover:text-cyan-200 hover:border-cyan-800 active:bg-[#0d1830]"
    >Terminal</button>
  </header>

  {#if s.error}
    <div class="flex items-start gap-2 px-3 py-2 text-[12px] border-b shrink-0 {s.phase === 'offline' || s.phase === 'error' ? 'bg-red-950/30 border-red-900/50 text-red-300' : 'bg-amber-950/20 border-amber-900/40 text-amber-200'}" role="alert">
      <span class="flex-1 min-w-0 break-words">{s.error}</span>
      {#if s.failedText}
        <button type="button" class="shrink-0 underline underline-offset-2" on:click={restoreFailed}>Restore text</button>
      {/if}
      {#if s.phase === 'live'}
        <button type="button" class="shrink-0 px-1 text-current opacity-70 hover:opacity-100" aria-label="Dismiss error" on:click={() => chat.dismissError()}>×</button>
      {/if}
    </div>
  {/if}

  <!-- Transcript -->
  <div class="relative flex-1 min-h-0">
    <div
      bind:this={listEl}
      on:scroll={handleScroll}
      class="h-full overflow-y-auto overscroll-contain px-3 py-3 space-y-3 text-[13px] leading-relaxed"
      role="log"
      aria-label="Pi conversation"
      aria-live="off"
    >
      {#if snap?.truncated}
        <p class="text-center text-[11px] text-gray-600">Earlier messages are hidden — open the terminal for the full history.</p>
      {/if}

      {#if items.length === 0 && !s.echo}
        <div class="h-full flex flex-col items-center justify-center text-center gap-2 text-gray-500 px-6">
          {#if s.phase === 'unavailable'}
            <p class="text-[13px] text-gray-400">No chat-enabled Pi in this window.</p>
            <p class="text-[11px]">Start one with <code class="text-cyan-300">devx pi</code>, or use the terminal.</p>
          {:else if s.phase === 'connecting' && !snap}
            <p class="text-[12px]">Connecting to Pi…</p>
          {:else}
            <p class="text-[13px] text-gray-400">Ask Pi anything.</p>
          {/if}
        </div>
      {/if}

      {#each items as item (item.id)}
        {#if item.kind === 'tools'}
          <details class="group rounded-md border border-[#16233d] bg-[#0b1324] text-[12px]">
            <summary class="flex items-center gap-2 px-2.5 py-1.5 cursor-pointer select-none text-gray-400 list-none [&::-webkit-details-marker]:hidden">
              <span class="text-gray-600 transition-transform group-open:rotate-90" aria-hidden="true">▸</span>
              <span class="truncate flex-1 min-w-0">{toolSummary(item)}</span>
              {#if item.errors}<span class="shrink-0 text-red-400">{item.errors} failed</span>{/if}
              {#if item.running}<span class="shrink-0 text-cyan-300 animate-pulse">running…</span>{/if}
            </summary>
            <div class="border-t border-[#16233d] divide-y divide-[#13213a]">
              {#each item.tools as tool, ti (ti)}
                <div class="px-2.5 py-2">
                  <div class="flex items-center gap-2 text-[11px] mb-1">
                    <span class="{tool.error ? 'text-red-400' : 'text-cyan-400'}">{tool.name || 'tool'}</span>
                    {#if tool.error}<span class="text-red-400/80">error</span>{/if}
                    {#if tool.streaming}<span class="text-cyan-300/80 animate-pulse">running</span>{/if}
                  </div>
                  {#if tool.text}
                    <pre class="max-h-48 overflow-auto whitespace-pre-wrap break-words text-[11px] leading-snug {tool.error ? 'text-red-300/90' : 'text-gray-400'}">{tool.text}</pre>
                  {/if}
                </div>
              {/each}
            </div>
          </details>
        {:else if item.message.role === 'user'}
          <div class="flex justify-end">
            <div class="max-w-[85%] rounded-2xl rounded-br-sm px-3 py-2 bg-[#12305a] text-gray-100 whitespace-pre-wrap break-words">{item.message.text}</div>
          </div>
        {:else}
          <div class="max-w-full break-words {item.message.error ? 'text-red-300' : 'text-gray-300'}">
            {@render markdown(item.message.text, item.id)}
            {#if item.message.streaming}<span class="inline-block w-1.5 h-3.5 align-middle bg-cyan-400/80 animate-pulse" aria-label="Pi is typing"></span>{/if}
          </div>
        {/if}
      {/each}

      {#if s.echo}
        <!-- Optimistic echo until the snapshot shows the message. -->
        <div class="flex justify-end">
          <div class="max-w-[85%] rounded-2xl rounded-br-sm px-3 py-2 bg-[#12305a]/60 text-gray-300 whitespace-pre-wrap break-words border border-dashed border-[#2a4a7a]">
            {s.echo.text}
            <div class="mt-1 text-[10px] text-gray-500 text-right">
              {s.pending?.status === 'unknown' ? 'delivery unknown' : s.pending ? 'sending…' : 'delivered'}
            </div>
          </div>
        </div>
      {/if}
    </div>

    {#if !stickToBottom}
      <button
        type="button"
        on:click={jumpToLatest}
        class="absolute bottom-2 right-3 px-2.5 py-1 rounded-full text-[11px] bg-[#12305a] text-cyan-100 border border-[#2a4a7a] shadow"
      >Jump to latest ↓</button>
    {/if}
  </div>

  {#if waiting}
    <div class="flex items-center gap-2 px-3 py-2 text-[12px] bg-amber-950/25 border-t border-amber-900/40 text-amber-200 shrink-0" role="status">
      <span class="flex-1 min-w-0 break-words">Pi is waiting: {snap.waiting?.title || 'input needed'}</span>
      <button type="button" class="shrink-0 underline underline-offset-2" on:click={() => onTerminal?.()}>Answer in terminal</button>
    </div>
  {/if}

  {#if s.pending?.status === 'unknown'}
    <div class="px-3 py-2 text-[12px] bg-amber-950/25 border-t border-amber-900/40 text-amber-200 shrink-0" role="alert">
      <p class="break-words">
        {#if s.pending.instanceChanged}
          Not sure Pi got your last message — that Pi has restarted, so it can't be checked. Check Terminal before sending it again.
        {:else}
          Not sure Pi got your last message yet. Check Terminal before sending it again; it won't be retried automatically.
        {/if}
      </p>
      <div class="mt-1.5 flex gap-3">
        {#if !s.pending.instanceChanged}
          <button type="button" class="underline underline-offset-2 disabled:opacity-40" disabled={!s.connected} on:click={() => chat.checkPending()}>Check again</button>
        {/if}
        <button type="button" class="underline underline-offset-2" on:click={dismissPending}>Checked Terminal — edit</button>
      </div>
    </div>
  {/if}

  <!-- Composer -->
  <form
    class="shrink-0 border-t border-[#1e2d4a] bg-[#07101f] px-2 pt-2 pb-[max(0.5rem,env(safe-area-inset-bottom))]"
    on:submit|preventDefault={submit}
  >
    <div class="flex items-end gap-2">
      <textarea
        bind:this={inputEl}
        value={s.draft}
        on:input={handleInput}
        on:keydown={handleKeydown}
        rows="1"
        enterkeyhint="enter"
        placeholder={s.connected ? 'Message Pi…' : 'Pi chat is not connected'}
        aria-label="Message Pi"
        aria-describedby="pichat-hint"
        class="flex-1 resize-none max-h-[200px] overflow-auto rounded-xl bg-[#030712] border border-[#1e2d4a] focus:border-cyan-700 outline-none px-3 py-2.5 text-[16px] sm:text-[13px] leading-snug text-gray-100 placeholder-gray-600"
      ></textarea>
      {#if showStop}
        <button
          type="button"
          on:click={() => chat.stop()}
          disabled={!s.canStop}
          class="shrink-0 min-h-[44px] min-w-[64px] px-3 rounded-xl text-[13px] border border-red-900/70 bg-red-950/40 text-red-200 active:bg-red-900/40 disabled:opacity-40"
        >{s.stopping ? 'Stopping…' : 'Stop'}</button>
      {:else}
        <button
          type="submit"
          disabled={!s.canSend}
          class="shrink-0 min-h-[44px] min-w-[64px] px-3 rounded-xl text-[13px] border border-cyan-800 bg-cyan-900/40 text-cyan-100 active:bg-cyan-800/50 disabled:opacity-40"
        >Send</button>
      {/if}
    </div>
    <p id="pichat-hint" class="px-1 pt-1 text-[10px] text-gray-600 min-h-[14px] {s.tooLong ? 'text-red-400' : ''}">{sendHint}</p>
  </form>
</section>
