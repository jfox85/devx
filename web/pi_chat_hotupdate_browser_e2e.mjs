import { expectComposerValue } from './app/tests/composer-value.js';
// Actual browser -> Go -> installed stable loader -> interactive Pi.
// All publication and native-editor controls are confined to the private fixture.
import { chromium, expect } from './app/node_modules/@playwright/test/index.mjs';
import { mkdirSync, readFileSync, writeFileSync, renameSync, readdirSync, appendFileSync } from 'node:fs';
import { join } from 'node:path';
import { createHash } from 'node:crypto';
const [baseURL, outputDir] = process.argv.slice(2);
const fixture=process.env.DEVX_PI_CHAT_TEST_UPDATE_ROOT;
if(!fixture?.startsWith('/tmp/dxpc-e2e-'))throw new Error('Hot-update test requires an isolated Pi fixture');
const trusted=join(fixture,'home','.config','devx','pi-chat');
const manifestPath=join(trusted,'current.json');
const initialManifest=JSON.parse(readFileSync(manifestPath,'utf8'));
const originalSource=readFileSync(join(trusted,'versions',initialManifest.file),'utf8');
mkdirSync(outputDir,{recursive:true});
writeFileSync(join(outputDir,'progress.log'),'');
const progress=text=>{console.log(text);appendFileSync(join(outputDir,'progress.log'),text+'\n')};
const publish=(source,{invalidHash=false}={})=>{
 const version=invalidHash?'0'.repeat(64):createHash('sha256').update(source).digest('hex');
 const file=version+'.mjs';
 writeFileSync(join(trusted,'versions',file),source,{mode:0o600});
 const next={protocol:1,version,file};
 writeFileSync(manifestPath+'.next',JSON.stringify(next),{mode:0o600});
 renameSync(manifestPath+'.next',manifestPath);
 return version;
};
const registry=()=>{
 const dir=join(fixture,'worktree','.devx','pi-chat');
 return readdirSync(dir).filter(name=>/^\d+\.json$/.test(name)).map(name=>JSON.parse(readFileSync(join(dir,name),'utf8'))).find(record=>record.pid&&record.session_id);
};
let sequence=0;
const nextVersion=()=>publish(originalSource+`\n// actual hot-update fixture ${++sequence}\n`);
const browser=await chromium.launch();
let page;
try{
 const context=await browser.newContext({viewport:{width:390,height:844},isMobile:true,hasTouch:true,serviceWorkers:'block',extraHTTPHeaders:{Authorization:'Bearer e2e-private-token'}});
 await context.addInitScript(()=>localStorage.setItem('devx_authed','1'));
 page=await context.newPage();page.setDefaultTimeout(12000);
 const posts=[];const errors=[];const catalogInstances=new Set();
 page.on('request',request=>{if(request.url().includes('/api/pi-chat/capabilities?'))catalogInstances.add(new URL(request.url()).searchParams.get('instance'));if(request.method()==='POST'&&request.url().includes('/api/pi-chat/commands'))posts.push(request.postDataJSON())});
 page.on('pageerror',error=>errors.push(error.message));
 const snapshot=async()=>{
  const response=await context.request.get(baseURL+'/api/pi-chat?name=pi-chat-e2e&window=0');
  expect(response.status()).toBe(200);const data=await response.json();return data.snapshot;
 };
 const current=async()=>{await expect.poll(async()=> (await snapshot())?.bridge_update?.state,{timeout:20000}).toBe('current');return snapshot()};
 const waiting=async(instance,version)=>{
  await expect.poll(async()=> (await snapshot())?.bridge_update?.state,{timeout:15000}).toBe('waiting');
  const state=await snapshot();expect(state.instance).toBe(instance);expect(state.bridge_update.available_version).toBe(version);return state;
 };
 const swapped=async(previous,version)=>{
  await expect.poll(async()=>{const state=await snapshot();return state?.instance!==previous.instance&&state?.bridge_update?.current_version===version&&state?.bridge_update?.state==='current'},{timeout:25000}).toBe(true);
  const after=await snapshot();expect(after.session_id).toBe(previous.session_id);expect(registry().pid).toBe(initialPid);progress('HOTUPDATE: verified swap identity '+JSON.stringify({pid:initialPid,pi_session_id:after.session_id,old_instance:previous.instance,new_instance:after.instance,version}));await expect.poll(()=>catalogInstances.has(after.instance),{timeout:15000}).toBe(true);return after;
 };
 const editor=async state=>{const response=await context.request.post(baseURL+'/api/e2e/editor',{data:{state}});expect(response.status()).toBe(200)};
 await page.goto(baseURL);await page.getByRole('button',{name:/^Pi chat live e2e/}).click();
 const composer=page.getByRole('combobox',{name:'Message Pi',exact:true});await expect(composer).toBeVisible();
 const initial=await current(),initialPid=registry().pid;
 expect(initial.capabilities.runtime_updates).toBe(true);expect(initialPid).toBeGreaterThan(0);
 const userCount=state=>state.messages.filter(message=>message.role==='user').length;
 const submit=async text=>{await composer.fill(text);await page.getByRole('button',{name:'Send',exact:true}).click()};
 progress('HOTUPDATE: installed stable loader active in real Pi '+JSON.stringify({pid:initialPid,pi_session_id:initial.session_id,instance:initial.instance,version:initial.bridge_update.current_version}));
 // Native editor text fences replacement. An unsent web draft survives the
 // eventual DevX instance rotation, while Pi's process and history stay put.
 await editor('draft');
 const webDraft='Unsent browser draft survives automatic bridge replacement';
 await composer.fill(webDraft);
 await expect.poll(()=>page.evaluate(key=>localStorage.getItem(key),'devx_pichat_draft_v1:'+encodeURIComponent(initial.session_id))).toBe(webDraft);
 const beforeEditor=await snapshot(),postsBeforeEditor=posts.length;
 const editorVersion=nextVersion();await waiting(beforeEditor.instance,editorVersion);
 await expect(page.getByText(/Chat update ready\./)).toBeVisible();
 await page.screenshot({path:join(outputDir,'deferred-editor-mobile.png')});
 expect(userCount(await snapshot())).toBe(userCount(beforeEditor));expect(posts.length).toBe(postsBeforeEditor);
 await editor('clear');
 const afterEditor=await swapped(beforeEditor,editorVersion);
 expect(afterEditor.messages).toEqual(beforeEditor.messages);
 await expectComposerValue(composer,webDraft);
 await expect.poll(()=>page.evaluate(()=>document.querySelector('[aria-label="Message Pi"]')?.value)).toBe(webDraft);
 expect(posts.length).toBe(postsBeforeEditor);
 progress('HOTUPDATE: native-editor deferral, same PID/Pi ID/history, retained web draft and zero command POST passed');
 // Busy turns defer updates without adding another Pi input when they settle.
 await submit('SLOW hot-update busy fixture');
 await expect.poll(async()=> (await snapshot()).state).toBe('running');
 const busy=await snapshot(),busyPosts=posts.length,busyVersion=nextVersion();
 await waiting(busy.instance,busyVersion);
 const afterBusy=await swapped(busy,busyVersion);
 expect(userCount(afterBusy)).toBe(userCount(busy));expect(posts.length).toBe(busyPosts);
 progress('HOTUPDATE: running turn deferred update; automatic idle swap added no model input');
 // Pi-owned question remains live under the old adapter until answered.
 await submit('/e2e-confirm');
 const question=page.getByRole('region',{name:'Pi question',exact:true});await expect(question).toBeVisible();
 const dialog=await snapshot(),dialogVersion=nextVersion();await waiting(dialog.instance,dialogVersion);
 await question.getByRole('button',{name:'Confirm',exact:true}).click();
 const afterDialog=await swapped(dialog,dialogVersion);expect(userCount(afterDialog)).toBe(userCount(dialog));
 progress('HOTUPDATE: live Pi question prevented replacement until its real answer');
 // A paused editable follow-up blocks replacement even though Pi is idle.
 await submit('VERYSLOW hot-update owned queue fixture');
 await expect(page.getByRole('button',{name:'Stop',exact:true})).toBeEnabled();
 const heldText='held queue must never execute during adapter update';
 await composer.fill(heldText);await page.getByLabel('Message delivery',{exact:true}).selectOption('followUp');await page.getByRole('button',{name:'Queue',exact:true}).click();
 await expect.poll(async()=> (await snapshot()).queued_followups?.length).toBe(1);
 await page.getByRole('button',{name:'Stop',exact:true}).click();
 await expect.poll(async()=>{const state=await snapshot();return state.state==='idle'&&state.queue_paused}).toBe(true);
 const queued=await snapshot(),queueVersion=nextVersion();await waiting(queued.instance,queueVersion);
 const queue=page.getByRole('region',{name:'Queued messages',exact:true});await queue.locator('summary').click();
 await expect(queue.getByText('Queue paused',{exact:true})).toBeVisible();
 await page.screenshot({path:join(outputDir,'deferred-queue-mobile.png')});
 await queue.getByRole('button',{name:'Remove queued message 1',exact:true}).click();
 const afterQueue=await swapped(queued,queueVersion);
 expect(afterQueue.messages.some(message=>message.role==='user'&&message.text===heldText)).toBe(false);
 expect(userCount(afterQueue)).toBe(userCount(queued));
 progress('HOTUPDATE: idle paused queue prevented replacement; removal allowed swap without dispatch');
 // A malformed trusted publication must leave the current running adapter
 // usable. It is never treated as authority to restart Pi or replay input.
 const beforeBad=await snapshot(),beforeBadPosts=posts.length;
 publish(originalSource,{invalidHash:true});
 await expect.poll(async()=> (await snapshot()).bridge_update?.state,{timeout:15000}).toBe('error');
 expect((await snapshot()).instance).toBe(beforeBad.instance);expect(registry().pid).toBe(initialPid);
 expect(userCount(await snapshot())).toBe(userCount(beforeBad));expect(posts.length).toBe(beforeBadPosts);
 await expect(page.getByText(/Chat connection update needs attention\./)).toBeVisible();
 await page.screenshot({path:join(outputDir,'update-error-mobile.png')});
 const recoveryVersion=nextVersion();await swapped(beforeBad,recoveryVersion);
 const beforeFactory=await snapshot();
 publish('export default function(){throw new Error("isolated fixture factory failure")}\n');
 await expect.poll(async()=> (await snapshot()).bridge_update?.state,{timeout:15000}).toBe('error');
 expect((await snapshot()).instance).toBe(beforeFactory.instance);expect(registry().pid).toBe(initialPid);
 expect(userCount(await snapshot())).toBe(userCount(beforeFactory));expect(posts.length).toBe(beforeBadPosts);
 const factoryRecovery=nextVersion();await swapped(beforeFactory,factoryRecovery);
 progress('HOTUPDATE: failing runtime factory retained active bridge and recovered on a distinct valid version');
 await composer.fill('Draft after a rejected hot update');await expect(page.getByRole('button',{name:'Send',exact:true})).toBeEnabled();
 expect(errors).toEqual([]);expect(await page.evaluate(()=>document.documentElement.scrollWidth>innerWidth)).toBe(false);
 await page.screenshot({path:join(outputDir,'updated-mobile.png')});
 progress('HOTUPDATE: invalid hash retained usable old adapter; distinct valid version recovered automatically');
 await context.close();
}catch(error){if(page){await page.screenshot({path:join(outputDir,'failure.png')}).catch(()=>{});console.error((await page.locator('body').innerText()).slice(-7000))}throw error}
finally{await browser.close()}
