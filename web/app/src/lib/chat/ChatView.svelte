<script>
  // Pi chat view for one DevX session window. The parent mounts it keyed by
  // session+window and owns discovery for the Chat/Terminal toggle; this
  // component owns its own SSE stream, rediscovery, commands and drafts via
  // chatController.js. All message content is rendered through Svelte text
  // interpolation (never {@html}), so HTML in messages displays literally.
  import { onMount, onDestroy, tick } from 'svelte'
  import { createPiChatController } from './chatController.js'
  import { parseMarkdown, groupMessages } from './chatMarkdown.js'
  import { formatMessageTime } from './chatTime.js'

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
  let copyErrorKey = ''
  let copyNotice = ''
  let copyTimer
  let copyAttempt = 0
  let disposed = false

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
  $: activeTools = [...new Set(s.messages.filter(m => m.role === 'tool' && m.streaming).map(m => m.name || 'tool'))]
  $: activity = s.connected && running
    ? activeTools.length ? 'working' : ['thinking', 'writing'].includes(snap.activity) ? snap.activity : 'working'
    : null
  $: activityLabel = activity === 'thinking' ? 'Thinking…' : activity === 'writing' ? 'Writing…' : 'Working…'
  $: toolLabel = activeTools.slice(0, 2).join(', ') + (activeTools.length > 2 ? ` +${activeTools.length - 2}` : '')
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
    const attempt = ++copyAttempt
    clearTimeout(copyTimer)
    copiedKey = ''
    copyErrorKey = ''
    copyNotice = ''
    try {
      await navigator.clipboard.writeText(text)
      if (disposed || attempt !== copyAttempt) return
      copiedKey = key
      copyNotice = 'Copied to clipboard'
      copyTimer = setTimeout(() => { copiedKey = ''; copyNotice = '' }, 1500)
    } catch {
      if (disposed || attempt !== copyAttempt) return
      copyErrorKey = key
    }
  }

  function toolSummary(group) {
    const names = [...new Set(group.tools.map(t => t.name || 'tool'))]
    const shown = names.slice(0, 3).join(', ') + (names.length > 3 ? ` +${names.length - 3}` : '')
    return `${group.tools.length} ${group.tools.length === 1 ? 'tool' : 'tools'} · ${shown}`
  }

  function handleVisibility() {
    if (document.hidden) chat.flushDrafts()
    else if (navigator.onLine === false) chat.offline()
    else chat.wake()
  }
  const handlePageHide = () => chat.flushDrafts()
  const handleOnline = () => chat.wake()
  const handleOffline = () => chat.offline()

  onMount(() => {
    document.addEventListener('visibilitychange', handleVisibility)
    window.addEventListener('pagehide', handlePageHide)
    window.addEventListener('online', handleOnline)
    window.addEventListener('offline', handleOffline)
    if (navigator.onLine === false) chat.offline()
    tick().then(() => { autoGrow(); scrollIfPinned() })
  })

  onDestroy(() => {
    disposed = true
    clearTimeout(copyTimer)
    chat.destroy()
    if (typeof document !== 'undefined') document.removeEventListener('visibilitychange', handleVisibility)
    if (typeof window !== 'undefined') {
      window.removeEventListener('pagehide', handlePageHide)
      window.removeEventListener('online', handleOnline)
      window.removeEventListener('offline', handleOffline)
    }
  })
</script>

