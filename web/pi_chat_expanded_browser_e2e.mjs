// Independent real browser -> Go -> interactive Pi expanded-feature coverage.
import { chromium, expect } from './app/node_modules/@playwright/test/index.mjs';
import { mkdirSync, writeFileSync, appendFileSync, readFileSync, realpathSync } from 'node:fs';
import { join, dirname } from 'node:path';
import { randomUUID } from 'node:crypto';

const [baseURL, outputDir] = process.argv.slice(2);
mkdirSync(outputDir, { recursive: true });
const queueOutputDir=join(outputDir,'..','..','queue');
mkdirSync(queueOutputDir,{recursive:true});
writeFileSync(join(outputDir,'progress.log'),'');
const progress=message=>{appendFileSync(join(outputDir,'progress.log'),message+'\n');console.log(message)};
const browser = await chromium.launch();
let page;
try {
 const context = await browser.newContext({ viewport: { width: 390, height: 844 }, isMobile: true, hasTouch: true, serviceWorkers: 'block', extraHTTPHeaders: { Authorization: 'Bearer e2e-private-token' } });
 await context.addInitScript(() => localStorage.setItem('devx_authed', '1'));
 page = await context.newPage();
 page.setDefaultTimeout(10000);
 const errors=[];
 page.on('pageerror',error=>errors.push(error.message));
 page.on('console',message=>{if(message.type()==='error')console.log('BROWSER ERROR:',message.text())});
 const commandPosts=[],terminalWrites=[];
 page.on('request',request=>{
  if(request.method()==='POST'&&request.url().includes('/api/pi-chat/commands'))commandPosts.push(request.postDataJSON());
  if(request.method()==='POST'&&/\/api\/(send-keys|upload-image)/.test(request.url()))terminalWrites.push(request.url());
 });
 const snapshot = async () => {
  const response = await context.request.get(baseURL+'/api/pi-chat?name=pi-chat-e2e&window=0');
  expect(response.status()).toBe(200);
  return (await response.json()).snapshot;
 };
 const idle = () => expect.poll(async()=> (await snapshot())?.state,{timeout:20000}).toBe('idle');
 await page.goto(baseURL);
 await page.getByRole('button',{name:/^Pi chat live e2e/}).click();
 const composer=page.getByRole('combobox',{name:'Message Pi',exact:true});
 await expect(composer).toBeVisible({timeout:15000});
 progress('EXPANDED: connected to live Pi');
 await idle();
 const submit = async text => {
  await composer.fill(text);
  await page.getByRole('button',{name:'Send',exact:true}).click();
 };
 // Real command discovery and native execution must not create model prompts.
 await composer.fill('/e2e-c');
 await expect(page.getByRole('option')).toHaveCount(1);
 await expect(page.getByRole('option')).toContainText('/e2e-confirm');
 const beforeCompletionPosts=commandPosts.length;
 await composer.press('Tab');
 await expect(composer).toHaveValue('/e2e-confirm ');
 await expect(composer).toBeFocused();
 await expect(page.getByLabel('Command documentation',{exact:true})).toContainText('Ask an inline confirmation');
 expect(commandPosts.length).toBe(beforeCompletionPosts);
 await composer.fill('/e2e');
 await expect(page.getByLabel('Pi commands')).toContainText('/e2e-confirm');
 await composer.press('ArrowDown');
 await composer.press('Enter');
 await expect(composer).toHaveValue('/e2e-select ');
 expect(commandPosts.length).toBe(beforeCompletionPosts);
 await composer.fill('/e2e');
 await page.screenshot({path:join(outputDir,'commands-mobile.png')});
 progress('EXPANDED: real Pi catalog filtering, Tab/arrow/Enter completion and docs passed without submitting');
 const beforeHelp=(await snapshot()).messages.length;
 await submit('/help');
 await expect(page.getByRole('button',{name:'Dismiss result',exact:true})).toBeVisible();
 expect((await snapshot()).messages.length).toBe(beforeHelp);
 await page.getByRole('button',{name:'Dismiss result',exact:true}).click();
 await submit('/name Pixel preview');
 await submit('/session');
 await expect(page.locator('pre').filter({hasText:'Name: Pixel preview'})).toBeVisible();
 expect((await snapshot()).messages.length).toBe(beforeHelp);
 await page.getByRole('button',{name:'Dismiss result',exact:true}).click();
 const beforeUnsupported=commandPosts.length;
 await submit('/settings');
 await expect(page.getByRole('button',{name:'Open in Terminal',exact:true})).toBeVisible();
 expect(commandPosts.length).toBe(beforeUnsupported);
 await page.getByRole('button',{name:'Cancel',exact:true}).click();
 await composer.fill('');
 // Confirmation/select/input are answered in Chat while the original TUI
 // dialog remains the same Pi-owned question.
 for (const [command,kind,result] of [
  ['/e2e-confirm','confirm','CONFIRM_RESULT:true'],
  ['/e2e-select','select','SELECT_RESULT:Comfortable'],
  ['/e2e-input','input','INPUT_RESULT:Pixel preview'],
 ]) {
  await submit(command);
  const question=page.getByRole('region',{name:'Pi question'});
  await expect(question).toBeVisible();
  const waiting=(await snapshot()).waiting;
  expect(waiting.kind).toBe(kind);expect(waiting.id).toBeTruthy();
  if(kind==='confirm')await page.screenshot({path:join(outputDir,'question-mobile.png')});
  if(kind==='confirm')await question.getByRole('button',{name:'Confirm',exact:true}).click();
  if(kind==='select'){await question.getByRole('radio',{name:'Comfortable',exact:true}).check();await question.getByRole('button',{name:'Choose',exact:true}).click();}
  if(kind==='input'){await question.getByRole('textbox').fill('Pixel preview');await question.getByRole('button',{name:'Submit answer',exact:true}).click();}
  await expect(page.getByText(result,{exact:true})).toBeVisible();
  await expect(question).toHaveCount(0);
  if(kind==='confirm'){
   const current=await snapshot();
   const stale=await context.request.post(baseURL+'/api/pi-chat/commands?name=pi-chat-e2e&window=0',{headers:{Origin:baseURL},data:{instance:current.instance,session_id:current.session_id,request_id:randomUUID(),action:'answer',prompt_id:waiting.id,value:false}});
   expect(stale.status()).toBe(200);expect((await stale.json()).state).toBe('rejected');
   expect(current.messages.filter(message=>message.text==='CONFIRM_RESULT:true')).toHaveLength(1);
  }
  await idle();
 }
 progress('EXPANDED: native commands and all inline question kinds passed');
 // Apply model + thinking together; this catches admitted-vs-completed
 // receipts incorrectly chaining a second operation while the first is busy.
 const beforeSettingsPosts=commandPosts.length;
 await page.getByRole('button',{name:'Session settings',exact:true}).click();
 const versionResponse=await context.request.get(baseURL+'/api/pi-chat/capabilities?name=pi-chat-e2e&window=0&instance='+encodeURIComponent((await snapshot()).instance));
 expect(versionResponse.status()).toBe(200);
 const catalogVersion=(await versionResponse.json()).agent_version;
 expect(catalogVersion).toMatch(/^\d+\.\d+\.\d+/);
 const installedVersion=process.env.DEVX_PI_BIN ? JSON.parse(readFileSync(join(dirname(realpathSync(process.env.DEVX_PI_BIN)),'..','..','package.json'),'utf8')).version : catalogVersion;
 expect(catalogVersion).toBe(installedVersion);
 await expect(page.getByLabel('Pi version',{exact:true})).toHaveText('Pi '+installedVersion);
 writeFileSync(join(outputDir,'agent-version.json'),JSON.stringify({catalog_agent_version:catalogVersion,installed_pi_version:installedVersion},null,2));
 await page.getByRole('radio',{name:/faux-2/}).check();
 await page.getByLabel('Thinking level',{exact:true}).selectOption('high');
 await expect(page.getByRole('radio',{name:/faux-2/})).toBeChecked();
 expect(commandPosts.length).toBe(beforeSettingsPosts);
 const [effortBox,applyBox]=await Promise.all([page.getByLabel('Thinking level',{exact:true}).boundingBox(),page.getByRole('button',{name:'Apply settings',exact:true}).boundingBox()]);
 expect(Math.abs(effortBox.y+effortBox.height/2-applyBox.y-applyBox.height/2)).toBeLessThanOrEqual(2);
 await page.screenshot({path:join(outputDir,'settings-mobile.png')});
 await page.getByRole('button',{name:'Apply settings',exact:true}).click();
 await expect.poll(async()=>{const s=await snapshot();return `${s.model}:${s.thinking_level}`},{timeout:20000}).toBe('devx-faux/faux-2:high');
 await expect(page.getByRole('dialog')).toHaveCount(0);
 progress('EXPANDED: sequential model and thinking controls passed');
 // A real file input and FileReader path, not a synthetic command payload.
 // Valid 16x16 RGB PNG, including checked chunk CRCs (not a corrupt tiny fixture).
 const png=Buffer.from('iVBORw0KGgoAAAANSUhEUgAAABAAAAAQCAIAAACQkWg2AAAAFklEQVR4nGNQmVZBEmIY1TCqYfhqAABafDIQkT+pqAAAAABJRU5ErkJggg==','base64');
 await composer.focus();
 const pasteDiagnostic=await composer.evaluate((element,data)=>{
  const transfer=new DataTransfer();
  const bytes=Uint8Array.from(atob(data),character=>character.charCodeAt(0));
  transfer.items.add(new File([bytes],'pasted.png',{type:'image/png'}));
  const event=new ClipboardEvent('paste',{bubbles:true,cancelable:true,clipboardData:transfer});
  element.dispatchEvent(event);
  return {files:event.clipboardData.files.length,handled:event.defaultPrevented};
 },png.toString('base64'));
 progress('EXPANDED: PNG paste event '+JSON.stringify(pasteDiagnostic));
 await expect(page.getByLabel('Remove pasted.png',{exact:true})).toHaveCount(1);
 expect(terminalWrites).toHaveLength(0);
 await page.getByLabel('Remove pasted.png',{exact:true}).click();
 await page.getByLabel('Choose images',{exact:true}).setInputFiles({name:'pixel.png',mimeType:'image/png',buffer:png});
 await page.getByLabel('Choose text files',{exact:true}).setInputFiles({name:'notes.md',mimeType:'text/markdown',buffer:Buffer.from('fixture notes content\nA second line.\n')});
 await expect(page.getByLabel('Attachments')).toContainText('pixel.png');
 await expect(page.getByLabel('Attachments')).toContainText('notes.md');
 await page.screenshot({path:join(outputDir,'attachments-mobile.png')});
 await submit('ATTACHMENT_E2E please inspect the attached context');
 await expect(page.getByText('ATTACHMENT_INPUT:1:true',{exact:true})).toBeVisible();
 await idle();
 const attachmentPost=commandPosts.find(command=>command.text?.startsWith('ATTACHMENT_E2E'));
 expect(attachmentPost.images).toHaveLength(1);expect(attachmentPost.attachments).toHaveLength(1);
 expect(attachmentPost.attachments[0].text).toBe('fixture notes content\nA second line.\n');
 expect((await snapshot()).messages.some(message=>message.role==='user'&&message.text.includes('[Image]'))).toBe(true);
 await expect(page.getByLabel('Attachments')).toHaveCount(0);
 // Hide a real accepted attachment send's HTTP reply and receipt lookups.
 // Reload must retain the one durable file copy + receipt identity, and
 // reconciliation must clear uncertainty without ever POSTing it again.
 const uncertainText='ATTACHMENT_E2E receipt interrupted by reload';
 const hideReceipt=async route=>{
  if(route.request().method()==='GET')return route.abort('failed');
  const command=route.request().postDataJSON();
  if(command.action==='send'&&command.text===uncertainText){await route.fetch();return route.abort('failed');}
  return route.continue();
 };
 await page.route('**/api/pi-chat/commands?**',hideReceipt);
 await page.getByLabel('Choose images',{exact:true}).setInputFiles({name:'durable.png',mimeType:'image/png',buffer:png});
 await submit(uncertainText);
 await expect(page.getByRole('button',{name:'Checked Terminal — edit',exact:true})).toBeVisible();
 await composer.fill('new draft survives the interrupted upload');
 await page.reload();
 await page.getByRole('button',{name:/^Pi chat live e2e/}).click();
 await expect(composer).toHaveValue('new draft survives the interrupted upload');
 await expect(page.getByLabel('Remove durable.png',{exact:true})).toHaveCount(1);
 expect((await snapshot()).messages.filter(message=>message.role==='user'&&message.text.startsWith(uncertainText))).toHaveLength(1);
 await page.unroute('**/api/pi-chat/commands?**',hideReceipt);
 await page.getByRole('button',{name:'Check again',exact:true}).click();
 await expect(page.getByLabel('Remove durable.png',{exact:true})).toHaveCount(0);
 await expect(composer).toHaveValue('new draft survives the interrupted upload');
 expect(commandPosts.filter(command=>command.text===uncertainText)).toHaveLength(1);
 progress('EXPANDED: ambiguous attachment reload retained receipt/files/draft and reconciled without duplicate POST');
 // DevX owns these follow-ups until Pi is idle, so edits/removals must
 // never deliver obsolete text into Pi's native queue.
 await submit('VERYSLOW editable queue ownership scenario');
 await expect(page.getByRole('button',{name:'Stop',exact:true})).toBeEnabled();
 const originalFirst='queued ORIGINAL first must never execute';
 const editedFirst='queued EDITED first executes once';
 const removedSecond='queued REMOVED second must never execute';
 const third='queued THIRD executes second';
 for(const text of [originalFirst,removedSecond,third]){
  await composer.fill(text);
  await page.getByLabel('Message delivery',{exact:true}).selectOption('followUp');
  await page.getByRole('button',{name:'Queue',exact:true}).click();
  await expect(composer).toHaveValue('');
 }
 await expect.poll(async()=> (await snapshot()).queued_followups?.length).toBe(3);
 const staged=await snapshot();
 expect(staged.capabilities.queue_edit).toBe(true);
 expect(staged.queued_followups.map(item=>item.text)).toEqual([originalFirst,removedSecond,third]);
 expect(staged.queued_followups.every(item=>item.status==='queued')).toBe(true);
 expect(staged.messages.filter(message=>message.role==='user'&&[originalFirst,removedSecond,third].includes(message.text))).toHaveLength(0);
 const first=staged.queued_followups[0],second=staged.queued_followups[1];
 const queued=page.getByRole('region',{name:'Queued messages',exact:true});
 await expect(queued).toBeVisible();
 const summary=queued.locator('summary');
 if(await summary.count())await summary.click();
 await page.getByRole('button',{name:'Edit queued message 1',exact:true}).click();
 await page.getByRole('textbox',{name:'Edit queued message',exact:true}).fill(editedFirst);
 await page.screenshot({path:join(queueOutputDir,'queue-edit-mobile.png')});
 await queued.evaluate(element=>{element.scrollTop=0});
 await page.screenshot({path:join(queueOutputDir,'queued-mobile.png')});
 await page.getByRole('button',{name:'Save queued message',exact:true}).click();
 await expect.poll(async()=> (await snapshot()).queued_followups?.[0]?.text).toBe(editedFirst);
 const edited=await snapshot();
 expect(edited.queued_followups[0].version).toBe(first.version+1);
 // A second browser holding the original version loses the edit race.
 const stale=await context.request.post(baseURL+'/api/pi-chat/commands?name=pi-chat-e2e&window=0',{headers:{Origin:baseURL},data:{instance:edited.instance,session_id:edited.session_id,request_id:randomUUID(),action:'queue_update',queue_id:first.id,expected_version:first.version,text:'STALE EDIT must never execute'}});
 expect(stale.status()).toBe(200);expect((await stale.json()).state).toBe('rejected');
 expect((await snapshot()).queued_followups[0].text).toBe(editedFirst);
 await page.getByRole('button',{name:'Remove queued message 2',exact:true}).click();
 await expect.poll(async()=> (await snapshot()).queued_followups?.length).toBe(2);
 const afterRemove=await snapshot();
 const staleRemoval=await context.request.post(baseURL+'/api/pi-chat/commands?name=pi-chat-e2e&window=0',{headers:{Origin:baseURL},data:{instance:afterRemove.instance,session_id:afterRemove.session_id,request_id:randomUUID(),action:'queue_remove',queue_id:second.id,expected_version:second.version}});
 expect(staleRemoval.status()).toBe(200);expect((await staleRemoval.json()).state).toBe('rejected');
 await page.reload();
 await page.getByRole('button',{name:/^Pi chat live e2e/}).click();
 await expect(composer).toBeVisible();
 await expect.poll(async()=> (await snapshot()).queued_followups?.map(item=>item.text)).toEqual([editedFirst,third]);
 const restoredQueue=page.getByRole('region',{name:'Queued messages',exact:true});
 await expect(restoredQueue).toBeVisible();
 await restoredQueue.locator('summary').click();
 await expect(restoredQueue).toContainText(editedFirst);
 await expect(restoredQueue).toContainText(third);
 await page.screenshot({path:join(outputDir,'editable-queue-mobile.png')});
 // Stop pauses owned follow-ups instead of unexpectedly starting new work.
 await page.getByRole('button',{name:'Stop',exact:true}).click();
 await expect.poll(async()=> (await snapshot()).queue_paused).toBe(true);
 await idle();
 expect((await snapshot()).messages.filter(message=>message.role==='user'&&[editedFirst,third].includes(message.text))).toHaveLength(0);
 await expect(page.getByText('Queue paused',{exact:true})).toBeVisible();
 await expect(page.getByRole('button',{name:'Resume queue',exact:true})).toBeVisible();
 await page.screenshot({path:join(queueOutputDir,'queue-paused-mobile.png')});
 await page.getByRole('button',{name:'Resume queue',exact:true}).click();
 await expect.poll(async()=> (await snapshot()).messages.filter(message=>message.role==='user'&&message.text===third).length,{timeout:25000}).toBe(1);
 await idle();
 const delivered=await snapshot();
 expect(delivered.messages.filter(message=>message.role==='user'&&message.text===editedFirst)).toHaveLength(1);
 expect(delivered.messages.filter(message=>message.role==='user'&&[originalFirst,removedSecond,'STALE EDIT must never execute'].includes(message.text))).toHaveLength(0);
 const order=delivered.messages.filter(message=>message.role==='user'&&[editedFirst,third].includes(message.text)).map(message=>message.text);
 expect(order).toEqual([editedFirst,third]);
 await expect.poll(async()=> (await snapshot()).queued_followups?.length??0).toBe(0);
 await composer.fill('verify composer remains available after queued dispatch');
 await expect(page.getByRole('button',{name:'Send',exact:true})).toBeEnabled();
 await expect(page.getByRole('button',{name:'Checked Terminal — edit',exact:true})).toHaveCount(0);
 progress('EXPANDED: owned queue edit/remove stale races, reconnect, and FIFO dispatch passed; originals never reached Pi');
 // Steer uses the same live Pi queue but interrupts at a tool boundary.
 await submit('SLOW redirect delivery scenario');
 await expect(page.getByRole('button',{name:'Stop',exact:true})).toBeEnabled();
 await composer.fill('redirected from the Pixel composer');
 await page.getByLabel('Message delivery',{exact:true}).selectOption('steer');
 await page.getByRole('button',{name:'Redirect',exact:true}).click();
 await expect.poll(async()=> (await snapshot()).messages.filter(message=>message.role==='user'&&message.text==='redirected from the Pixel composer').length,{timeout:25000}).toBe(1);
 await idle();
 await composer.fill('verify composer remains available after steering');
 await expect(page.getByRole('button',{name:'Send',exact:true})).toBeEnabled();
 await expect(page.getByRole('button',{name:'Checked Terminal — edit',exact:true})).toHaveCount(0);
 progress('EXPANDED: real image/text attachments and admitted follow-up/steer actual delivery passed');
 // Seed persisted messages through public Pi APIs; older pagination must
 // survive the normal 200-message live snapshot projection.
 await submit('/e2e-seed-history');
 await expect.poll(async()=> (await snapshot()).history_has_more,{timeout:20000}).toBe(true);
 await idle();
 await page.getByRole('button',{name:'Load earlier messages',exact:true}).click();
 await page.getByRole('button',{name:'Search messages',exact:true}).click();
 await page.getByRole('textbox',{name:'Search loaded messages',exact:true}).fill('HISTORY_ITEM_000');
 await expect(page.getByRole('button',{name:/Pi · HISTORY_ITEM_000/})).toBeVisible();
 await page.getByRole('button',{name:/Pi · HISTORY_ITEM_000/}).click();
 await expect(page.getByText('HISTORY_ITEM_000 — preserved older conversation',{exact:true})).toBeVisible();
 progress('EXPANDED: older history and loaded-history search passed');
 for(const width of [320,390,768]){
  await page.setViewportSize({width,height:844});
  expect(await page.evaluate(()=>document.documentElement.scrollWidth>innerWidth)).toBe(false);
  await page.screenshot({path:join(outputDir,`expanded-chat-${width}.png`)});
 }
 await page.setViewportSize({width:390,height:844});
 const beforeCompact=await snapshot();
 await submit('/compact');
 await expect.poll(async()=> (await snapshot()).history_generation,{timeout:30000}).toBeGreaterThan(beforeCompact.history_generation);
 await idle();
 expect((await snapshot()).messages.some(message=>message.text.startsWith('[Context compacted]'))).toBe(true);
 await page.getByRole('button',{name:'Search messages',exact:true}).click();
 await page.getByRole('textbox',{name:'Search loaded messages',exact:true}).fill('HISTORY_ITEM_000');
 await expect(page.getByRole('button',{name:/Pi · HISTORY_ITEM_000/})).toHaveCount(0);
 progress('EXPANDED: real compact changed generation and invalidated previously loaded older search entries');
 // New is last: it must rotate to a fresh actual Pi session/instance and
 // reconnect without replaying the old command into the new conversation.
 const previous=await snapshot();
 await submit('/new');
 await expect.poll(async()=>{const current=await snapshot();return current?.session_id&&current.session_id!==previous.session_id},{timeout:15000}).toBe(true);
 await expect.poll(async()=> (await snapshot())?.messages.length,{timeout:15000}).toBe(0);
 await expect(page.getByText('Started a new conversation',{exact:true})).toBeVisible({timeout:15000});
 await composer.fill('after the new session');
 await expect(composer).toHaveValue('after the new session');
 await expect(page.getByRole('button',{name:'Send',exact:true})).toBeEnabled({timeout:15000});
 await page.getByRole('button',{name:'Send',exact:true}).click();
 await expect.poll(async()=> (await snapshot()).messages.filter(message=>message.role==='user'&&message.text==='after the new session').length,{timeout:15000}).toBe(1);
 await idle();
 expect((await snapshot()).messages.filter(message=>message.role==='user')).toHaveLength(1);
 progress('EXPANDED: new Pi session reconnected, cleared only native/new receipt, and accepted the next Send exactly once');
 expect(errors).toEqual([]);
 console.log('Expanded actual Pi mobile e2e passed: native commands, question responses, controls, attachments, queue, older history/search, responsive layout and /new identity rotation.');
 await context.close();
}catch(error){
 if(page){await page.screenshot({path:join(outputDir,'expanded-failure.png')}).catch(()=>{});console.error((await page.locator('body').innerText()).slice(-7000))}
 throw error;
}finally{await browser.close()}
