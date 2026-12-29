<script>
  import { renderKind, artifactExt } from './artifactKinds.js'
  export let artifact
  export let compact = false
  let failedURL = ''
  $: kind = renderKind(artifact)
  $: failed = failedURL === artifact?.url
</script>

<span class="artifact-thumbnail" class:compact aria-hidden="true">
  {#if kind === 'image' && artifact.url && !failed}
    <img src={artifact.url} alt="" loading="lazy" decoding="async" on:error={() => failedURL = artifact.url} />
  {:else if kind === 'video' && artifact.url && !failed}
    <!-- svelte-ignore a11y_media_has_caption -->
    <video src={artifact.url} preload="metadata" muted playsinline tabindex="-1" on:error={() => failedURL = artifact.url}></video>
    <span class="play">▶</span>
  {:else}
    <span class="file-preview">
      <svg viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="1.4"><path d="M14 3H6a1 1 0 0 0-1 1v16a1 1 0 0 0 1 1h12a1 1 0 0 0 1-1V8Z"/><path d="M14 3v5h5M8 13h8M8 17h5"/></svg>
      <span>{failed ? 'Preview unavailable' : (artifactExt(artifact) || artifact?.type || 'file').toUpperCase()}</span>
    </span>
  {/if}
</span>

<style>
  .artifact-thumbnail { position:relative; display:flex; align-items:center; justify-content:center; width:100%; aspect-ratio:16/10; overflow:hidden; background:linear-gradient(145deg,#1b2435,#101622); border-radius:10px; }
  .artifact-thumbnail img,.artifact-thumbnail video { width:100%; height:100%; object-fit:contain; pointer-events:none; }
  .file-preview { display:flex; flex-direction:column; align-items:center; justify-content:center; gap:8px; color:#9ca9bd; font-size:11px; letter-spacing:.04em; }
  .file-preview svg { width:30px; height:30px; }
  .play { position:absolute; display:grid; place-items:center; width:34px; height:34px; border-radius:50%; background:#000a; color:white; font-size:13px; }
  .compact { border-radius:6px; }
  .compact .file-preview { gap:1px; font-size:8px; }
  .compact .file-preview svg { width:20px; height:20px; }
  .compact .play { width:24px; height:24px; font-size:10px; }
</style>
