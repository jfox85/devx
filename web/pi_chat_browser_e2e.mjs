import { expectComposerValue } from './app/tests/composer-value.js';
// Invoked by TestPiChatRealPiE2E with DEVX_PI_CHAT_BROWSER_E2E=1 after npm build.
// The conversation API, extension, provider and interactive Pi are real. Only
// session-list/config scaffolding and ttyd display use deterministic fixtures.
import { chromium, expect } from './app/node_modules/@playwright/test/index.mjs';
import { mkdirSync } from 'node:fs';
import { join } from 'node:path';
import { randomUUID } from 'node:crypto';

const [baseURL, outputDir] = process.argv.slice(2);
mkdirSync(outputDir, {recursive:true});
const browser = await chromium.launch({headless:true});
let page;
try {
 const context=await browser.newContext({viewport:{width:390,height:844},isMobile:true,hasTouch:true,serviceWorkers:'block',permissions:['clipboard-read','clipboard-write'],extraHTTPHeaders:{Authorization:'Bearer e2e-private-token'}});
 await context.addInitScript(()=>{
  localStorage.setItem('devx_authed','1');
  const NativeEventSource=window.EventSource;
  window.__testChatStreams=[];
  window.__testOfflineEvents=0;window.addEventListener('offline',()=>window.__testOfflineEvents++);
  window.EventSource=class extends NativeEventSource{
   constructor(...args){super(...args);this.__frozen=false;window.__testChatStreams.push(this)}
   addEventListener(type,listener,options){
    if(type==='snapshot')return super.addEventListener(type,event=>{if(!this.__frozen)listener.call(this,event)},options);
    return super.addEventListener(type,listener,options);
   }
  };
 });
 page=await context.newPage();
 page.setDefaultTimeout(8000);
 const errors=[];
 page.on('pageerror',e=>{errors.push(e.message);console.error('PAGE ERROR:',e.message)});
 page.on('requestfailed',r=>console.error('REQUEST FAILED:',r.url(),r.failure()?.errorText));
 page.on('response',async r=>{if(r.url().includes('/api/pi-chat'))console.log('PI RESPONSE:',r.status(),r.url(),r.headers()['content-type'])});
 await page.goto(baseURL);
 await page.getByRole('button',{name:/^Pi chat live e2e/}).click();
 const composer=page.getByRole('combobox',{name:'Message Pi',exact:true});
 await expect(composer).toBeVisible({timeout:15000});
 await expect(page.getByText('tui-first',{exact:true})).toBeVisible();
 await expect(page.getByText('SLOW web-second',{exact:true})).toBeVisible();
 await composer.fill('SLOW browser-real-stream');
 await page.getByRole('button',{name:'Send',exact:true}).click();
 await expect(page.getByRole('button',{name:'Stop',exact:true})).toBeEnabled({timeout:10000});
 await expect(page.getByText(/ECHO: SLOW browser-real-stream/)).toBeVisible();
 const streamingArticle=page.getByRole('article',{name:'Pi response',exact:true}).filter({hasText:'ECHO: SLOW browser-real-stream'});
 const streamingBody=streamingArticle.locator('[data-message-text]');
 const firstStreamText=await streamingBody.innerText();
 await expect.poll(async()=>await streamingBody.innerText().then(text=>text.length),{timeout:10000}).toBeGreaterThan(firstStreamText.length+100);
 await expect(streamingArticle.getByLabel('Streaming response')).toBeVisible();
 await expect(streamingArticle.getByRole('button',{name:'Copy response',exact:true})).toHaveCount(0);
 await expect(streamingArticle.locator('[class*="animate-pulse"], [class*="animate-blink"]')).toHaveCount(0);
 await expect(page.getByRole('button',{name:'Stop',exact:true})).toBeEnabled();

 await expect.poll(async()=>await page.getByText(/ECHO: SLOW browser-real-stream/).innerText().then(t=>t.length),{timeout:10000}).toBeGreaterThan(600);
 await expect(page.locator('[aria-label="Pi activity"]')).toContainText('Writing…');
 await page.screenshot({timeout:4000,path:join(outputDir,'mobile-real-stream.png')});
 await page.getByRole('button',{name:'Stop',exact:true}).click();
 await expect.poll(async()=>{const res=await context.request.get(baseURL+'/api/pi-chat?name=pi-chat-e2e&window=0');return (await res.json()).snapshot?.state},{timeout:10000}).toBe('idle');
 await expect(page.locator('[aria-label="Pi activity"]')).toHaveCount(0);
 // Changing presentation and a full page reload must show the same history.
 await page.getByRole('button',{name:'Terminal',exact:true}).first().click();
 await expect(page.getByRole('textbox',{name:'terminal input composer'})).toBeVisible();
 await page.getByRole('button',{name:'Chat',exact:true}).click();
 await expect(composer).toBeVisible();
 await expect(page.getByText('SLOW browser-real-stream',{exact:true})).toHaveCount(1);
 await page.reload();
 await page.getByRole('button',{name:/^Pi chat live e2e/}).click();
 await expect(composer).toBeVisible({timeout:15000});
 await expect(page.getByText('tui-first',{exact:true})).toHaveCount(1);
 await expect(page.getByText('SLOW browser-real-stream',{exact:true})).toHaveCount(1);
 // Model a phone thawing with an apparently-live but silent old stream.
 // Dropping snapshots leaves connected=true and generates no onerror event.
 await page.evaluate(()=>{for(const es of window.__testChatStreams){if(es.url.includes('/api/pi-chat/events'))es.__frozen=true}});
 const discoveryResponse=await context.request.get(baseURL+'/api/pi-chat?name=pi-chat-e2e&window=0');
 const binding=(await discoveryResponse.json()).binding;
 const wakeSend=await context.request.post(baseURL+'/api/pi-chat/commands?name=pi-chat-e2e&window=0',{headers:{Origin:baseURL},data:{instance:binding.instance,session_id:binding.session_id,request_id:randomUUID(),action:'send',text:'missed while backgrounded'}});
 expect(wakeSend.status()).toBe(200);
 await page.waitForTimeout(400);
 await expect(page.getByText('missed while backgrounded',{exact:true})).toHaveCount(0);
 await page.evaluate(()=>document.dispatchEvent(new Event('visibilitychange')));
 await expect(page.getByText('missed while backgrounded',{exact:true})).toHaveCount(1,{timeout:10000});
 // Browser-level offline/online interrupts actual SSE and reconnects to the
 // authoritative snapshot, retaining the user's current draft.
 await composer.fill('draft survives reconnect');
 await context.setOffline(true);
 await page.waitForTimeout(400);
 await context.setOffline(false);
 await expect(page.getByRole('button',{name:'Send',exact:true})).toBeEnabled({timeout:15000});
 await expectComposerValue(composer,'draft survives reconnect');
 await expect(page.getByText('SLOW browser-real-stream',{exact:true})).toHaveCount(1);
 // Exercise activity metadata through actual Pi thinking/tool/text events.
 // Private thinking stays out of both the transcript and this live status row.
 await composer.fill('ACTIVITY_FULL browser activity');
 await page.getByRole('button',{name:'Send',exact:true}).click();
 const activity=page.locator('[aria-label="Pi activity"]');
 await expect(activity).toContainText('Thinking…',{timeout:10000});
 await expect(page.getByText(/ACTIVITY_PRIVATE_THOUGHT/)).toHaveCount(0);
 const thinkingResponse=await context.request.get(baseURL+'/api/pi-chat?name=pi-chat-e2e&window=0');
 const thinkingSnapshot=(await thinkingResponse.json()).snapshot;
 expect(thinkingSnapshot.activity).toBe('thinking');
 expect(JSON.stringify(thinkingSnapshot.messages)).not.toContain('ACTIVITY_PRIVATE_THOUGHT');
 await page.screenshot({timeout:4000,path:join(outputDir,'mobile-activity-thinking.png')});
 // Offline must remove the status even when the last snapshot was thinking.
 await context.setOffline(true);
 console.log('Activity offline diagnostic:',await page.evaluate(()=>({online:navigator.onLine,offlineEvents:window.__testOfflineEvents})));
 await expect(activity).toHaveCount(0,{timeout:5000});
 await context.setOffline(false);
 await expect(activity).toBeVisible({timeout:15000});
 await expect(activity).toContainText('Working…',{timeout:15000});
 await expect(activity).toContainText('activity_probe');
 await expect(activity).not.toContainText('ACTIVITY_TOOL_OUTPUT_ONLY_IN_TRANSCRIPT');
 const workingResponse=await context.request.get(baseURL+'/api/pi-chat?name=pi-chat-e2e&window=0');
 expect((await workingResponse.json()).snapshot.activity).toBe('working');
 await page.screenshot({timeout:4000,path:join(outputDir,'mobile-activity-working.png')});
 await expect(activity).toContainText('Writing…',{timeout:15000});
 await expect(activity).not.toContainText('activity_probe');
 await expect(page.getByText(/ACTIVITY_PRIVATE_THOUGHT/)).toHaveCount(0);
 await page.screenshot({timeout:4000,path:join(outputDir,'mobile-activity-writing.png')});
 await expect.poll(async()=>{const res=await context.request.get(baseURL+'/api/pi-chat?name=pi-chat-e2e&window=0');return (await res.json()).snapshot?.state},{timeout:20000}).toBe('idle');
 await expect(activity).toHaveCount(0);
 const settledResponse=await context.request.get(baseURL+'/api/pi-chat?name=pi-chat-e2e&window=0');
 const settledSnapshot=(await settledResponse.json()).snapshot;
 expect(settledSnapshot.activity).toBeUndefined();
 expect(JSON.stringify(settledSnapshot.messages)).not.toContain('ACTIVITY_PRIVATE_THOUGHT');
 console.log('Real activity e2e passed: Thinking → Working(activity_probe) → Writing; no private reasoning, no tool output in activity, no stale offline/settled activity.');
 // Completed message copy uses the exact raw Markdown, not rendered text,
 // and timestamps come from Pi's persisted message records across reload.
 await composer.fill('MESSAGE_POLISH browser raw Markdown');
 await page.getByRole('button',{name:'Send',exact:true}).click();
 let rawMessage;
 await expect.poll(async()=>{
  const res=await context.request.get(baseURL+'/api/pi-chat?name=pi-chat-e2e&window=0');
  const snap=(await res.json()).snapshot;
  rawMessage=snap?.messages.find(message=>message.role==='assistant'&&message.text.startsWith('## Message polish complete'));
  return snap?.state==='idle'&&!!rawMessage;
 },{timeout:15000}).toBe(true);
 expect(rawMessage.text.length).toBeGreaterThan(8192);
 expect(rawMessage.truncated).not.toBe(true);
 expect(rawMessage.timestamp).toMatch(/^\d{4}-\d{2}-\d{2}T/);
 const response=page.getByRole('article',{name:'Pi response',exact:true}).filter({hasText:'Message polish complete'});
 const originalTimestamp=rawMessage.timestamp;
 await expect(response.locator('time')).toHaveAttribute('datetime',originalTimestamp);
 await response.getByRole('button',{name:'Copy response',exact:true}).click();
 expect(await page.evaluate(()=>navigator.clipboard.readText())).toBe(rawMessage.text);
 const userMessage=page.getByRole('article',{name:'Your message',exact:true}).filter({hasText:'MESSAGE_POLISH browser raw Markdown'});
 await userMessage.getByRole('button',{name:'Copy message',exact:true}).click();
 expect(await page.evaluate(()=>navigator.clipboard.readText())).toBe('MESSAGE_POLISH browser raw Markdown');
 // Explicit clipboard denial must produce feedback, never claim success.
 await page.evaluate(()=>{
  const original=navigator.clipboard.writeText.bind(navigator.clipboard);
  window.__restoreTestClipboard=()=>Object.defineProperty(navigator.clipboard,'writeText',{configurable:true,value:original});
  Object.defineProperty(navigator.clipboard,'writeText',{configurable:true,value:async()=>{throw new DOMException('Denied by test','NotAllowedError')}});
 });
 await response.getByRole('button',{name:'Copy response',exact:true}).click();
 await expect(response.getByRole('alert')).toContainText(/copy|clipboard/i);
 await expect(response.getByRole('button',{name:'Copy response',exact:true})).not.toHaveText('Copied');
 await page.evaluate(()=>window.__restoreTestClipboard());
 await page.reload();
 await page.getByRole('button',{name:/^Pi chat live e2e/}).click();
 await expect(composer).toBeVisible({timeout:15000});
 await expect(response.locator('time')).toHaveAttribute('datetime',originalTimestamp);
 const reloadedResponse=await context.request.get(baseURL+'/api/pi-chat?name=pi-chat-e2e&window=0');
 const reloadedMessage=(await reloadedResponse.json()).snapshot.messages.find(message=>message.id===rawMessage.id);
 expect(reloadedMessage.timestamp).toBe(originalTimestamp);
 expect(reloadedMessage.text).toBe(rawMessage.text);
 await response.getByRole('button',{name:'Copy response',exact:true}).click();
 expect(await page.evaluate(()=>navigator.clipboard.readText())).toBe(rawMessage.text);
 for(const width of [320,390,768]){
  await page.setViewportSize({width,height:844});
  await response.locator('time').scrollIntoViewIfNeeded();
  expect(await page.evaluate(()=>document.documentElement.scrollWidth>innerWidth)).toBe(false);
  expect((await response.getByRole('button',{name:'Copy response',exact:true}).boundingBox()).height).toBeGreaterThanOrEqual(44);
  await page.screenshot({timeout:4000,path:join(outputDir,`message-polish-${width}.png`)});
 }
 await page.setViewportSize({width:390,height:844});
 console.log('Message polish e2e passed: multiple live text increments, stable caret/status, no completed-copy during stream, exact raw Markdown clipboard >8KiB, explicit clipboard denial, persisted actual timestamps after reload, no overflow at320/390/768.');
 if(await page.evaluate(()=>document.documentElement.scrollWidth>innerWidth))throw new Error('mobile document overflows horizontally');
 await page.screenshot({timeout:4000,path:join(outputDir,'mobile-real-reconnected.png')});
 if(errors.length)throw new Error('browser errors: '+errors.join('; '));
 console.log('Real browser e2e passed: mobile rendering, real Pi history/streaming, Send/Stop, Chat/Terminal, reload, offline reconnect, preserved draft, no duplicate user messages.');
 await context.close();
}catch(error){
 if(page){await page.screenshot({timeout:4000,path:join(outputDir,'mobile-real-failure.png')}).catch(()=>{});console.error((await page.locator('body').innerText().catch(()=>'' )).slice(0,5000))}
 throw error;
}finally{await browser.close()}
