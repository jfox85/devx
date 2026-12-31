<!-- web/app/src/lib/SidebarIcon.svelte -->
<script>
  // Line icons for the session sidebar. `bars` is the animated "agent is
  // working" mark; pass `still` to draw it without motion.
  export let name
  export let size = 16
  export let still = false
  let className = ''
  export { className as class }

  const paths = {
    bell: 'M4 17h16l-2-4V9a6 6 0 0 0-12 0v4zM10 20a2 2 0 0 0 4 0',
    pin: 'm14 3 7 7-3 1-4 4-1 5-9-9 5-1 4-4zM8.5 15.5 3 21',
    clock: 'M21 12a9 9 0 1 1-18 0 9 9 0 1 1 18 0ZM12 7v5l3 2',
    branch: 'M6 3v12m3 3a3 3 0 1 1-6 0 3 3 0 1 1 6 0ZM21 6a3 3 0 1 1-6 0 3 3 0 1 1 6 0ZM18 9c0 9-9 4-10 7',
    bot: 'M12 7V3H9m-4 4h14a1 1 0 0 1 1 1v11H4V8a1 1 0 0 1 1-1ZM1 11v4m22-4v4M9 12v2m6-2v2',
    ok: 'M21 12a9 9 0 1 1-18 0 9 9 0 1 1 18 0Zm-13 0 3 3 5-6',
    alert: 'M21 12a9 9 0 1 1-18 0 9 9 0 1 1 18 0ZM12 7v6m0 3v.2',
    help: 'M21 12a9 9 0 1 1-18 0 9 9 0 1 1 18 0ZM9.5 9a2.5 2.5 0 1 1 4 2l-1.5 1.5v.5m0 3v.2',
    layers: 'm2 8 10-5 10 5-10 5zM2 12l10 5 10-5M2 16l10 5 10-5',
    caret: 'm9 6 6 6-6 6',
    folder: 'M3 6V4h6l3 3h9v12H3z',
    shield: 'M12 2 3 6v5c0 5 4 9 9 11 5-2 9-6 9-11V6zM8 12l3 3 5-6',
    file: 'M5 3h9l5 5v13H5zM14 3v6h5M9 13h6m-6 4h4',
    reset: 'M3 4v6h6m-6 0a9 9 0 1 1 2 8',
    search: 'M17 10a7 7 0 1 1-14 0 7 7 0 0 1 14 0Zm-2 5 6 6',
    plus: 'M12 4v16M4 12h16',
    moon: 'M20 14.5A8.5 8.5 0 1 1 9.5 4a7 7 0 0 0 10.5 10.5Z',
    pencil: 'M4 20l1-5L16 4l4 4L9 19zM13 7l4 4',
    trash: 'M4 7h16M9 7V4h6v3M6 7l1 13h10l1-13M10 11v6m4-6v6',
    back: 'm12 19-7-7 7-7M5 12h14',
    panel: 'M6 4h12a3 3 0 0 1 3 3v10a3 3 0 0 1-3 3H6a3 3 0 0 1-3-3V7a3 3 0 0 1 3-3Zm8 0v16',
    more: 'M12 5.5a.5.5 0 1 0 0-1 .5.5 0 0 0 0 1Zm0 7a.5.5 0 1 0 0-1 .5.5 0 0 0 0 1Zm0 7a.5.5 0 1 0 0-1 .5.5 0 0 0 0 1Z',
    chat: 'M4 5h16v11H10l-5 4v-4H4z',
    terminal: 'M6 4h12a3 3 0 0 1 3 3v10a3 3 0 0 1-3 3H6a3 3 0 0 1-3-3V7a3 3 0 0 1 3-3Zm1 5 3 3-3 3m6 0h4',
  }
</script>

{#if name === 'bars'}
  <span class="bars {className}" class:still aria-hidden="true"><i></i><i></i><i></i></span>
{:else}
  <svg
    class="shrink-0 {className}"
    width={size}
    height={size}
    viewBox="0 0 24 24"
    fill="none"
    stroke="currentColor"
    stroke-width="1.75"
    stroke-linecap="round"
    stroke-linejoin="round"
    aria-hidden="true"
  ><path d={paths[name] || ''} /></svg>
{/if}

<style>
  .bars {
    display: inline-flex;
    align-items: center;
    gap: 2px;
    height: 13px;
    flex: none;
  }
  .bars i {
    width: 2px;
    height: 5px;
    border-radius: 2px;
    background: currentColor;
    animation: wave 0.9s alternate infinite ease-in-out;
  }
  .bars i:nth-child(2) { height: 12px; animation-delay: -0.6s; }
  .bars i:last-child { height: 8px; animation-delay: -0.3s; }
  .bars.still i { animation: none; }
  @keyframes wave { to { transform: scaleY(0.4); } }
  @media (prefers-reduced-motion: reduce) {
    .bars i { animation: none; }
  }
</style>
