import { captureEvidence } from './evidence.js'
import { test, expect } from '@playwright/test'
import { resolve } from 'node:path'
import { fileURLToPath } from 'node:url'
import { expectComposerValue } from './composer-value.js'
const dir=fileURLToPath(new URL('../../../.artifacts/pi-chat/artifact-gallery',import.meta.url))
const binding={instance:'launch-1',session_id:'pi-1',pane_id:'%1',window_id:'@1'}
const path='/sessions/chat-test/artifacts/'
const screenshot={id:'shot',title:'Mobile composer',type:'screenshot',file:'screenshots/composer.png',url:path+'screenshots/composer.png',created:'2026-11-28T18:00:00Z'}
const report={id:'report',title:'Design review',type:'report',file:'review.html',url:path+'review.html',created:'2026-11-28T17:00:00Z'}
const video={id:'video',title:'Interaction recording',type:'recording',file:'demo.mp4',url:path+'demo.mp4',created:'2026-11-28T16:00:00Z'}
const log={id:'log',title:'Verification log',type:'log',file:'checks.txt',url:path+'checks.txt',created:'2026-11-28T15:00:00Z'}
const WEBM=Buffer.from('GkXfo59ChoEBQveBAULygQRC84EIQoKEd2VibUKHgQJChYECGFOAZwEAAAAAAAQtEU2bdLpNu4tTq4QVSalmU6yBoU27i1OrhBZUrmtTrIHWTbuMU6uEElTDZ1OsggEyTbuMU6uEHFO7a1OsggQX7AEAAAAAAABZAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAVSalmsCrXsYMPQkBNgIxMYXZmNjMuMS4xMDJXQYxMYXZmNjMuMS4xMDJEiYhAj0AAAAAAABZUrmvXrgEAAAAAAABO14EBc8WI+FK0qxIGNrmcgQAitZyDdW5kiIEAhoVWX1ZQOYOBASPjg4QCYloA4JCwgaC6gVqagQJVsIRVuYEBVe6BAOwBAAAAAAAAAgAAElTDZ/5zc59jwIBnyJlFo4dFTkNPREVSRIeMTGF2ZjYzLjEuMTAyc3PZY8CLY8WI+FK0qxIGNrlnyKRFo4dFTkNPREVSRIeXTGF2YzYzLjEuMTAyIGxpYnZweC12cDlnyKFFo4hEVVJBVElPTkSHkzAwOjAwOjAxLjAwMDAwMDAwMAAfQ7Z1QlzngQCjr4EAAICCSYNCAAnwBZYAOCQcGEoAADBwAAB9Rjf//8dA3/50g+ZjqHS/3LzcXSQAo5WBACgAhgBAkpwAUAAAAyAAAFn5huCjlYEAUACGAECSnABO4AADIAAAWfmG4KOVgQB4AIYAQJKcAFAAAAMgAABZ+Ybgo5WBAKAAhgBAkpwATUAAAyAAAFn5huCjlYEAyACGAECSnABQAAADIAAAWfmG4KOVgQDwAIYAQJKcAE7gAAMgAABZ+Ybgo5WBARgAhgBAkpwAUAAAAyAAAFn5huCjlYEBQACGAECSnABKIAADIAAAWfmG4KOVgQFoAIYAQJKcAFAAAAMgAABZ+Ybgo5WBAZAAhgDAkpwASiAAAyAAAFn5huCjlYEBuACGAECSnABQAAADIAAAWfmG4KOVgQHgAIYAQJKcAE1AAAMgAABZ+Ybgo5WBAggAhgBAkpwAUAAAAyAAAFn5huCjlYECMACGAECSnABO4AADIAAAWfmG4KOVgQJYAIYAQJKcAFAAAAMgAABZ+Ybgo5WBAoAAhgBAkpwASiAAAyAAAFn5huCjlYECqACGAECSnABQAAADIAAAWfmG4KOVgQLQAIYAQJKcAE7gAAMgAABZ+Ybgo5WBAvgAhgBAkpwAUAAAAyAAAFn5huCjlYEDIACGAMCSnABKIAADIAAAWfmG4KOVgQNIAIYAQJKcAFAAAAMgAABZ+Ybgo5WBA3AAhgBAkpwATuAAAyAAAFn5huCjlYEDmACGAECSnABQAAADIAAAWfmG4KOVgQPAAIYAQJKcAEogAAMgAABZ+YbgHFO7a5G7j7OBALeK94EB8YIBtfCBAw==','base64')
const svg='<svg xmlns="http://www.w3.org/2000/svg" width="390" height="844"><rect width="390" height="844" fill="#0a0e1a"/><text x="24" y="50" fill="#e5e7eb" font-size="20" font-family="sans-serif">Pi · Live</text><rect x="20" y="100" width="350" height="140" rx="20" fill="#1e293b"/><text x="40" y="145" fill="#e5e7eb" font-size="18" font-family="sans-serif">A cleaner mobile composer</text><text x="40" y="180" fill="#94a3b8" font-size="14" font-family="sans-serif">Full-width text. Compact controls.</text><rect x="20" y="700" width="350" height="100" rx="24" fill="#1e293b"/><text x="40" y="735" fill="#e5e7eb" font-size="16" font-family="sans-serif">A short message</text><circle cx="338" cy="770" r="18" fill="#f1f5f9"/><text x="331" y="777" fill="#0a0e1a" font-size="24">↑</text></svg>'
async function start(page,{images=false,readonly=false,failed=false,brokenImage=false,relative=false,messages=null}={}){
 page.on('pageerror',error=>console.error('PAGEERROR',error.message));const posts=[],state={artifacts:[screenshot,report,video,log],failed,gets:0},origin=new URL(test.info().project.use.baseURL||'http://127.0.0.1:4173').origin
 const snapshot={...binding,revision:1,state:'idle',capabilities:{images,commands:true,models:true,runtime_updates:true,queue_edit:true},bridge_update:{state:'current'},read_only:readonly,model:'faux/test',messages:messages||[{id:'user-art',role:'user',text:'Can you review '+(relative?'':origin)+screenshot.url+'?'},{id:'assistant-art',role:'assistant',text:'Here is [the design review]('+(relative?'':origin)+report.url+'). Compare it with '+(relative?'':origin)+screenshot.url+'\n\nExternal: https://example.com/sessions/chat-test/artifacts/screenshots/composer.png\n\n```text\n'+origin+screenshot.url+'\n```'}]}
 await page.addInitScript(snapshot=>{if(window!==window.top)return;localStorage.setItem('devx_authed','1');window.EventSource=class{constructor(){this.closed=false}addEventListener(type,callback){if(type==='snapshot')setTimeout(()=>{if(!this.closed)callback({data:JSON.stringify(snapshot)})},0)}close(){this.closed=true}}},snapshot)
 await page.route('**/api/**',route=>{const url=new URL(route.request().url());let json={}
  if(url.pathname==='/api/sessions')json={sessions:[{name:'chat-test',display_name:'Chat test',project_alias:'devx',branch:'main',target_type:'host',status:{priority:5,color:'green',badges:[]},stale:{},ports:{},routes:{},artifact_count:4}],stale_summary:{total:1}}
  if(url.pathname==='/api/settings')json={usage_enabled:false}
  if(url.pathname==='/api/windows')json={windows:[{index:0,name:'pi',active:true},{index:1,name:'shell',active:false}]}
  if(url.pathname==='/api/pi-chat')json={available:true,binding,snapshot}
  if(url.pathname==='/api/pi-chat/capabilities')json={...binding,commands:[]}
  if(url.pathname==='/api/pi-chat/commands'){posts.push(route.request().postDataJSON());json={state:'accepted'}}
  if(url.pathname==='/api/artifacts'){state.gets++;return state.failed?route.fulfill({status:500,json:{error:'unavailable'}}):route.fulfill({json:{artifacts:state.artifacts}})}
  if(url.pathname==='/api/asks/pending')json={requests:[]}
  if(url.pathname==='/api/terminal/activity-receipt')json={receipt:'fixture'}
  if(url.pathname==='/api/events')return route.abort();return route.fulfill({json})})
 await page.route(/^http:\/\/[^/]+\/terminal\//,route=>route.fulfill({contentType:'text/html',body:'<html><body>Terminal fixture</body></html>'}))
 await page.route('**/sessions/chat-test/artifacts/**',route=>{const url=new URL(route.request().url());if(url.pathname.endsWith('.png'))return brokenImage?route.abort():route.fulfill({contentType:'image/svg+xml',body:svg});if(url.pathname.endsWith('.html'))return route.fulfill({contentType:'text/html',body:'<html><body><h1>Design review</h1><p>Compact composer controls verified.</p><script>parent.__artifactScriptRan=true</script></body></html>'});if(url.pathname.endsWith('.txt'))return route.fulfill({contentType:'text/plain',body:'146 browser tests passed\nPi E2E passed'});return route.fulfill({contentType:'video/webm',body:WEBM})})
 await page.route(/^https:\/\//,route=>route.abort());await page.goto('/');await page.getByRole('button',{name:/^Chat test/}).click();await expect(page.getByRole('combobox',{name:'Message Pi',exact:true})).toBeVisible();return {posts,state,snapshot}
}
const viewer=page=>page.getByRole('dialog',{name:'artifact viewer',exact:true})
const artifactButton=(scope,title)=>scope.getByRole('button',{name:'View artifact: '+title,exact:true})
for (const width of [1180,390]) test.describe(`markup layout at ${width}`,()=>{
 test.use({viewport:{width,height:width===390?844:900},hasTouch:width===390})
 test('labeled tools and note stay visible while drawing',async({page})=>{
  const {posts}=await start(page,{images:true})
  await artifactButton(page.locator('[data-message-id="assistant-art"]'),'Mobile composer').click()
  const v=viewer(page),button=name=>v.getByRole('button',{name,exact:true})
  await button('Mark up & reply').click()
  const img=v.getByLabel('Draw on Mobile composer').locator('img')
  await expect(img).toBeVisible()
  const b=await img.boundingBox()
  for(const [tool,points] of [
   ['Pen',[[38,193],[87,195],[154,192],[213,194],[277,192],[309,195]]],
   ['Ellipse',[[299,733],[374,805]]],['Arrow',[[196,616],[313,727]]],
  ]){
   await button(tool).click()
   await expect(button(tool)).toHaveAttribute('aria-pressed','true')
   for(const [i,[x,y]] of points.entries()){
    await page.mouse.move(b.x+x*b.width/390,b.y+y*b.height/844,{steps:i?8:1})
    if(!i)await page.mouse.down()
   }
   await page.mouse.up()
  }
  await expect(button('Undo')).toBeEnabled()
  await v.getByLabel('Artifact note').fill('Move Send up so it’s centered in the field. Keep the compact controls.')
  await expect(button('Add to draft')).toBeInViewport({ratio:1})
  await expect(button('Fit')).toBeInViewport({ratio:1})
  expect(await v.evaluate(el=>el.scrollWidth<=el.clientWidth)).toBe(true)
  await page.mouse.move(4,4)
  await captureEvidence(page,{path:resolve(dir,`markup-${width}.png`),animations:'disabled'})
  expect(posts).toHaveLength(0)
 })
})
 test('paste in a panel review edits the note, not a new artifact',async({page,context})=>{
  await context.grantPermissions(['clipboard-read','clipboard-write'])
  await start(page,{images:true})
  await page.evaluate(()=>window.dispatchEvent(new CustomEvent('devx:toggleArtifacts')))
  const panel=page.getByLabel('artifacts panel')
  await panel.getByRole('button',{name:'Select Mobile composer',exact:true}).click()
  await panel.getByRole('button',{name:'[view]',exact:true}).click()
  await viewer(page).getByText('Mark up & reply').click()
  const note=viewer(page).getByLabel('Artifact note')
  await page.evaluate(()=>navigator.clipboard.writeText('Pasted feedback'))
  await viewer(page).focus()
  await page.keyboard.press('ControlOrMeta+v')
  await expect(panel.getByText('New text artifact',{exact:true})).toHaveCount(0)
  await note.focus()
  await page.keyboard.press('ControlOrMeta+v')
  await expect(note).toHaveValue('Pasted feedback')
  await expect(panel.getByText('New text artifact',{exact:true})).toHaveCount(0)
  await captureEvidence(page,{path:resolve(dir,'pasted-note.png')})
 })
 test('export freezes strokes and history until the marked copy is ready',async({page})=>{
  await start(page,{images:true})
  await artifactButton(page.locator('[data-message-id="assistant-art"]'),'Mobile composer').click()
  const v=viewer(page),button=name=>v.getByRole('button',{name,exact:true})
  await button('Mark up & reply').click()
  const stage=v.getByLabel('Draw on Mobile composer')
  await expect(stage.locator('img')).toBeVisible()
  await stage.click()
  await expect(button('Undo')).toBeEnabled()
  const drawing=()=>stage.locator('canvas').evaluate(el=>el.toDataURL())
  const before=await drawing()
  await page.evaluate(()=>{
    const encode=HTMLCanvasElement.prototype.toBlob
    HTMLCanvasElement.prototype.toBlob=function(...args){
      HTMLCanvasElement.prototype.toBlob=encode
      window.finishExport=()=>encode.apply(this,args)
    }
  })
  await button('Add to draft').click()
  await page.waitForFunction(()=>!!window.finishExport)
  await expect(v.getByTitle('Undo')).toBeDisabled()
  await expect(v.getByTitle('Clear all marks')).toBeDisabled()
  // Real pointer input: inert controls should not take a click or keyboard focus.
  for(const el of [stage,v.getByTitle('Undo'),v.getByTitle('Clear all marks')]){
    const box=await el.boundingBox()
    await page.mouse.click(box.x+box.width/2,box.y+box.height/2+(el===stage?40:0))
    expect(await drawing()).toBe(before)
  }
  await captureEvidence(page,{path:resolve(dir,'export-in-progress.png')})
  await page.evaluate(()=>window.finishExport())
  await expect(v.getByText(/Added to chat draft/)).toBeVisible()
 })
 test('side panel collects a marked image in the active chat without posting',async({page})=>{
  const {posts}=await start(page,{images:true})
  await page.evaluate(()=>window.dispatchEvent(new CustomEvent('devx:toggleArtifacts')))
  const panel=page.getByLabel('artifacts panel')
  await panel.getByRole('button',{name:'Select Mobile composer',exact:true}).click()
  await panel.getByRole('button',{name:'[view]',exact:true}).click()
  await viewer(page).getByText('Mark up & reply').click()
  const stage=viewer(page).getByLabel('Draw on Mobile composer')
  await expect(stage.locator('img')).toBeVisible()
  await stage.click()
  for (const cancel of [()=>page.keyboard.press('Escape'),()=>page.goBack()]) {
    const dialog = page.waitForEvent('dialog')
    page.once('dialog', prompt => prompt.dismiss())
    await cancel()
    expect((await dialog).message()).toContain('Discard')
    await expect(stage).toBeVisible()
  }
  await viewer(page).getByText('Add to draft').click()
  await expect(viewer(page).getByText(/Added to chat draft/)).toBeVisible()
  await page.keyboard.press('Escape')
  await expect(page.getByAltText('Marked copy')).toBeVisible()
  expect(posts).toHaveLength(0)
 })
 test('built-in artifact notes preserve the general draft and can be removed',async({page})=>{
  const {posts}=await start(page),input=page.getByRole('combobox',{name:'Message Pi',exact:true})
  await input.fill('Also update the docs')
  await artifactButton(page.locator('[data-message-id="assistant-art"]'),'Design review').click()
  for(const text of ['Make this shorter','Duplicate']){
    await viewer(page).getByText('Reply about this').click()
    await viewer(page).getByLabel('Artifact note').fill(text)
    await viewer(page).getByText('Add to draft').click()
  }
  await page.keyboard.press('Escape')
  await expectComposerValue(input,'Also update the docs')
  await page.getByLabel('Remove note for Design review').last().click()
  expect(posts).toHaveLength(0)
  await page.getByRole('button',{name:'Send',exact:true}).click()
  await expect.poll(()=>posts.length).toBe(1)
  expect(posts[0].text).toBe('Also update the docs\n\nArtifact: .artifacts/review.html (ID report)\nMake this shorter')
  expect(posts[0].images).toBeUndefined()
 })
for(const width of [390,1280])test(`inline artifacts open native gallery ${width}`,async({page})=>{
 await page.setViewportSize({width,height:844});const {posts}=await start(page),user=page.locator('[data-message-id="user-art"]'),assistant=page.locator('[data-message-id="assistant-art"]'),shot=artifactButton(user,'Mobile composer')
 await expect(shot).toBeVisible();await expect(shot.locator('img')).toBeVisible();await expect(artifactButton(assistant,'Design review')).toBeVisible();await expect(artifactButton(assistant,'Mobile composer')).toBeVisible()
 await expect(assistant.getByRole('link',{name:/example.com/})).toHaveAttribute('href','https://example.com/sessions/chat-test/artifacts/screenshots/composer.png');await expect(assistant.locator('pre')).toContainText(screenshot.url)
 await expect(shot).toHaveAttribute('title',new URL(screenshot.url,page.url()).href);await expect(assistant.getByRole('button',{name:'Open artifact link: Design review',exact:true})).toHaveAttribute('title',new URL(report.url,page.url()).href)
 const draft=page.getByRole('combobox',{name:'Message Pi',exact:true});await draft.fill('Unsent draft');await shot.click();const modal=viewer(page);await expect(modal).toBeVisible();const box=await modal.boundingBox();expect(box.width).toBe(width);expect(box.height).toBe(844);await expect(modal.getByTestId('artifact-viewer-title')).toHaveText('Mobile composer');await captureEvidence(page, {path:resolve(dir,`viewer-${width}.png`)})
 await modal.getByRole('button',{name:'next artifact',exact:true}).click();await expect(modal.getByTestId('artifact-viewer-title')).toHaveText('Design review');await expect(modal.locator('iframe')).toHaveAttribute('sandbox','');expect(await page.evaluate(()=>window.__artifactScriptRan||false)).toBe(false)
 await page.keyboard.press('Escape');await expect(modal).toBeHidden();await expect(shot).toBeFocused();await expectComposerValue(draft,'Unsent draft');await shot.click();await expect(modal).toBeVisible();await page.goBack();await expect(modal).toBeHidden();await expect(draft).toBeVisible();expect(posts).toHaveLength(0);expect(await page.evaluate(()=>document.documentElement.scrollWidth>innerWidth)).toBe(false);await draft.fill('');await page.locator('summary').filter({hasText:'Artifacts · 4'}).click();await assistant.scrollIntoViewIfNeeded();await captureEvidence(page, {path:resolve(dir,`chat-${width}.png`)})
})
test('session gallery includes unlinked videos and logs with browsable filmstrip',async({page})=>{
 await page.setViewportSize({width:390,height:844});const {posts}=await start(page),summary=page.locator('summary').filter({hasText:'Artifacts · 4'});await summary.click();const shelf=summary.locator('..');await expect(artifactButton(shelf,'Interaction recording')).toBeVisible();await artifactButton(shelf,'Interaction recording').click();const modal=viewer(page);await expect(modal.locator('video[controls]')).toHaveAttribute('controls','');await expect(modal.locator('video[controls]')).toHaveAttribute('playsinline','');await expect.poll(()=>modal.locator('video[controls]').evaluate(el=>el.readyState)).toBeGreaterThanOrEqual(2);await expect(modal.getByLabel('Artifact thumbnails')).toBeVisible();await modal.getByRole('button',{name:'View Verification log',exact:true}).click();await expect(modal.getByTestId('artifact-viewer-title')).toHaveText('Verification log');await expect(modal.locator('pre')).toContainText('146 browser tests passed');await captureEvidence(page, {path:resolve(dir,'gallery-log-390.png')});await page.keyboard.press('Escape');await page.setViewportSize({width:1280,height:844});await page.getByRole('button',{name:'Browse 4 artifacts',exact:true}).click();await expect(viewer(page)).toBeVisible();expect(posts).toHaveLength(0)
})
test('new artifacts refresh without reloading or losing draft, transient failures recover',async({page})=>{
 const {state,posts}=await start(page),input=page.getByRole('combobox',{name:'Message Pi',exact:true});await input.fill('Keep this draft');await expect(page.locator('summary').filter({hasText:'Artifacts · 4'})).toBeVisible();state.failed=true;const failedRefresh=page.waitForResponse(r=>new URL(r.url()).pathname==='/api/artifacts'&&r.status()===500);await page.evaluate(()=>window.dispatchEvent(new Event('focus')));await failedRefresh;await expect.poll(()=>state.gets,{timeout:8000}).toBeGreaterThan(1);await expect(page.locator('summary').filter({hasText:'Artifacts · 4'})).toBeVisible();state.failed=false;state.artifacts=[{...screenshot,id:'shot-new',title:'Fresh screenshot',file:'new.png',url:path+'new.png',created:'2026-11-28T19:00:00Z'},...state.artifacts];const recoveredRefresh=page.waitForResponse(r=>new URL(r.url()).pathname==='/api/artifacts'&&r.status()===200);await page.evaluate(()=>window.dispatchEvent(new Event('focus')));await recoveredRefresh;await expect(page.locator('summary').filter({hasText:'Artifacts · 5'})).toBeVisible({timeout:8000});await expectComposerValue(input,'Keep this draft');expect(posts).toHaveLength(0)
})
test('read-only conversation can review artifacts without agent mutations',async({page})=>{const {posts}=await start(page,{readonly:true});await artifactButton(page.locator('[data-message-id="user-art"]'),'Mobile composer').click();await expect(viewer(page)).toBeVisible();await page.keyboard.press('Escape');expect(posts).toHaveLength(0)})
test('broken screenshot keeps a usable card and gallery navigation',async({page})=>{await start(page,{brokenImage:true});const shot=artifactButton(page.locator('[data-message-id="user-art"]'),'Mobile composer');await expect(shot).toBeVisible();await shot.click();const modal=viewer(page);await expect(modal).toBeVisible();await modal.getByRole('button',{name:'next artifact',exact:true}).click();await expect(modal.getByTestId('artifact-viewer-title')).toHaveText('Design review')})

test('relative artifact paths in sent and received messages open registered files',async({page})=>{
 const {posts}=await start(page,{relative:true});await expect(artifactButton(page.locator('[data-message-id="user-art"]'),'Mobile composer')).toBeVisible();await artifactButton(page.locator('[data-message-id="assistant-art"]'),'Design review').click();await expect(viewer(page).getByTestId('artifact-viewer-title')).toHaveText('Design review');expect(posts).toHaveLength(0)
})

test('registered local screenshot paths surface cards while fences and suffix lookalikes stay literal',async({page})=>{
 const {posts}=await start(page,{messages:[
  {id:'local-code',role:'assistant',text:'Review `.artifacts/screenshots/composer.png` for the finished layout.'},
  {id:'local-prose',role:'assistant',text:'Screenshot: screenshots/composer.png'},
  {id:'local-fenced',role:'assistant',text:'```text\n.artifacts/screenshots/composer.png\n```'},
  {id:'local-lookalike',role:'assistant',text:'Backup `.artifacts/screenshots/composer.png.bak` and external https://example.com/.artifacts/screenshots/composer.png'}
 ]})
 const inline=page.locator('[data-message-id="local-code"]'),prose=page.locator('[data-message-id="local-prose"]'),fenced=page.locator('[data-message-id="local-fenced"]'),lookalike=page.locator('[data-message-id="local-lookalike"]')
 await expect(inline.locator('code')).toContainText('.artifacts/screenshots/composer.png')
 await expect(artifactButton(inline,'Mobile composer')).toBeVisible()
 await expect(artifactButton(prose,'Mobile composer')).toBeVisible()
 await expect(fenced.getByRole('button',{name:'View artifact: Mobile composer',exact:true})).toHaveCount(0)
 await expect(fenced.locator('pre')).toContainText('.artifacts/screenshots/composer.png')
 await expect(lookalike.getByRole('button',{name:'View artifact: Mobile composer',exact:true})).toHaveCount(0)
 await artifactButton(inline,'Mobile composer').click();await expect(viewer(page).getByTestId('artifact-viewer-title')).toHaveText('Mobile composer');await page.keyboard.press('Escape');expect(posts).toHaveLength(0)
})
