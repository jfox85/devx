import { captureEvidence } from './evidence.js'
import { test, expect } from '@playwright/test'
import { readFileSync } from 'node:fs'
const previewPDF=readFileSync(new URL('./fixtures/library-preview.pdf',import.meta.url))

const binding = { instance: 'launch-1', session_id: 'pi-1', pane_id: '%1', window_id: '@1' }
const snapshot = { ...binding, revision: 1, state: 'idle', model: 'devx-faux/faux-1', messages: [
  { id: 'u1', role: 'user', text: 'A message from the terminal' },
  { id: 'a1', role: 'assistant', text: 'The same conversation in Chat.' },
] }

async function setup(page, { available = true, conversation = snapshot, catalog = null, failOnce = false, contentHandler = null, beforeMetadata = null } = {}) {
  let active = 0, failedOnce=false
  const terminalRequests = []
  const commandPosts = []
  await page.addInitScript(() => localStorage.setItem('devx_authed', '1'))
  await page.route('**/api/**', async route => {
    const url = new URL(route.request().url())
    let json = {}
    if (url.pathname === '/api/agent-library/file') {
      const source=url.searchParams.get('url'),key=source.split('art_').pop()
      const item={image:{title:'Screenshot',kind:'image',mime:'image/png'},report:{title:'Report',kind:'markdown',mime:'text/markdown'},html:{title:'HTML report',kind:'html',mime:'text/html'},pdf:{title:'PDF report',kind:'pdf',mime:'application/pdf'},other:{title:'Other response',kind:'markdown',mime:'text/markdown'}}[key]
      if(failOnce&&!failedOnce&&!url.searchParams.has('content')){failedOnce=true;return route.fulfill({status:502,body:'Temporarily unavailable'})}
      if(url.searchParams.has('content')){
        if(contentHandler&&await contentHandler(route,key))return
        expect(url.searchParams.get('revision')).toBe('1')
        const body=key==='image'?'<svg xmlns="http://www.w3.org/2000/svg" width="200" height="100"><rect width="200" height="100" fill="teal"/></svg>':key==='html'?'<h1>Safe HTML report</h1><script>document.body.dataset.scriptRan="yes";parent.postMessage("unsafe-preview-script","*")</script>':key==='pdf'?previewPDF:'# Report\n\n| A | B |\n|---|---|\n| One | Two |'
        return route.fulfill({contentType:key==='image'?'image/svg+xml':item.mime,headers:{'Content-Security-Policy':"sandbox; default-src 'none'; img-src data:; style-src 'unsafe-inline'"},body})
      }
      await beforeMetadata?.(key)
      return route.fulfill({json:{...item,revision:1}})
    }
    if (url.pathname === '/api/sessions') json = { sessions: [{ name: 'chat-test', display_name: 'Chat test', project_alias: 'devx', branch: 'main', target_type: 'host', status: { priority: 5, color: 'green', badges: [] }, stale: {}, ports: {}, routes: {} }], stale_summary: { total: 1 } }
    if (url.pathname === '/api/asks/pending') json = { requests: [] }
    if (url.pathname === '/api/settings') json = { usage_enabled: false }
    if (url.pathname === '/api/windows') json = { windows: [{ index: 0, name: 'pi', active: active === 0 }, { index: 1, name: 'shell', active: active === 1 }] }
    if (url.pathname === '/api/switch-window') active = Number(url.searchParams.get('window'))
    if (url.pathname === '/api/pi-chat') json = available && url.searchParams.get('window') === '0' ? { available: true, binding, snapshot: conversation } : { available: false }
    if (url.pathname === '/api/pi-chat/capabilities' && catalog) json = { ...binding, ...(Array.isArray(catalog) ? { commands: catalog } : catalog) }
    if (url.pathname === '/api/pi-chat/commands' && route.request().method() === 'POST') { commandPosts.push(route.request().postDataJSON()); json = { state: 'accepted' } }
    if (url.pathname === '/api/pi-chat/events') return route.fulfill({ contentType: 'text/event-stream', body: 'event: snapshot\ndata: ' + JSON.stringify(conversation) + '\n\n' })
    if (url.pathname === '/api/events') return route.abort()
    if (url.pathname.includes('artifacts')) json = { artifacts: [] }
    if (url.pathname === '/api/terminal/activity-receipt') json = { receipt: 'fixture-receipt' }
    return route.fulfill({ json })
  })
  await page.route(/^http:\/\/[^/]+\/terminal\//, route => {
    terminalRequests.push(route.request().url())
    return route.fulfill({ contentType: 'text/html', body: '<html><body>Terminal fixture</body></html>' })
  })
  await page.goto('/')
  await page.getByRole('button', { name: /^Chat test/ }).click()
  terminalRequests.commandPosts = commandPosts
  terminalRequests.activateWindow = index => { active = index }
  return terminalRequests
}
 test('markup and report notes join one general reply with pinned Library revisions',async({page})=>{
  await page.setViewportSize({width:390,height:844})
  const base='https://agentlibrary.croutonhq.com/team/demo/a/art_'
  const conversation={...snapshot,capabilities:{images:true},messages:[{id:'a1',role:'assistant',text:`[Image](${base}image) [Report](${base}report)`}]}
  // Keep the stream live across the edit; a fulfilled SSE route closes immediately.
  await page.addInitScript(snap=>{
    window.EventSource=class {
      addEventListener(type,cb){
        if(type!=='snapshot')return
        const emit=value=>{if(!this.closed)cb({data:JSON.stringify(value)})}
        window.finishTurn=()=>emit({...snap,revision:2,messages:[{...snap.messages[0],id:'persisted'}]})
        setTimeout(()=>emit(snap),0)
      }
      close(){this.closed=true}
    }
  },conversation)
  const {commandPosts,activateWindow}=await setup(page,{conversation})
  const button=name=>page.getByRole('button',{name,exact:true})
  await button('Preview Screenshot').click()
  await button('Mark up & reply').click()
  await expect(button('Pen')).toHaveAttribute('aria-pressed','true')
  const stage=page.getByLabel('Draw on Screenshot')
  await expect(stage.locator('img')).toBeVisible()
  const box=await stage.boundingBox(),x=box.x+box.width/2,y=box.y+box.height/2
  for(const tool of ['Pen','Arrow','Ellipse']){
    await button(tool).click()
    await page.mouse.move(x-40,y-20);await page.mouse.down();await page.mouse.move(x+40,y+20,{steps:5});await page.mouse.up()
  }
  await button('Undo').click()
  await page.getByLabel('Artifact note',{exact:true}).fill('Look here')
  await page.evaluate(()=>window.finishTurn())
  await expect(page.locator('[data-message-id="persisted"]')).toHaveCount(1)
  activateWindow(1)
  const poll=page.waitForResponse(r=>new URL(r.url()).pathname==='/api/windows')
  await page.evaluate(()=>window.dispatchEvent(new Event('focus')))
  await poll
  await expect(page.getByLabel('Artifact note',{exact:true})).toHaveValue('Look here')
  activateWindow(0)
  await button('Add to draft').click()
  await button('View Report').click()
  await button('Reply about this').click()
  await page.getByLabel('Artifact note',{exact:true}).fill('Update table')
  await button('Add to draft').click()
  await button('close viewer').click()
  expect(commandPosts).toHaveLength(0)
  await page.getByRole('textbox',{name:'Note for Screenshot',exact:true}).fill('Align this')
  await page.getByRole('combobox',{name:'Message Pi',exact:true}).fill('General feedback')
  await button('Send').click()
  await expect.poll(()=>commandPosts.length).toBe(1)
  const [{text,images}]=commandPosts
  expect(text).toBe(`General feedback\n\nMarked image 1: ${base}image (revision 1)\nAlign this\n\nArtifact: ${base}report (revision 1)\nUpdate table`)
  expect(images).toHaveLength(1)
  expect(await page.evaluate(async image=>{
    const img=new Image();img.src=`data:${image.mimeType};base64,${image.data}`;await img.decode()
    const ctx=document.createElement('canvas').getContext('2d');ctx.drawImage(img,0,0)
    return Array.from(ctx.getImageData(100,50,1,1).data)
  },images[0])).toEqual([255,59,48,255])
 })
 test('late metadata extends only the matching open gallery without resetting review',async({page})=>{
  const base='https://agentlibrary.croutonhq.com/team/demo/a/art_'
  const gates={}
  for(const key of ['report','other']){
    let release
    const ready=new Promise(resolve=>{release=resolve})
    gates[key]={ready,release}
  }
  await setup(page,{beforeMetadata:key=>gates[key]?.ready,conversation:{...snapshot,capabilities:{images:true},messages:[
    {id:'a1',role:'assistant',text:`[Shot](${base}image) [Report](${base}report)`},
    {id:'a2',role:'assistant',text:`[Other](${base}other)`},
  ]}})
  const button=name=>page.getByRole('button',{name,exact:true})
  await button('Preview Screenshot').click()
  await button('Mark up & reply').click()
  const note=page.getByLabel('Artifact note',{exact:true})
  await note.fill('Keep this note')
  for(const [key,title] of [['report','Report'],['other','Other response']]){
    gates[key].release()
    await expect(button('Preview '+title)).toHaveCount(1)
  }
  await expect(note).toHaveValue('Keep this note')
  await note.fill('')
  await button('Cancel').click()
  await expect(page.getByTestId('artifact-viewer-title')).toHaveText('Screenshot')
  await expect(button('View Other response')).toHaveCount(0)
  await button('View Report').click()
  await expect(page.getByRole('heading',{name:'Report',exact:true})).toBeVisible()
  await captureEvidence(page,{path:'.artifacts/late-gallery.png'})
 })
 test('response file gallery renders markdown and scopes navigation',async({page})=>{
 await page.setViewportSize({width:390,height:844})
 const one='https://agentlibrary.croutonhq.com/team/demo/a/art_image',two='https://agentlibrary.croutonhq.com/team/demo/a/art_report'
 await setup(page,{conversation:{...snapshot,messages:[{id:'a1',role:'assistant',text:`Files: [Image](${one}) and [Report](${two})`},{id:'a2',role:'assistant',text:'[Other](https://agentlibrary.croutonhq.com/team/demo/a/art_other)'}]}})
 await page.getByRole('button',{name:'Preview Report',exact:true}).click()
 await expect(page.getByRole('dialog',{name:'artifact viewer'})).toBeVisible()
 await expect(page.getByRole('button',{name:'View Other response',exact:true})).toHaveCount(0)
 await expect(page.getByRole('heading',{name:'Report',exact:true})).toBeVisible()
 await expect(page.getByRole('table')).toContainText('One')
 await page.getByRole('button',{name:'previous gallery item',exact:true}).click()
 await expect(page.locator('[data-testid="artifact-viewer-title"]')).toHaveText('Screenshot')
 await page.getByRole('button',{name:'View Report',exact:true}).click()
 await expect(page.getByRole('table')).toBeVisible()
 await captureEvidence(page, {path:'.artifacts/library-overlay.png'})
 await page.keyboard.press('Escape');await expect(page.getByRole('dialog',{name:'artifact viewer'})).toHaveCount(0)
 await captureEvidence(page, {path:'.artifacts/library-response.png'})
 })

 test('HTML sandbox, rendered PDF canvas, browser Back and narrow layout',async({page})=>{
 await page.setViewportSize({width:320,height:740})
 await page.addInitScript(()=>{window.previewScriptRan=false;window.addEventListener('message',e=>{if(e.data==='unsafe-preview-script')window.previewScriptRan=true})})
 const base='https://agentlibrary.croutonhq.com/team/demo/a/art_'
 await setup(page,{conversation:{...snapshot,messages:[{id:'a1',role:'assistant',text:`[HTML](${base}html) [PDF](${base}pdf)`}]}})
 await page.getByRole('button',{name:'Preview HTML report',exact:true}).click()
 const dialog=page.getByRole('dialog',{name:'artifact viewer'})
 const frame=dialog.locator('iframe')
 await expect(frame).toHaveAttribute('sandbox','')
 await expect(frame.contentFrame().getByRole('heading',{name:'Safe HTML report'})).toBeVisible()
 expect(await page.evaluate(()=>window.previewScriptRan)).toBe(false)
 await page.getByRole('button',{name:'next gallery item',exact:true}).click()
 await expect(frame).toHaveCount(0)
 await expect(page.getByText('Safe HTML report',{exact:true})).toHaveCount(0)
 await expect(dialog.getByRole('img',{name:'PDF page 1',exact:true})).toBeVisible()
 await expect(dialog.getByText('Page 1 of 1',{exact:true})).toBeVisible()
 await expect.poll(()=>dialog.locator('canvas').evaluate(c=>{const d=c.getContext('2d').getImageData(0,0,c.width,c.height).data;let ink=0;for(let i=0;i<d.length;i+=4)if(d[i]<100&&d[i+3]>0)ink++;return ink})).toBeGreaterThan(100)
 await captureEvidence(page, {path:'.artifacts/library-pdf-320.png'})
 await expect(dialog.getByRole('button',{name:'Open',exact:true})).toBeVisible()
 expect(await page.evaluate(()=>document.documentElement.scrollWidth<=innerWidth)).toBe(true)
 await page.goBack()
 await expect(dialog).toHaveCount(0)
 await expect(page.getByRole('combobox',{name:'Message Pi',exact:true})).toBeVisible()
 })
 test('failed metadata can be retried without submitting a message',async({page})=>{
 const requests=await setup(page,{failOnce:true,conversation:{...snapshot,messages:[{id:'a1',role:'assistant',text:'[Report](https://agentlibrary.croutonhq.com/team/demo/a/art_report)'}]}})
 await expect(page.getByRole('button',{name:'Retry preview',exact:true})).toBeVisible()
 await captureEvidence(page, {path:'.artifacts/library-failure.png'})
 await page.getByRole('button',{name:'Retry preview',exact:true}).click()
 await page.getByRole('button',{name:'Preview Report',exact:true}).click()
 await expect(page.getByRole('table')).toBeVisible()
 expect(requests.commandPosts).toHaveLength(0)
 })

 test('a rejected 1001-page PDF cannot be navigated back into rendering',async({page})=>{
 const large=readFileSync(new URL('./fixtures/library-overlimit.pdf',import.meta.url))
 await setup(page,{conversation:{...snapshot,messages:[{id:'a1',role:'assistant',text:'[PDF](https://agentlibrary.croutonhq.com/team/demo/a/art_pdf)'}]},contentHandler:async(route,key)=>{if(key!=='pdf')return false;await route.fulfill({contentType:'application/pdf',body:large});return true}})
 await page.getByRole('button',{name:'Preview PDF report',exact:true}).click()
 await expect(page.getByRole('alert')).toBeVisible()
 await expect(page.getByRole('button',{name:'Next PDF page',exact:true})).toBeDisabled()
 await expect(page.getByRole('button',{name:'Previous PDF page',exact:true})).toBeDisabled()
 await expect(page.getByRole('img',{name:'PDF page 1',exact:true})).toBeHidden()
 })
 test('a stale text failure cannot replace a successful revisit',async({page})=>{
 let first=null,calls=0
 await setup(page,{conversation:{...snapshot,messages:[{id:'a1',role:'assistant',text:'[Report](https://agentlibrary.croutonhq.com/team/demo/a/art_report) [Other](https://agentlibrary.croutonhq.com/team/demo/a/art_other)'}]},contentHandler:async(route,key)=>{if(key!=='report')return false;calls++;if(calls===1){first=route;return true};await route.fulfill({contentType:'text/markdown',body:'# Current content'});return true}})
 await page.getByRole('button',{name:'Preview Report',exact:true}).click()
 await expect.poll(()=>!!first).toBe(true)
 await page.getByRole('button',{name:'View Other response',exact:true}).click()
 await page.getByRole('button',{name:'View Report',exact:true}).click()
 await expect(page.getByRole('heading',{name:'Current content',exact:true})).toBeVisible()
 await first.fulfill({status:502,body:'Old failure'})
 await expect(page.getByRole('heading',{name:'Current content',exact:true})).toBeVisible()
 await expect(page.getByText('Preview couldn’t be loaded.',{exact:true})).toHaveCount(0)
 })
 test('large Markdown stays responsive with a bounded plain-text excerpt',async({page})=>{
 await page.setViewportSize({width:390,height:844})
 const source='+--+\n'.repeat(100000)
 await setup(page,{conversation:{...snapshot,messages:[{id:'a1',role:'assistant',text:'[Report](https://agentlibrary.croutonhq.com/team/demo/a/art_report)'}]},contentHandler:async(route,key)=>{if(key!=='report')return false;await route.fulfill({contentType:'text/markdown',body:source});return true}})
 await page.getByRole('button',{name:'Preview Report',exact:true}).click()
 const dialog=page.getByRole('dialog',{name:'artifact viewer'})
 await expect(dialog.getByText('Large document: showing a plain-text excerpt. Open or download the file to read it all.',{exact:true})).toBeVisible()
 const preview=dialog.getByLabel('Plain text document preview')
 expect((await preview.textContent()).length).toBeLessThanOrEqual(128*1024)
 expect((await preview.textContent()).split('\n').length).toBeLessThanOrEqual(2000)
 await captureEvidence(page, {path:'.artifacts/library-markdown-budget-390.png'})
 await page.keyboard.press('Escape');await expect(dialog).toBeHidden()
 })