{#snippet inline(tokens)}
  {#each tokens as t}
    {#if t.type === 'text'}{t.text}{:else if t.type === 'br'}<br />{:else if t.type === 'code'}<code class="font-mono px-1.5 py-0.5 rounded-md bg-white/[0.06] text-gray-100 text-[0.875em] break-words">{t.text}</code>{:else if t.type === 'strong'}<strong class="font-semibold text-gray-100">{t.text}</strong>{:else if t.type === 'em'}<em>{t.text}</em>{:else if t.type === 'link'}<a href={t.href} target="_blank" rel="noopener noreferrer nofollow" class="text-cyan-300 underline decoration-cyan-800 underline-offset-2 break-all hover:text-cyan-100">{t.text}</a>{/if}
  {/each}
{/snippet}

{#snippet markdown(text, key)}
  {#each parseMarkdown(text) as block, bi}
    {#if block.type === 'code'}
      <div class="relative group my-4 rounded-xl border border-white/[0.06] bg-[#0d1220] overflow-hidden">
        <div class="flex items-center justify-between px-3 py-1 border-b border-white/[0.06] text-[12px] text-gray-500">
          <span>{block.lang || 'text'}</span>
          <button type="button" class="min-h-[44px] min-w-[44px] px-2 rounded-md text-gray-400 hover:text-gray-100 focus-visible:outline-2 focus-visible:outline-cyan-400" on:click={() => copyCode(`${key}:${bi}`, block.text)}>
            {copiedKey === `${key}:${bi}` ? 'Copied' : 'Copy'}
          </button>
        </div>
        <pre class="font-mono overflow-x-auto p-3 text-[13px] leading-[1.55] text-gray-200"><code>{block.text}</code></pre>
        {#if copyErrorKey === `${key}:${bi}`}<p class="px-3 pb-3 text-[13px] text-amber-200" role="alert">Couldn’t copy. Select the code text to copy manually.</p>{/if}
      </div>
    {:else if block.type === 'heading'}
      <p class="mt-6 mb-2 font-semibold text-gray-50 {block.level <= 2 ? 'text-[18px]' : 'text-[16px]'}">{@render inline(block.inline)}</p>
    {:else if block.type === 'list'}
      {#if block.ordered}
        <ol start={block.start} class="my-3 pl-6 list-decimal space-y-1.5 marker:text-gray-500">
          {#each block.items as item}<li>{@render inline(item)}</li>{/each}
        </ol>
      {:else}
        <ul class="my-3 pl-6 list-disc space-y-1.5 marker:text-gray-500">
          {#each block.items as item}<li>{@render inline(item)}</li>{/each}
        </ul>
      {/if}
    {:else if block.type === 'quote'}
      <blockquote class="my-3 pl-4 border-l-2 border-white/15 text-gray-400">{@render inline(block.inline)}</blockquote>
    {:else if block.type === 'hr'}
      <hr class="my-5 border-white/[0.06]" />
    {:else}
      <p class="my-3 first:mt-0 last:mb-0">{@render inline(block.inline)}</p>
    {/if}
  {/each}
{/snippet}

{#snippet messageFooter(message, key, isUser)}
  {@const stamp = formatMessageTime(message.timestamp)}
  <div class="flex items-center gap-2 min-h-[44px] text-[12px] text-gray-400 {isUser ? 'justify-end' : ''}">
    {#if message.streaming}
      <span aria-label={s.connected ? 'Streaming response' : 'Response paused'} role="status" aria-live="polite" class="flex items-center gap-2">
        {#if s.connected}<span class="inline-block w-1.5 h-3 rounded-sm bg-gray-400" aria-hidden="true"></span>{/if}
        {s.connected ? 'Streaming response…' : 'Response paused'}
      </span>
    {:else}
      {#if stamp}<time datetime={stamp.iso} title={stamp.title} aria-label={stamp.title}>{stamp.label}</time>{/if}
      <button type="button" aria-label={message.truncated ? 'Copy visible text' : isUser ? 'Copy message' : 'Copy response'}
        on:click={() => copyCode(`message:${key}`, message.text)}
        class="inline-flex items-center justify-center gap-1.5 min-w-[44px] min-h-[44px] px-2 rounded-lg text-gray-400 hover:text-gray-100 hover:bg-white/[0.04] focus-visible:outline-2 focus-visible:outline-offset-2 focus-visible:outline-cyan-400">
        {#if copiedKey === `message:${key}`}<span aria-hidden="true">✓</span> Copied{:else}<svg aria-hidden="true" width="14" height="14" viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="1.6"><rect x="8" y="8" width="12" height="13" rx="2"/><path d="M16 8V5a2 2 0 0 0-2-2H5a2 2 0 0 0-2 2v9a2 2 0 0 0 2 2h3"/></svg>Copy{/if}
      </button>
    {/if}
  </div>
  {#if message.truncated}<p class="text-[12px] text-gray-400 mb-2">Long message shortened. Full text is available in Terminal.</p>{/if}
  {#if copyErrorKey === `message:${key}`}<p class="text-[13px] text-amber-200 mb-2" role="alert">Couldn’t copy. Select the message text to copy manually.</p>{/if}
{/snippet}

<section class="flex flex-col h-full min-h-0 bg-[#0a0e1a] text-gray-200 font-sans font-normal" aria-label="Pi chat for {sessionName}">
  <span class="sr-only" role="status" aria-live="polite">{copyNotice}</span>
  <!-- Header: connection state, model, escape hatch to the terminal. -->
  <header class="flex items-center gap-2.5 px-4 py-2.5 border-b border-white/[0.06] bg-[#0a0e1a] shrink-0">
    <span class="w-1.5 h-1.5 rounded-full shrink-0 {status.dot}" aria-hidden="true"></span>
    <div class="min-w-0 flex-1" role="status" aria-live="polite">
      <div class="text-[14px] font-medium text-gray-100 truncate">
        {status.label}{#if waiting}<span class="font-normal text-amber-300"> · needs you</span>{/if}
      </div>
      {#if snap?.model}<div class="font-mono text-[12px] text-gray-500 truncate">{snap.model}</div>{/if}
    </div>
    <button
      type="button"
      on:click={() => onTerminal?.()}
      class="shrink-0 px-3.5 min-h-[36px] text-[13px] rounded-full border border-white/10 text-gray-300 hover:bg-white/[0.05] active:bg-white/10"
    >Terminal</button>
  </header>

  {#if s.error}
    <div class="flex items-start gap-2 px-4 py-2.5 text-[14px] leading-[1.45] border-b shrink-0 {s.phase === 'offline' || s.phase === 'error' ? 'bg-red-950/30 border-red-900/50 text-red-300' : 'bg-amber-950/20 border-amber-900/40 text-amber-200'}" role="alert">
      <span class="flex-1 min-w-0 break-words">{s.error}</span>
      {#if s.failedText}
        <button type="button" class="shrink-0 underline underline-offset-2" on:click={restoreFailed}>Restore text</button>
      {/if}
      {#if s.phase === 'live'}
        <button type="button" class="shrink-0 min-w-[36px] min-h-[36px] text-current opacity-70 hover:opacity-100" aria-label="Dismiss error" on:click={() => chat.dismissError()}>×</button>
      {/if}
    </div>
  {/if}

  <!-- Transcript -->
  <div class="relative flex-1 min-h-0">
    <div
      bind:this={listEl}
      on:scroll={handleScroll}
      class="h-full overflow-y-auto overscroll-contain px-4 py-6 text-[16px] leading-[1.6]"
      role="log"
      aria-label="Pi conversation"
      aria-live="off"
    >
      <div class="max-w-[44rem] mx-auto space-y-6 {items.length === 0 && !s.echo ? 'h-full' : ''}">
        {#if snap?.truncated}
          <p class="text-center text-[13px] text-gray-400">Some history or long output is shortened. Open Terminal for the full conversation.</p>
        {/if}

        {#if items.length === 0 && !s.echo}
          <div class="h-full flex flex-col items-center justify-center text-center gap-2 text-gray-500 px-6">
            {#if s.phase === 'unavailable'}
              <p class="text-[16px] text-gray-300">No chat-enabled Pi in this window.</p>
              <p class="text-[14px]">Start one with <code class="text-cyan-300">devx pi</code>, or use the terminal.</p>
            {:else if s.phase === 'connecting' && !snap}
              <p class="text-[16px]">Connecting to Pi…</p>
            {:else}
              <p class="text-[16px] text-gray-300">Ask Pi anything.</p>
            {/if}
          </div>
        {/if}

        {#each items as item (item.id)}
          {#if item.kind === 'tools'}
            <details class="group rounded-xl border border-white/[0.05] bg-white/[0.02] text-[13px]">
              <summary class="flex items-center gap-2 px-3 py-2 min-h-[40px] cursor-pointer select-none text-gray-500 list-none [&::-webkit-details-marker]:hidden">
                <span class="text-gray-600 transition-transform group-open:rotate-90" aria-hidden="true">▸</span>
                <span class="truncate flex-1 min-w-0">{toolSummary(item)}</span>
                {#if item.errors}<span class="shrink-0 text-[12px] text-red-400">{item.errors} failed</span>{/if}
                {#if item.running}<span class="shrink-0 text-[12px] text-gray-400 animate-pulse">running…</span>{/if}
              </summary>
              <div class="border-t border-white/[0.05] divide-y divide-white/[0.05]">
                {#each item.tools as tool, ti (ti)}
                  <div class="px-3 py-2.5">
                    <div class="flex items-center gap-2 text-[12px] mb-1.5">
                      <span class="{tool.error ? 'text-red-400' : 'text-gray-400'}">{tool.name || 'tool'}</span>
                      {#if tool.error}<span class="text-red-400/80">error</span>{/if}
                      {#if tool.streaming}<span class="text-cyan-300/80 animate-pulse">running</span>{/if}
                    </div>
                    {#if tool.text}
                      <pre class="font-mono max-h-48 overflow-auto whitespace-pre-wrap break-words text-[12px] leading-[1.55] {tool.error ? 'text-red-300/90' : 'text-gray-400'}">{tool.text}</pre>
                    {/if}
                  </div>
                {/each}
              </div>
            </details>
          {:else if item.message.role === 'user'}
            <article class="flex flex-col items-end" aria-label="Your message">
              <div class="max-w-[85%] rounded-[20px] rounded-br-md px-4 py-2.5 bg-[#1c2638] text-gray-50 text-[16px] leading-[1.5] whitespace-pre-wrap break-words" data-message-text>{item.message.text}</div>
              {@render messageFooter(item.message, item.id, true)}
            </article>
          {:else if item.message.text}
            <article class="max-w-full min-w-0 break-words {item.message.error ? 'text-red-300' : 'text-gray-200'}" aria-label="Pi response" aria-busy={!!item.message.streaming && s.connected}>
              <div data-message-text>{@render markdown(item.message.text, item.id)}</div>
              {@render messageFooter(item.message, item.id, false)}
            </article>
          {/if}
        {/each}

        {#if s.echo}
          <!-- Optimistic echo until the snapshot shows the message. -->
          <div class="flex justify-end">
            <div class="max-w-[85%] rounded-[20px] rounded-br-md px-4 py-2.5 bg-[#1c2638] opacity-70 text-gray-100 text-[16px] leading-[1.5] whitespace-pre-wrap break-words">
              {s.echo.text}
              <div class="mt-1 text-[12px] text-gray-400 text-right">
                {s.pending?.status === 'unknown' ? 'delivery unknown' : s.pending ? 'sending…' : 'delivered'}
              </div>
            </div>
          </div>
        {/if}
      </div>
    </div>

    {#if !stickToBottom}
      <button
        type="button"
        on:click={jumpToLatest}
        class="absolute bottom-3 right-4 px-3 py-1.5 rounded-full text-[13px] font-medium bg-[#1c2638]/90 backdrop-blur text-gray-100 border border-white/10 shadow"
      >Jump to latest ↓</button>
    {/if}
  </div>

  {#if activity}
    <div class="shrink-0 px-4 pb-2 pt-2" aria-label="Pi activity">
      <div class="max-w-[44rem] mx-auto flex items-center gap-2 text-[14px] leading-6 text-gray-400 min-w-0">
        <span class="w-1.5 h-1.5 rounded-full bg-gray-400 motion-safe:animate-pulse shrink-0" aria-hidden="true"></span>
        <span role="status" aria-live="polite">{activityLabel}</span>
        {#if toolLabel}<span class="truncate font-mono text-[12px]" title={toolLabel}>· {toolLabel}</span>{/if}
      </div>
    </div>
  {/if}

  {#if waiting}
    <div class="flex items-center gap-2 px-4 py-2.5 text-[14px] leading-[1.45] bg-amber-950/25 border-t border-amber-900/40 text-amber-200 shrink-0" role="status">
      <span class="flex-1 min-w-0 break-words">Pi is waiting: {snap.waiting?.title || 'input needed'}</span>
      <button type="button" class="shrink-0 underline underline-offset-2" on:click={() => onTerminal?.()}>Answer in terminal</button>
    </div>
  {/if}

  {#if s.pending?.status === 'unknown'}
    <div class="px-4 py-2.5 text-[14px] leading-[1.45] bg-amber-950/25 border-t border-amber-900/40 text-amber-200 shrink-0" role="alert">
      <p class="break-words">
        {#if s.pending.instanceChanged}
          Not sure Pi got your last message — that Pi has restarted, so it can't be checked. Check Terminal before sending it again.
        {:else}
          Not sure Pi got your last message yet. Check Terminal before sending it again; it won't be retried automatically.
        {/if}
      </p>
      <div class="mt-1.5 flex flex-wrap gap-x-3 gap-y-1">
        {#if !s.pending.instanceChanged}
          <button type="button" class="underline underline-offset-2 disabled:opacity-40" disabled={!s.connected} on:click={() => chat.checkPending()}>Check again</button>
        {/if}
        <button type="button" class="underline underline-offset-2" on:click={dismissPending}>Checked Terminal — edit</button>
      </div>
    </div>
  {/if}

  <!-- Composer -->
  <form
    class="shrink-0 bg-[#0a0e1a] px-3 pt-2 pb-[max(0.75rem,env(safe-area-inset-bottom))]"
    on:submit|preventDefault={submit}
  >
    <div class="flex items-end gap-2 max-w-[44rem] mx-auto rounded-[24px] bg-[#141b2b] border border-white/[0.08] focus-within:border-white/20 p-1.5 pl-4">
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
        class="flex-1 min-w-0 resize-none max-h-[200px] overflow-auto bg-transparent border-0 outline-none px-0 py-2 text-[16px] leading-[1.5] text-gray-100 placeholder-gray-500"
      ></textarea>
      {#if showStop}
        <button
          type="button"
          on:click={() => chat.stop()}
          disabled={!s.canStop}
          class="shrink-0 min-h-[44px] min-w-[64px] px-3 rounded-full text-[14px] font-medium border border-red-900/70 bg-red-950/40 text-red-200 active:bg-red-900/40 disabled:opacity-40"
        >{s.stopping ? 'Stopping…' : 'Stop'}</button>
      {:else}
        <button
          type="submit"
          disabled={!s.canSend}
          class="shrink-0 min-h-[44px] min-w-[64px] px-3 rounded-full text-[14px] font-medium bg-gray-100 text-[#0a0e1a] active:bg-gray-300 disabled:bg-white/10 disabled:text-gray-500"
        >Send</button>
      {/if}
    </div>
    <p id="pichat-hint" class="px-1 pt-1.5 text-[12px] text-gray-500 text-center min-h-[20px] {s.tooLong ? 'text-red-400' : ''}">{sendHint}</p>
  </form>
</section>

<style>
  button:focus-visible, summary:focus-visible {
    outline: 2px solid rgb(34 211 238 / 0.55);
    outline-offset: 3px;
  }
</style>
