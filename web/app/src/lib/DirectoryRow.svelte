<script>
  import { relativeActivity } from './sessionOrdering.js'

  export let session
  export let highlighted
  export let now
  $: seen = relativeActivity({ activity_at: session.last_seen }, now).short
  $: status = session.state === 'attention' ? 'Needs you' : session.state
</script>

<div role="listitem" class="rounded-md border {highlighted ? 'border-[#2b3950] bg-[#162235]' : 'border-transparent'}">
  <button type="button" disabled={!session.href} on:click={() => window.location.assign(session.href)}
    aria-label={`${session.href ? 'Open ' : ''}${session.display_name} on ${session.worker}, ${session.online ? status : 'offline'}`}
    class="w-full px-2 py-2 text-left rounded-md enabled:hover:bg-[#162235] disabled:cursor-default focus-visible:outline-cyan-300">
    <span class="flex items-center gap-2">
      <span class="truncate font-sans text-sm font-medium text-[#e9eff9]">{session.display_name}</span>
      <span class="ml-auto truncate max-w-[45%] font-mono text-[11px] text-cyan-300" title={session.worker}>{session.worker}</span>
    </span>
    <span class="block truncate text-[11px] text-[#9daec5]">{[session.project_alias, session.branch, session.agent].filter(Boolean).join(' · ')}</span>
    <span class="flex items-center gap-2 text-[11px] text-[#9daec5]">
      <span class={session.attention_flag ? 'text-amber-300' : ''}>{session.online ? status : 'Offline · ' + status}</span>
      <time datetime={session.last_seen} title={new Date(session.last_seen).toLocaleString()}>seen {seen}{seen === 'now' ? '' : ' ago'}</time>
      {#if session.href}<span class="ml-auto text-cyan-300">Open ↗</span>{/if}
    </span>
  </button>
</div>