test('table keys scroll the table without switching gallery files',async({page})=>{
 await page.setViewportSize({width:390,height:844})
 const row='| '+Array.from({length:12},(_,i)=>'Column '+i).join(' | ')+' |', markdown=row+'\n|'+Array(12).fill('---').join('|')+'|\n'+row
 await setup(page,{conversation:{...snapshot,messages:[{id:'a1',role:'assistant',text:'[Report](https://agentlibrary.croutonhq.com/team/demo/a/art_report) [Other](https://agentlibrary.croutonhq.com/team/demo/a/art_other)'}]},contentHandler:async(route,key)=>{if(key!=='report')return false;await route.fulfill({contentType:'text/markdown',body:markdown});return true}})
 await page.getByRole('button',{name:'Preview Report',exact:true}).click()
 const dialog=page.getByRole('dialog',{name:'artifact viewer'}),bar=dialog.getByRole('slider',{name:'Scroll table horizontally'}),table=dialog.getByRole('region',{name:'Table',exact:true})
 await expect(bar).toBeVisible();await bar.focus();await bar.press('ArrowRight')
 await expect(page.getByTestId('artifact-viewer-title')).toHaveText('Report')
 await expect.poll(()=>table.evaluate(el=>el.scrollLeft)).toBeGreaterThan(0)
 await bar.press('Home');await expect.poll(()=>table.evaluate(el=>el.scrollLeft)).toBe(0)
 await table.focus();await table.press('ArrowRight');await expect.poll(()=>table.evaluate(el=>el.scrollLeft)).toBeGreaterThan(0)
 await expect(page.getByTestId('artifact-viewer-title')).toHaveText('Report')
 await table.press('End');await expect.poll(()=>table.evaluate(el=>Math.abs(el.scrollLeft-(el.scrollWidth-el.clientWidth)))).toBeLessThanOrEqual(1)
 await table.press('Home');await expect.poll(()=>table.evaluate(el=>el.scrollLeft)).toBe(0)
 for(const control of [bar,table]) for(const modifier of ['altKey','ctrlKey','metaKey']) {
  await control.dispatchEvent('keydown',{key:'ArrowRight',bubbles:true,cancelable:true,[modifier]:true})
  await expect(page.getByTestId('artifact-viewer-title')).toHaveText('Report')
 }
 await dialog.focus();await dialog.press('ArrowRight');await expect(page.getByTestId('artifact-viewer-title')).toHaveText('Other response')
})


