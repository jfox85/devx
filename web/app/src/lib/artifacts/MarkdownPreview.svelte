<script>
 import TableScroll from '../chat/TableScroll.svelte'
 import {markdownPreview} from './markdownPreview.js'
 export let text=''
 $: preview=markdownPreview(text)
 $: blocks=preview.blocks
</script>
{#snippet inline(tokens)}{#each tokens as t}{#if t.type==='link'&&t.href?.startsWith('devx-file:')}<code>{t.text}</code>{:else if t.type==='link'}<a href={t.href} target="_blank" rel="noopener noreferrer">{t.text}</a>{:else if t.type==='strong'}<strong>{@render inline(t.inline||[{type:'text',text:t.text}])}</strong>{:else if t.type==='em'}<em>{@render inline(t.inline||[{type:'text',text:t.text}])}</em>{:else if t.type==='code'}<code>{t.text}</code>{:else if t.type==='br'}<br/>{:else}{t.text}{/if}{/each}{/snippet}
<article class="markdown-preview">{#if preview.plain}<p role="status">{preview.truncated ? 'Large document: showing a plain-text excerpt. Open or download the file to read it all.' : 'Showing this document as plain text to keep the preview responsive.'}</p><pre aria-label="Plain text document preview"><code>{preview.text}</code></pre>{/if}{#each blocks as block}
 {#if block.type==='para'}<p>{@render inline(block.inline)}</p>
 {:else if block.type==='heading'}<svelte:element this={'h'+block.level}>{@render inline(block.inline)}</svelte:element>
 {:else if block.type==='quote'}<blockquote>{@render inline(block.inline)}</blockquote>
 {:else if block.type==='code'||block.type==='preformatted'}<pre><code>{block.text}</code></pre>
 {:else if block.type==='hr'}<hr/>
 {:else if block.type==='list'}<svelte:element this={block.ordered?'ol':'ul'} start={block.ordered?block.start:undefined}>{#each block.items as item}<li>{@render inline(item)}</li>{/each}</svelte:element>
 {:else if block.type==='table'}<TableScroll><table><thead><tr>{#each block.headers as cell}<th>{@render inline(cell)}</th>{/each}</tr></thead><tbody>{#each block.rows as row}<tr>{#each row as cell}<td>{@render inline(cell)}</td>{/each}</tr>{/each}</tbody></table></TableScroll>{/if}
{/each}</article>
<style>.markdown-preview{padding:24px;max-width:960px;margin:auto;line-height:1.7;overflow-wrap:anywhere}.markdown-preview :global(p){margin:0 0 1em}.markdown-preview :global(a){color:#67e8f9;text-decoration:underline}.markdown-preview :global(h1){font-size:1.8em}.markdown-preview :global(h2){font-size:1.5em}.markdown-preview :global(h3){font-size:1.25em}.markdown-preview :global(pre){overflow:auto;white-space:pre;padding:16px;background:#172131;border-radius:8px}.markdown-preview :global(ul){list-style:disc;padding-left:24px}.markdown-preview :global(ol){list-style:decimal;padding-left:24px}.markdown-preview :global(blockquote){border-left:3px solid #536079;padding-left:16px}.markdown-preview :global(th),.markdown-preview :global(td){padding:8px 12px;border:1px solid #536079;text-align:left}.markdown-preview :global(table){border-collapse:collapse}.markdown-preview :global(h1),.markdown-preview :global(h2),.markdown-preview :global(h3),.markdown-preview :global(h4),.markdown-preview :global(h5),.markdown-preview :global(h6){font-weight:650;line-height:1.3;margin:1.2em 0 .6em}.markdown-preview :global(code){font-family:monospace;font-size:.9em;background:#ffffff10;padding:2px 5px;border-radius:4px}.markdown-preview :global(pre code){background:none;padding:0}</style>
