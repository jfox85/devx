import { expectComposerValue } from './app/tests/composer-value.js';
// Independent real browser -> Go -> interactive Pi expanded-feature coverage.
import { chromium, expect } from './app/node_modules/@playwright/test/index.mjs';
import { mkdirSync, writeFileSync, appendFileSync, readFileSync, realpathSync } from 'node:fs';
import { join, dirname } from 'node:path';
import { randomUUID } from 'node:crypto';

const [baseURL, outputDir] = process.argv.slice(2);
mkdirSync(outputDir, { recursive: true });
const queueOutputDir=join(outputDir,'..','..','queue');
mkdirSync(queueOutputDir,{recursive:true});
const imageOutputDir=join(outputDir,'..','..','sent-images');
mkdirSync(imageOutputDir,{recursive:true});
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
 // An "unknown" reply shows the "Not sure Pi got your last message" alert, so
 // check the reply to the original POST rather than a later receipt.
 const submitAccepted = async text => {
  const reply=page.waitForResponse(response=>response.request().method()==='POST'&&response.url().includes('/api/pi-chat/commands')&&response.request().postDataJSON().text===text);
  await submit(text);
  expect((await (await reply).json()).state).toBe('accepted');
  await expect(page.getByText(/^Not sure Pi got your last message/)).toHaveCount(0);
 };
 // Real command discovery and native execution must not create model prompts.
 await composer.fill('/e2e-c');
 await expect(page.getByRole('option')).toHaveCount(1);
 await expect(page.getByRole('option')).toContainText('/e2e-confirm');
 const beforeCompletionPosts=commandPosts.length;
 await composer.press('Tab');
 await expectComposerValue(composer,'/e2e-confirm ');
 await expect(composer).toBeFocused();
 await expect(page.getByLabel('Command documentation',{exact:true})).toContainText('Ask an inline confirmation');
 expect(commandPosts.length).toBe(beforeCompletionPosts);
 await composer.fill('/e2e');
 await expect(page.getByLabel('Pi commands')).toContainText('/e2e-confirm');
 await composer.press('ArrowDown');
 await composer.press('Enter');
 await expectComposerValue(composer,'/e2e-select ');
 expect(commandPosts.length).toBe(beforeCompletionPosts);
 await composer.fill('/e2e');
 await page.screenshot({path:join(outputDir,'commands-mobile.png')});
 progress('EXPANDED: real Pi catalog filtering, Tab/arrow/Enter completion and docs passed without submitting');
 const beforeHelp=(await snapshot()).messages.length;
 await submit('/help');
 await expect(page.getByRole('button',{name:'Dismiss command result',exact:true})).toBeVisible();
 expect((await snapshot()).messages.length).toBe(beforeHelp);
 await page.getByRole('button',{name:'Dismiss command result',exact:true}).click();
 await submitAccepted('/name Pixel preview');
 await submit('/session');
 await expect(page.locator('pre').filter({hasText:'Name: Pixel preview'})).toBeVisible();
 expect((await snapshot()).messages.length).toBe(beforeHelp);
 await page.getByRole('button',{name:'Dismiss command result',exact:true}).click();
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
 const beforeMcp = (await snapshot()).messages.filter(message=>message.role==='user').length;
 await submit('/mcp reconnect');
 const mcpQuestion=page.getByRole('region',{name:'Pi question'});
 await expect(mcpQuestion).toBeVisible();
 await mcpQuestion.getByRole('radio',{name:'fixture',exact:true}).check();
 await mcpQuestion.getByRole('button',{name:'Choose',exact:true}).click();
 await expect(page.getByText('Command result: Reconnected to MCP server "fixture" (connected · 2 tools).',{exact:true})).toBeVisible();
 await page.getByText('Command result: Reconnected to MCP server "fixture" (connected · 2 tools).',{exact:true}).screenshot({path:join(outputDir,'mcp-reconnect-mobile.png')});
 await submit('/mcp reconnect unavailable');
 await expect(page.getByText('Error: MCP fixture reconnect failed.',{exact:true})).toBeVisible();
 await page.getByText('Error: MCP fixture reconnect failed.',{exact:true}).screenshot({path:join(outputDir,'mcp-reconnect-error-mobile.png')});
 expect((await snapshot()).messages.filter(message=>message.role==='user')).toHaveLength(beforeMcp);
 await page.reload();
 await page.getByRole('button',{name:/^Pi chat live e2e/}).click();
 await expect(page.getByText('Command result: Reconnected to MCP server "fixture" (connected · 2 tools).',{exact:true})).toBeVisible();
 await expect(page.getByText('Error: MCP fixture reconnect failed.',{exact:true})).toBeVisible();
 await submit('/notification-audit');
 await expect(page.getByText('COMMAND_CONTEXT_EXCLUDED:true',{exact:true})).toBeVisible();
 progress('EXPANDED: MCP reconnect selection, success and failure visible without a model prompt');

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
 let releasePendingImage,continuedPendingImage;
 const pendingImageHold=new Promise(resolve=>{releasePendingImage=resolve});
 const pendingImageContinued=new Promise(resolve=>{continuedPendingImage=resolve});
 const holdImageSend=async route=>{const command=route.request().method()==='POST'?route.request().postDataJSON():null;if(command?.action==='send'&&command.text==='ATTACHMENT_E2E please inspect the attached context'){await pendingImageHold;await route.continue();continuedPendingImage();return}return route.continue()};
 await page.route('**/api/pi-chat/commands?**',holdImageSend);
 const beforePendingImageCount=(await snapshot()).messages.filter(message=>message.role==='user').length;
 await submit('ATTACHMENT_E2E please inspect the attached context');
 const sendingImage=page.getByRole('img',{name:'Sending image 1',exact:true});
 await expect(sendingImage).toBeVisible();await expect.poll(()=>sendingImage.evaluate(node=>node.complete&&node.naturalWidth===16)).toBe(true);
 expect((await snapshot()).messages.filter(message=>message.role==='user').length).toBe(beforePendingImageCount);
 await page.screenshot({path:join(imageOutputDir,'pending-image-mobile.png')});
 releasePendingImage();await pendingImageContinued;await page.unroute('**/api/pi-chat/commands?**',holdImageSend);
 progress('EXPANDED: pending local image visible before actual POST release without duplicate delivery');
 await expect(page.getByText('ATTACHMENT_INPUT:1:true',{exact:true})).toBeVisible();
 await idle();
 const attachmentPost=commandPosts.find(command=>command.text?.startsWith('ATTACHMENT_E2E'));
 expect(attachmentPost.images).toHaveLength(1);expect(attachmentPost.attachments).toHaveLength(1);
 expect(attachmentPost.attachments[0].text).toBe('fixture notes content\nA second line.\n');
 const imageSnapshot=await snapshot();
 const firstImageMessage=imageSnapshot.messages.find(message=>message.role==='user'&&message.text.startsWith('ATTACHMENT_E2E please inspect'));
 expect(firstImageMessage.images).toEqual([{index:0,mime_type:'image/png'}]);
 expect(firstImageMessage.text).not.toContain('[Image]');
 expect(JSON.stringify(imageSnapshot)).not.toContain(png.toString('base64'));
 const imageArticle=id=>page.locator('[data-message-id="'+id+'"]');
 const loadedImage=async(image)=>{await expect(image).toBeVisible();await expect.poll(()=>image.evaluate(node=>node.complete&&node.naturalWidth===16&&node.naturalHeight===16)).toBe(true)};
 const imageURL=(state,messageId,index)=>baseURL+'/api/pi-chat/image?'+new URLSearchParams({name:'pi-chat-e2e',window:'0',instance:state.instance,session_id:state.session_id,history_generation:String(state.history_generation),message_id:messageId,index:String(index)});
 await imageArticle(firstImageMessage.id).scrollIntoViewIfNeeded();
 await loadedImage(imageArticle(firstImageMessage.id).locator('img'));
 await expect(imageArticle(firstImageMessage.id)).not.toContainText('[Image]');
 const actualImageResponse=await context.request.get(imageURL(imageSnapshot,firstImageMessage.id,0));
 expect(actualImageResponse.status()).toBe(200);
 const actualImage=await actualImageResponse.json();expect(actualImage.mime_type).toBe('image/png');
 expect(Buffer.from(actualImage.data,'base64').subarray(0,8)).toEqual(png.subarray(0,8));
 const staleImageResponse=await context.request.get(imageURL({...imageSnapshot,history_generation:imageSnapshot.history_generation+1},firstImageMessage.id,0));
 expect(staleImageResponse.status()).toBe(409);
 const firstImageButton=imageArticle(firstImageMessage.id).getByRole('button',{name:'Open attached image 1',exact:true});
 await firstImageButton.click();
 const imageViewer=page.getByRole('dialog',{name:'Attached image',exact:true});
 await expect(imageViewer).toBeVisible();await loadedImage(imageViewer.locator('img'));
 await page.screenshot({path:join(imageOutputDir,'image-viewer-mobile.png')});
 await imageViewer.getByRole('button',{name:'Close image preview',exact:true}).click();
 await expect(imageViewer).toHaveCount(0);await expect(firstImageButton).toBeFocused();
 await firstImageButton.click();await expect(imageViewer).toBeVisible();
 await page.keyboard.press('Escape');await expect(imageViewer).toHaveCount(0);await expect(firstImageButton).toBeFocused();
 await page.screenshot({path:join(imageOutputDir,'sent-image-mobile.png')});
 await expect(page.getByLabel('Attachments')).toHaveCount(0);
 // Persisted image reads survive a full browser/controller reconstruction.
 await page.reload();await page.getByRole('button',{name:/^Pi chat live e2e/}).click();
 await imageArticle(firstImageMessage.id).scrollIntoViewIfNeeded();
 await loadedImage(imageArticle(firstImageMessage.id).locator('img'));
 const bluePNG=Buffer.from('iVBORw0KGgoAAAANSUhEUgAAABAAAAAQCAIAAACQkWg2AAAAFklEQVR4nGNQi7pEEmIY1TCqYfhqAAAFW1IQV/GTpAAAAABJRU5ErkJggg==','base64');
 const beforeImageOnly=await snapshot();
 await page.getByLabel('Choose images',{exact:true}).setInputFiles([{name:'green.png',mimeType:'image/png',buffer:png},{name:'blue.png',mimeType:'image/png',buffer:bluePNG}]);
 await expect(page.getByLabel('Remove blue.png',{exact:true})).toBeVisible();
 await composer.fill('');await page.getByRole('button',{name:'Send',exact:true}).click();
 await expect.poll(async()=> (await snapshot()).messages.filter(message=>message.role==='user').length).toBe(beforeImageOnly.messages.filter(message=>message.role==='user').length+1);
 await idle();
 const imageOnlySnapshot=await snapshot();
 const imageOnlyMessage=[...imageOnlySnapshot.messages].reverse().find(message=>message.role==='user');
 expect(imageOnlyMessage.text.trim()).toBe('');
 expect(imageOnlyMessage.images).toEqual([{index:0,mime_type:'image/png'},{index:1,mime_type:'image/png'}]);
 const imageOnlyArticle=imageArticle(imageOnlyMessage.id);
 await imageOnlyArticle.scrollIntoViewIfNeeded();await expect(imageOnlyArticle.locator('img')).toHaveCount(2);
 await loadedImage(imageOnlyArticle.locator('img').nth(0));await loadedImage(imageOnlyArticle.locator('img').nth(1));
 const imageOnlyData=await Promise.all([0,1].map(async index=>{const response=await context.request.get(imageURL(imageOnlySnapshot,imageOnlyMessage.id,index));expect(response.status()).toBe(200);return response.json()}));
 expect(imageOnlyData[0].data).toBe(actualImage.data);
 expect(imageOnlyData[0].data).not.toBe(imageOnlyData[1].data);
 expect(Buffer.from(imageOnlyData[0].data,'base64').subarray(0,8)).toEqual(png.subarray(0,8));
 expect(Buffer.from(imageOnlyData[1].data,'base64').subarray(0,8)).toEqual(bluePNG.subarray(0,8));
 for(const width of [320,390,1280]){
  await page.setViewportSize({width,height:844});await imageOnlyArticle.scrollIntoViewIfNeeded();
  expect(await page.evaluate(()=>document.documentElement.scrollWidth>innerWidth)).toBe(false);
  await page.screenshot({path:join(imageOutputDir,`image-only-${width}.png`)});
 }
 await page.setViewportSize({width:390,height:844});
 await imageOnlyArticle.screenshot({path:join(imageOutputDir,'image-only-message-closeup.png')});
 const firstOnlyButton=imageOnlyArticle.getByRole('button',{name:'Open attached image 1',exact:true});
 await firstOnlyButton.click();await expect(imageViewer).toBeVisible();
 await loadedImage(imageViewer.locator('img'));const firstPreviewURL=await imageViewer.locator('img').getAttribute('src');
 await expect(imageViewer.getByRole('button',{name:'Previous image',exact:true})).toBeDisabled();
 await imageViewer.getByRole('button',{name:'Next image',exact:true}).click();
 await expect(imageViewer).toContainText('Image 2 of 2');await loadedImage(imageViewer.locator('img'));
 expect(await imageViewer.locator('img').getAttribute('src')).not.toBe(firstPreviewURL);
 await expect(imageViewer.getByRole('button',{name:'Next image',exact:true})).toBeDisabled();
 const closeImage=imageViewer.getByRole('button',{name:'Close image preview',exact:true});
 await expect(closeImage).toBeFocused();
 for(const key of ['Tab','Tab','Shift+Tab']){await page.keyboard.press(key);expect(await imageViewer.evaluate(node=>node.contains(document.activeElement))).toBe(true)}
 await imageViewer.getByRole('button',{name:'Previous image',exact:true}).click();
 await expect(imageViewer).toContainText('Image 1 of 2');await expect(closeImage).toBeFocused();
 for(const key of ['Tab','Shift+Tab']){await page.keyboard.press(key);expect(await imageViewer.evaluate(node=>node.contains(document.activeElement))).toBe(true)}
 await page.keyboard.press('ArrowRight');await expect(imageViewer).toContainText('Image 2 of 2');
 await page.keyboard.press('ArrowLeft');await expect(imageViewer).toContainText('Image 1 of 2');
 await page.keyboard.press('Escape');await expect(imageViewer).toHaveCount(0);await expect(firstOnlyButton).toBeFocused();
 // Reconstruct the controller while one legitimate image read is unavailable.
 const unavailableImage=async route=>{const url=new URL(route.request().url());if(url.searchParams.get('message_id')===imageOnlyMessage.id&&url.searchParams.get('index')==='1')return route.fulfill({status:404,json:{error:'Image unavailable'}});return route.continue()};
 await page.route('**/api/pi-chat/image?**',unavailableImage);
 await page.reload();await page.getByRole('button',{name:/^Pi chat live e2e/}).click();
 await imageOnlyArticle.scrollIntoViewIfNeeded();
 const retryImage=imageOnlyArticle.getByRole('button',{name:'Retry attached image 2',exact:true});
 await expect(retryImage).toBeVisible();await expect(imageOnlyArticle).toContainText('Image unavailable');
 await loadedImage(imageOnlyArticle.locator('img'));
 await page.screenshot({path:join(imageOutputDir,'unavailable-image-mobile.png')});
 const beforeImageRetryPosts=commandPosts.length;
 await page.unroute('**/api/pi-chat/image?**',unavailableImage);await retryImage.click();
 await expect(imageOnlyArticle.locator('img')).toHaveCount(2);await loadedImage(imageOnlyArticle.locator('img').nth(1));
 expect(commandPosts.length).toBe(beforeImageRetryPosts);
 progress('EXPANDED: image modal close/Escape/navigation restore focus, unavailable image retry reads without resending');

 progress('EXPANDED: actual sent thumbnails load valid bytes, survive reload, and preserve two ordered image-only attachments');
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
 await expectComposerValue(composer,'new draft survives the interrupted upload');
 await expect(page.getByLabel('Remove durable.png',{exact:true})).toHaveCount(1);
 expect((await snapshot()).messages.filter(message=>message.role==='user'&&message.text.startsWith(uncertainText))).toHaveLength(1);
 // Chat also checks by itself, and that removes this button. Press it while
 // receipts are still hidden, then let either check find the answer.
 await page.getByRole('button',{name:'Check again',exact:true}).click();
 await expect(page.getByLabel('Remove durable.png',{exact:true})).toHaveCount(1);
 await page.unroute('**/api/pi-chat/commands?**',hideReceipt);
 await expect(page.getByLabel('Remove durable.png',{exact:true})).toHaveCount(0,{timeout:15000});
 await expect(page.getByRole('button',{name:'Check again',exact:true})).toHaveCount(0);
 await expectComposerValue(composer,'new draft survives the interrupted upload');
 expect(commandPosts.filter(command=>command.text===uncertainText)).toHaveLength(1);
 const uncertainImageMessage=(await snapshot()).messages.find(message=>message.role==='user'&&message.text.startsWith(uncertainText));
 expect(uncertainImageMessage.images).toHaveLength(1);
 await imageArticle(uncertainImageMessage.id).scrollIntoViewIfNeeded();
 await loadedImage(imageArticle(uncertainImageMessage.id).locator('img'));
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
  await expectComposerValue(composer,'');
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
 // Chat opens with the newest 40 messages and each tap adds up to 50, so the
 // first seeded item and the older image take several pages.
 const loadEarlier=page.getByRole('button',{name:'Load earlier messages',exact:true});
 await expect(loadEarlier).toBeVisible();
 let historyPages=0;
 while(await loadEarlier.count()){
  expect(++historyPages).toBeLessThan(20);
  await loadEarlier.click();
  await expect(page.getByRole('button',{name:'Loading earlier messages…',exact:true})).toHaveCount(0);
 }
 progress('EXPANDED: loaded all older history in '+historyPages+' pages');
 await page.getByRole('button',{name:'Search messages',exact:true}).click();
 await page.getByRole('textbox',{name:'Search loaded messages',exact:true}).fill('HISTORY_ITEM_000');
 await expect(page.getByRole('button',{name:/Pi · HISTORY_ITEM_000/})).toBeVisible();
 await page.getByRole('button',{name:/Pi · HISTORY_ITEM_000/}).click();
 await expect(page.getByText('HISTORY_ITEM_000 — preserved older conversation',{exact:true})).toBeVisible();
 await imageArticle(firstImageMessage.id).scrollIntoViewIfNeeded();
 await loadedImage(imageArticle(firstImageMessage.id).locator('img'));
 await page.screenshot({path:join(imageOutputDir,'older-image-mobile.png')});
 progress('EXPANDED: actual sent image remains readable after older-history pagination');
 progress('EXPANDED: older history and loaded-history search passed');
 for(const width of [320,390,768]){
  await page.setViewportSize({width,height:844});
  expect(await page.evaluate(()=>document.documentElement.scrollWidth>innerWidth)).toBe(false);
  await page.screenshot({path:join(outputDir,`expanded-chat-${width}.png`)});
 }
 await page.setViewportSize({width:390,height:844});
 const beforeCompact=await snapshot();
 await submitAccepted('/compact');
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
 await expect(page.getByText('Ask Pi anything.',{exact:true})).toBeVisible({timeout:15000});
 await expect(page.getByRole('article',{name:'Your message',exact:true}).locator('img')).toHaveCount(0);
 await composer.fill('after the new session');
 await expectComposerValue(composer,'after the new session');
 await expect(page.getByRole('button',{name:'Send',exact:true})).toBeEnabled({timeout:15000});
 await page.getByRole('button',{name:'Send',exact:true}).click();
 await expect.poll(async()=> (await snapshot()).messages.filter(message=>message.role==='user'&&message.text==='after the new session').length,{timeout:15000}).toBe(1);
 await idle();
 expect((await snapshot()).messages.filter(message=>message.role==='user')).toHaveLength(1);
 if(process.env.DEVX_PI_CHAT_PROOF_IMAGE){
  await page.getByLabel('Choose images',{exact:true}).setInputFiles(process.env.DEVX_PI_CHAT_PROOF_IMAGE);
  await expect(page.getByLabel('Attachments')).toBeVisible();
  await submit('Display this image in Chat');await idle();
  await expect.poll(async()=> (await snapshot()).messages.some(message=>message.role==='user'&&message.text==='Display this image in Chat'&&message.images?.length===1)).toBe(true);
  const proofMessage=(await snapshot()).messages.find(message=>message.role==='user'&&message.text==='Display this image in Chat');
  const proofArticle=imageArticle(proofMessage.id);await proofArticle.scrollIntoViewIfNeeded();
  const proofImage=proofArticle.getByRole('img',{name:'Attached image 1',exact:true});
  await expect(proofImage).toBeVisible();await expect.poll(()=>proofImage.evaluate(node=>node.complete&&node.naturalWidth>0&&node.naturalHeight>0)).toBe(true);
  await proofArticle.screenshot({path:join(imageOutputDir,'real-image-message-closeup.png')});
  await page.screenshot({path:join(imageOutputDir,'real-image-mobile.png')});
  progress('EXPANDED: provided local proof image displayed from actual Pi transcript using only local faux provider');
 }

 progress('EXPANDED: new Pi session reconnected, cleared only native/new receipt, and accepted the next Send exactly once');
 expect(errors).toEqual([]);
 console.log('Expanded actual Pi mobile e2e passed: native commands, question responses, controls, attachments, queue, older history/search, responsive layout and /new identity rotation.');
 await context.close();
}catch(error){
 if(page){await page.screenshot({path:join(outputDir,'expanded-failure.png')}).catch(()=>{});console.error((await page.locator('body').innerText()).slice(-7000))}
 throw error;
}finally{await browser.close()}