test('fitting table keys reach the gallery and modified arrows do not navigate',async({page})=>{
 const markdown='| A | B |\n|---|---|\n| One | Two |'
 await setup(page,{conversation:{...snapshot,messages:[{id:'a1',role:'assistant',text:'[Report](https://agentlibrary.croutonhq.com/team/demo/a/art_report) [Other](https://agentlibrary.croutonhq.com/team/demo/a/art_other)'}]},contentHandler:async(route,key)=>{if(key!=='report')return false;await route.fulfill({contentType:'text/markdown',body:markdown});return true}})
 await page.getByRole('button',{name:'Preview Report',exact:true}).click()
 const dialog=page.getByRole('dialog',{name:'artifact viewer'}),table=dialog.getByRole('region',{name:'Table',exact:true})
 await expect(table).toBeVisible()
 await expect(dialog.getByRole('slider',{name:'Scroll table horizontally'})).toHaveCount(0)
 await table.focus();await table.press('ArrowRight')
 await expect(page.getByTestId('artifact-viewer-title')).toHaveText('Other response')
 await dialog.focus();await dialog.press('ArrowLeft');await expect(page.getByTestId('artifact-viewer-title')).toHaveText('Report')
 for(const modifier of ['altKey','ctrlKey','metaKey']) {
  await table.dispatchEvent('keydown',{key:'ArrowRight',bubbles:true,cancelable:true,[modifier]:true})
  await expect(page.getByTestId('artifact-viewer-title')).toHaveText('Report')
 }
 await table.locator('table').evaluate(el=>el.style.minWidth='2400px')
 await expect(table).toHaveAttribute('tabindex','0');await table.focus()
 await table.locator('table').evaluate(el=>el.style.minWidth='')
 await expect(table).toHaveAttribute('tabindex','-1');await expect(table).toBeFocused()
 await page.keyboard.press('Escape');await expect(dialog).toBeHidden()
})
