import { expectComposerValue } from './app/tests/composer-value.js';
// Real installed pi-subagents producer -> real Pi custom message -> Go -> browser.
import { chromium,expect } from './app/node_modules/@playwright/test/index.mjs';
import {readFileSync,writeFileSync,renameSync,mkdirSync,appendFileSync} from 'node:fs';
import {join} from 'node:path';
const [baseURL,outputDir]=process.argv.slice(2),fixture=process.env.DEVX_PI_CHAT_SUBAGENTS_TEST_ROOT;
if(!fixture?.startsWith('/tmp/dxpc-e2e-'))throw new Error('Private notice fixture required');
const controlPath=join(fixture,'subagents-control.json'),runId='7ad2868b-2356-4387-a537-b79c5a4f4271';
mkdirSync(outputDir,{recursive:true});writeFileSync(join(outputDir,'progress.log'),'');
const progress=text=>{console.log(text);appendFileSync(join(outputDir,'progress.log'),text+'\n')};
const control={...JSON.parse(readFileSync(controlPath,'utf8')),mode:'live',jobs:[{id:runId,agent:'fixture-worker',status:'running',activity:'needs_attention',progress:'Read-only fixture activity'}]};
writeFileSync(controlPath+'.next',JSON.stringify(control),{mode:0o600});renameSync(controlPath+'.next',controlPath);
const browser=await chromium.launch();let page;
try{
 const context=await browser.newContext({viewport:{width:390,height:844},isMobile:true,hasTouch:true,serviceWorkers:'block',extraHTTPHeaders:{Authorization:'Bearer e2e-private-token'}});
 await context.grantPermissions(['clipboard-read','clipboard-write']);
 await context.addInitScript(()=>localStorage.setItem('devx_authed','1'));
 page=await context.newPage();page.setDefaultTimeout(15000);
 const posts=[],errors=[];page.on('pageerror',error=>errors.push(error.message));
 page.on('request',request=>{if(request.method()==='POST'&&request.url().includes('/api/pi-chat/commands'))posts.push(request.postDataJSON())});
 const snapshot=async()=>{const response=await context.request.get(baseURL+'/api/pi-chat?name=pi-chat-e2e&window=0');expect(response.status()).toBe(200);return (await response.json()).snapshot};
 const idle=()=>expect.poll(async()=> (await snapshot())?.state,{timeout:30000}).toBe('idle');
 await page.goto(baseURL);await page.getByRole('button',{name:/^Pi chat live e2e/}).click();
 const composer=page.getByRole('combobox',{name:'Message Pi',exact:true});await expect(composer).toBeVisible();
 await expect.poll(async()=> (await snapshot()).subagents?.state,{timeout:20000}).toBe('live');
 // Actual Pi user history is recall-only: list selection and Escape never post.
 const beforeRecall=await snapshot(),recallPosts=posts.length,recallDraft='Unsent actual-browser draft';
 expect(beforeRecall.messages.some(message=>message.role==='user'&&message.text==='tui-first')).toBe(true);
 await composer.fill(recallDraft);await page.getByRole('button',{name:'Add attachment or command',exact:true}).click();await page.getByRole('button',{name:'Prompt history',exact:true}).click();
 const promptHistory=page.getByRole('dialog',{name:'Prompt history',exact:true});await expect(promptHistory).toBeVisible();await expect(promptHistory.getByRole('button',{name:'Use prompt 1',exact:true})).toContainText('tui-first');
 await page.screenshot({path:join(outputDir,'prompt-history-real.png')});await promptHistory.getByRole('button',{name:'Use prompt 1',exact:true}).click();await expectComposerValue(composer,'tui-first');await composer.press('Escape');await expectComposerValue(composer,recallDraft);
 expect(posts.length).toBe(recallPosts);expect((await snapshot()).messages.map(message=>message.id)).toEqual(beforeRecall.messages.map(message=>message.id));await page.screenshot({path:join(outputDir,'prompt-history-restored-real.png')});await composer.fill('');
 progress('PROMPT HISTORY: real Pi terminal user prompt listed/recalled without POST or attachment replay; Escape restores unsent draft');
 const actualLink='https://agentlibrary.croutonhq.com/#/p/prj_xt-szoeM56qMFJph/a/art_AKbzFSEGZErf9lzJ',rawLinkDraft='Unsent artifact link '+actualLink,linkDraftPosts=posts.length;
 await composer.fill(rawLinkDraft);await composer.blur();await expect(page.getByLabel('Links in draft',{exact:true})).toHaveCount(0);await expect(composer.locator('[data-inline-url]')).toHaveCount(1);await expect(composer.locator('[data-inline-url]')).toHaveAttribute('title',actualLink);await expectComposerValue(composer,rawLinkDraft);expect(posts.length).toBe(linkDraftPosts);await composer.fill('');
 progress('LINKS: real bridge composer previews exact full-hash destination without modifying or posting draft');
 const submit=async text=>{await composer.fill(text);await page.getByRole('button',{name:'Send',exact:true}).click()};
 const before=await snapshot(),beforeIds=new Set(before.messages.map(message=>message.id));
 await submit('/e2e-control-notice');
 await expect.poll(async()=> (await snapshot()).messages.some(message=>message.subagent_notice?.agent==='fixture-worker')).toBe(true);
 await idle();
 const after=await snapshot(),notice=after.messages.find(message=>message.subagent_notice?.agent==='fixture-worker');
 const raw=readFileSync(controlPath+'.notice.txt','utf8');
 expect(notice.text).toBe(raw);expect(raw).toContain(runId);expect(raw).toContain('Recovery:');
 expect(after.messages.filter(message=>!beforeIds.has(message.id))).toHaveLength(1);
 expect(notice.subagent_notice).toMatchObject({kind:'attention',agent:'fixture-worker',signal:'tool_open_threshold',current_tool:'bash',tool_duration_ms:240000,turns:4,tokens:1234,tool_count:7});
 const article=id=>page.locator('[data-message-id="'+id+'"]'),card=article(notice.id);
 await card.scrollIntoViewIfNeeded();await expect(card).toHaveAttribute('aria-label','Subagent notice');
 await expect(card.getByRole('heading',{name:'fixture-worker',exact:true})).toBeVisible();
 const visible=await card.innerText();
 expect(visible).toContain('Needs attention');expect(visible).toMatch(/bash[\s\S]*4m/i);
 expect(visible).toMatch(/4 turns/);expect(visible).toMatch(/(?:1,?234|1\.2k) tokens/i);expect(visible).toMatch(/7 tool calls/);
 for(const hidden of [runId,'Hint:','Recovery:','subagent({','command.cancel','stuck'])expect(visible).not.toContain(hidden);
 expect(visible).toContain('Long-running tools may be intentional.');
 await expect(card.getByRole('button',{name:/^(Cancel|Interrupt|Resume|Steer|Yield)$/i})).toHaveCount(0);
 for(const width of [320,390,1280]){
  await page.setViewportSize({width,height:844});await card.scrollIntoViewIfNeeded();expect(await page.evaluate(()=>document.documentElement.scrollWidth>innerWidth)).toBe(false);
  await page.screenshot({path:join(outputDir,`notice-${width}.png`)});await card.screenshot({path:join(outputDir,`notice-closeup-${width}.png`)});
 }
 await page.setViewportSize({width:390,height:844});
 await card.getByLabel('Subagent notice details',{exact:true}).click();
 await expect(card.locator('pre')).toBeVisible();expect(await card.locator('pre').innerText()).toBe(raw);
 await card.getByRole('button',{name:'Copy response',exact:true}).click();expect(await page.evaluate(()=>navigator.clipboard.readText())).toBe(raw);
 await page.screenshot({path:join(outputDir,'notice-details-mobile.png')});
 const postsBeforeView=posts.length,view=card.getByRole('button',{name:'View subagents',exact:true});
 await view.click();const drawer=page.getByRole('dialog',{name:'Subagent activity',exact:true});await expect(drawer).toBeVisible();
 await expect(drawer.getByRole('article',{name:'Subagent fixture-worker',exact:true})).toBeVisible();
 const closeDrawer=page.getByRole('button',{name:'Close subagent activity',exact:true});await expect(closeDrawer).toBeFocused();
 const drawerFocus=await page.evaluate(()=>{const label=()=>document.activeElement?.getAttribute('aria-label');const before=label();window.dispatchEvent(new Event('devx:focusTerminal'));return{before,after:label()}});
 expect(drawerFocus).toEqual({before:'Close subagent activity',after:'Close subagent activity'});
 expect(posts.length).toBe(postsBeforeView);
 await page.getByRole('button',{name:'Close subagent activity',exact:true}).click();await expect(view).toBeFocused();
 progress('NOTICES: real package notice renders concise status/metrics; raw instructions only in Details; exact clipboard; read-only drawer');
 await page.reload();await page.getByRole('button',{name:/^Pi chat live e2e/}).click();await card.scrollIntoViewIfNeeded();
 expect(await card.innerText()).not.toContain(runId);await expect(card.getByLabel('Subagent notice details',{exact:true})).toBeVisible();
 // Unsupported custom types and actual user/assistant lookalikes stay ordinary text.
 const beforeUnknown=await snapshot(),knownIds=new Set(beforeUnknown.messages.map(message=>message.id));
 await submit('/e2e-unknown-notice');
 await expect.poll(async()=> (await snapshot()).messages.filter(message=>!knownIds.has(message.id)).length).toBe(1);await idle();
 const unknown=(await snapshot()).messages.find(message=>!knownIds.has(message.id));
 expect(unknown.text).toBe(raw);expect(unknown.subagent_notice).toBeUndefined();
 await article(unknown.id).scrollIntoViewIfNeeded();expect(await article(unknown.id).innerText()).toContain(runId);
 await expect(article(unknown.id).getByRole('button',{name:'View subagents',exact:true})).toHaveCount(0);
 const quoted='Quoted notice example only:\n\n'+raw;
 await submit(quoted);
 await expect.poll(async()=>{const messages=(await snapshot()).messages;return messages.some(message=>message.role==='user'&&message.text===quoted)&&messages.some(message=>message.role==='assistant'&&message.text.startsWith('ECHO: Quoted notice example only:')&&!message.streaming)},{timeout:30000}).toBe(true);
 await idle();
 const quotedSnapshot=await snapshot(),userQuote=quotedSnapshot.messages.find(message=>message.role==='user'&&message.text===quoted),assistantQuote=quotedSnapshot.messages.find(message=>message.role==='assistant'&&message.text.startsWith('ECHO: Quoted notice example only:'));
 expect(userQuote).toBeTruthy();expect(assistantQuote).toBeTruthy();expect(userQuote.subagent_notice).toBeUndefined();expect(assistantQuote.subagent_notice).toBeUndefined();
 await expect(page.getByRole('article',{name:'Subagent notice',exact:true})).toHaveCount(1);
 for(const plain of [userQuote,assistantQuote]){await article(plain.id).scrollIntoViewIfNeeded();expect(await article(plain.id).innerText()).toContain(runId);await expect(article(plain.id).getByRole('button',{name:'View subagents',exact:true})).toHaveCount(0)}
 progress('NOTICES: unknown custom type plus actual user/assistant quoted lookalikes remain plain and inert');
 // Completion messages use the installed producer's actual formatters and
 // its public details.runs allowlist, never text-based success inference.
 const beforeResults=await snapshot(),resultBaseline=new Set(beforeResults.messages.map(message=>message.id));
 await submit('/e2e-completion-notices');
 await expect.poll(()=>{try{return JSON.parse(readFileSync(controlPath+'.completions.json','utf8')).length}catch{return 0}}).toBe(7);
 const completionCases=JSON.parse(readFileSync(controlPath+'.completions.json','utf8'));
 const visibleCases=completionCases.filter(test=>test.display);
 await expect.poll(async()=> (await snapshot()).messages.filter(message=>!resultBaseline.has(message.id)).length).toBe(visibleCases.length);
 await idle();
 const resultsSnapshot=await snapshot(),completionMessages=new Map();
 expect(resultsSnapshot.messages.some(message=>message.text.includes('HIDDEN_COMPLETION_SENTINEL'))).toBe(false);
 for(const test of visibleCases){
  const message=resultsSnapshot.messages.find(message=>!resultBaseline.has(message.id)&&message.text===test.raw);expect(message).toBeTruthy();completionMessages.set(test.key,message);
  if(test.customType!=='subagent-notify'){expect(message.subagent_notice).toBeUndefined();continue}
  const result=message.subagent_notice;expect(result.kind).toBe('results');
  const normalized=test.runs.map(run=>['completed','failed','partial','stopped','paused','rejected','timed_out'].includes(run.status)?run.status:'unknown');
  expect(result.runs.map(run=>run.status)).toEqual(normalized);
  const resultCard=article(message.id);await resultCard.scrollIntoViewIfNeeded();await expect(resultCard).toHaveAttribute('aria-label','Subagent notice');
  const collapsed=await resultCard.innerText();
  for(const run of test.runs){expect(collapsed).not.toContain(run.runId);expect(collapsed).not.toContain(run.sessionValue);await expect(resultCard.getByRole('listitem',{name:'Result for '+run.agent,exact:true})).toBeVisible()}
  if(test.key==='completed'){expect(result.status).toBe('completed');expect(result.runs[0].summary).toBe('fixture-completed fixture result preview.');await expect(resultCard.getByText(/^Status when reported:\s*Completed$/).first()).toBeVisible()}
  if(test.key==='failed'){expect(result.status).toBe('failed');await expect(resultCard.getByText(/^Status when reported:\s*Failed$/).first()).toBeVisible();await expect(resultCard.getByText('Completed',{exact:true})).toHaveCount(0)}
  if(test.key==='review'){expect(result.status).toBe('completed');expect(result.has_issues).toBe(true);expect(result.runs[0].has_issues).toBe(true);await expect(resultCard.getByText(/^Status when reported:\s*Needs review$/).first()).toBeVisible();await expect(resultCard).toContainText('A fixture review remains unresolved.')}
  if(test.key==='mixed'){expect(result.status).toBe('mixed');expect(test.raw).toContain('Background tasks completed (2)');await expect(resultCard).toContainText('Mixed results');await expect(resultCard.getByRole('listitem',{name:'Result for fixture-group-failed',exact:true})).toContainText('Failed')}
  if(test.key==='edges'){expect(result.status).not.toBe('completed');for(const [agent,label] of [['fixture-stopped','Stopped'],['fixture-paused','Paused'],['fixture-partial','Partial'],['fixture-unknown','Unknown']])await expect(resultCard.getByRole('listitem',{name:'Result for '+agent,exact:true})).toContainText(label)}
  await resultCard.getByLabel('Subagent notice details',{exact:true}).click();await expect(resultCard.locator('pre')).toBeVisible();expect(await resultCard.locator('pre').innerText()).toBe(test.raw);
  await resultCard.getByRole('button',{name:'Copy response',exact:true}).click();expect(await page.evaluate(()=>navigator.clipboard.readText())).toBe(test.raw);
  await resultCard.getByLabel('Subagent notice details',{exact:true}).click();
 }
 const completedResult=completionMessages.get('completed'),failedResult=completionMessages.get('failed'),mixedResult=completionMessages.get('mixed'),reviewResult=completionMessages.get('review'),edgeResult=completionMessages.get('edges');
 for(const width of [320,390,1280]){
  await page.setViewportSize({width,height:844});
  for(const [key,message] of [['completed',completedResult],['failed',failedResult],['mixed',mixedResult],['review',reviewResult],['edges',edgeResult]]){
   const resultCard=article(message.id);await resultCard.scrollIntoViewIfNeeded();expect(await page.evaluate(()=>document.documentElement.scrollWidth>innerWidth)).toBe(false);
   await resultCard.screenshot({path:join(outputDir,`result-${key}-closeup-${width}.png`)});
  }
 }
 await page.setViewportSize({width:390,height:844});
 const failedCard=article(failedResult.id),resultView=failedCard.getByRole('button',{name:'View subagents',exact:true}),beforeResultView=posts.length;
 await resultView.click();await expect(drawer).toBeVisible();await expect(drawer.getByRole('article',{name:'Subagent fixture-worker',exact:true})).toBeVisible();expect(posts.length).toBe(beforeResultView);
 await page.getByRole('button',{name:'Close subagent activity',exact:true}).click();await expect(resultView).toBeFocused();
 await page.reload();await page.getByRole('button',{name:/^Pi chat live e2e/}).click();
 await article(completedResult.id).scrollIntoViewIfNeeded();await expect(article(completedResult.id)).toHaveAttribute('aria-label','Subagent notice');expect(await article(completedResult.id).innerText()).not.toContain(completionCases.find(test=>test.key==='completed').runs[0].runId);
 const unknownResult=completionMessages.get('unknown-type');await article(unknownResult.id).scrollIntoViewIfNeeded();await expect(article(unknownResult.id).getByRole('button',{name:'View subagents',exact:true})).toHaveCount(0);
 const completionQuote='Quoted completion example only:\n\n'+completionCases.find(test=>test.key==='completed').raw;
 await submit(completionQuote);
 await expect.poll(async()=>{const messages=(await snapshot()).messages;return messages.some(message=>message.role==='user'&&message.text===completionQuote)&&messages.some(message=>message.role==='assistant'&&message.text.startsWith('ECHO: Quoted completion example only:')&&!message.streaming)},{timeout:30000}).toBe(true);await idle();
 const quoteMessages=(await snapshot()).messages.filter(message=>message.text===completionQuote||message.text.startsWith('ECHO: Quoted completion example only:'));
 expect(quoteMessages).toHaveLength(2);for(const message of quoteMessages){expect(message.subagent_notice).toBeUndefined();await expect(article(message.id).getByRole('button',{name:'View subagents',exact:true})).toHaveCount(0)}
 expect((await snapshot()).messages.some(message=>message.text.includes('HIDDEN_COMPLETION_SENTINEL'))).toBe(false);
 progress('NOTICES: real completion formatters preserve completed/failed/mixed and review blockers; stopped/paused/partial/unknown never inherit false success; quiet/quoted cases stay plain');
 // Real Pi custom-message path, preserving source markdown and fixed-width output.
 await submit('/e2e-table-output');
 await expect.poll(async()=> (await snapshot()).messages.some(message=>message.text.startsWith('Table fixture\n'))).toBe(true);await idle();
 const tableRaw=readFileSync(controlPath+'.tables.txt','utf8'),tableMessage=(await snapshot()).messages.find(message=>message.text===tableRaw),tableCard=article(tableMessage.id);
 expect(tableMessage.subagent_notice).toBeUndefined();await tableCard.scrollIntoViewIfNeeded();
 await expect(tableCard.getByRole('table')).toHaveCount(2);
 const actualArtifactLink=tableCard.locator('a').filter({hasText:'Full artifact'});await expect(actualArtifactLink).toHaveAttribute('href',actualLink);await expect(actualArtifactLink).toHaveAttribute('rel',/noopener/);
 for(const header of ['Key','Command','Notes','Worker','Model','Long code','Result'])await expect(tableCard.getByRole('columnheader',{name:header,exact:true})).toBeVisible();
 await expect(tableCard.locator('strong',{hasText:'Bold task'})).toBeVisible();await expect(tableCard.locator('code',{hasText:/^git status$/})).toBeVisible();
 await expect(tableCard.getByRole('cell',{name:'left | right',exact:true})).toBeVisible();
 const pres=await tableCard.locator('pre').allTextContents();
 expect(pres.some(text=>text.includes('| FENCED  | ONLY |\n| ------- | ---- |\n| keep  2 |  9   |'))).toBe(true);
 expect(pres.some(text=>text.includes('+--------------+--------+\n| ASCII_LEFT   |    7   |'))).toBe(true);
 const ascii=tableCard.getByLabel('Plain text table',{exact:true});await expect(ascii).toBeVisible();expect(await ascii.evaluate(el=>getComputedStyle(el).whiteSpace)).toBe('pre');
 for(const width of [320,390,1280]){
  await page.setViewportSize({width,height:844});await tableCard.scrollIntoViewIfNeeded();
  expect(await page.evaluate(()=>document.documentElement.scrollWidth>innerWidth)).toBe(false);
  const scroll=await tableCard.getByRole('table').nth(1).evaluate(table=>{for(let el=table.parentElement;el&&!el.hasAttribute('data-message-id');el=el.parentElement){if(['auto','scroll'].includes(getComputedStyle(el).overflowX))return {client:el.clientWidth,scroll:el.scrollWidth}}return null});
  expect(scroll).not.toBeNull();expect(scroll.scroll).toBeGreaterThan(scroll.client);
  await tableCard.getByRole('table').first().scrollIntoViewIfNeeded();await tableCard.getByRole('region',{name:'Table',exact:true}).first().screenshot({path:join(outputDir,`table-semantic-closeup-${width}.png`)});
  await tableCard.getByRole('region',{name:'Table',exact:true}).nth(1).screenshot({path:join(outputDir,`table-wide-closeup-${width}.png`)});
  await ascii.screenshot({path:join(outputDir,`table-ascii-closeup-${width}.png`)});
  await tableCard.screenshot({path:join(outputDir,`tables-closeup-${width}.png`)});await page.screenshot({path:join(outputDir,`tables-${width}.png`)});
 }
 await page.setViewportSize({width:390,height:844});
 await tableCard.getByRole('button',{name:'Copy response',exact:true}).click();expect(await page.evaluate(()=>navigator.clipboard.readText())).toBe(tableRaw);
 progress('TABLES: semantic GFM headers/cells, inline formatting and escaped pipes; local horizontal scroll at 320/390/1280; fenced/ASCII whitespace plus exact raw copy preserved');
 await submit('/e2e-seed-history');
 await expect.poll(async()=> (await snapshot()).history_has_more).toBe(true);
 await expect.poll(async()=> (await snapshot()).messages.some(message=>message.role==='assistant'&&message.text.startsWith('ECHO: seeded history ready')&&!message.streaming),{timeout:20000}).toBe(true);await idle();
 expect((await snapshot()).messages.some(message=>message.id===notice.id)).toBe(false);
 await page.getByRole('button',{name:'Load earlier messages',exact:true}).click();await card.scrollIntoViewIfNeeded();
 await expect(card).toHaveAttribute('aria-label','Subagent notice');expect(await card.innerText()).not.toContain(runId);
 await card.getByRole('button',{name:'Copy response',exact:true}).click();expect(await page.evaluate(()=>navigator.clipboard.readText())).toBe(raw);
 await card.screenshot({path:join(outputDir,'older-notice-closeup.png')});
 await article(completedResult.id).scrollIntoViewIfNeeded();await expect(article(completedResult.id)).toHaveAttribute('aria-label','Subagent notice');
 await article(completedResult.id).getByRole('button',{name:'Copy response',exact:true}).click();expect(await page.evaluate(()=>navigator.clipboard.readText())).toBe(completionCases.find(test=>test.key==='completed').raw);
 await article(completedResult.id).screenshot({path:join(outputDir,'older-completion-closeup.png')});
 const rpc=readFileSync(controlPath+'.rpc.jsonl','utf8').trim().split('\n').filter(Boolean).map(line=>JSON.parse(line));
 expect(rpc.every(row=>['ping','status'].includes(row.method))).toBe(true);expect(rpc.some(row=>row.execute)).toBe(false);
 expect(errors).toEqual([]);
 writeFileSync(join(outputDir,'producer-proof.json'),JSON.stringify({producer:'pi-subagents/src/extension/control-notices.js',source:'async',triggerTurn:false,raw_characters:raw.length,read_only_rpc_methods:[...new Set(rpc.map(row=>row.method))],messages_added_by_notice:1,completion_formatters:['formatSingleCompletion','formatGroupedCompletion'],completion_cases:completionCases.map(test=>({key:test.key,display:test.display,statuses:test.runs.map(run=>run.status)}))},null,2));
 progress('NOTICES: reload and older-history card/copy preserved; only read-only public RPC, no automatic interruption or child/model control');
 await context.close();
}catch(error){if(page){await page.screenshot({path:join(outputDir,'failure.png')}).catch(()=>{});console.error((await page.locator('body').innerText()).slice(-7000))}throw error}
finally{await browser.close()}
