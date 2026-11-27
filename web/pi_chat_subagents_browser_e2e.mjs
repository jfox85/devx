// Actual public pi-subagents RPC projection and actual Pi tool progress.
import { chromium, expect } from './app/node_modules/@playwright/test/index.mjs';
import { readFileSync, writeFileSync, renameSync, mkdirSync, appendFileSync } from 'node:fs';
import { join } from 'node:path';
const [baseURL,outputDir]=process.argv.slice(2);
const fixture=process.env.DEVX_PI_CHAT_SUBAGENTS_TEST_ROOT;
if(!fixture?.startsWith('/tmp/dxpc-e2e-'))throw new Error('Private subagent fixture is required');
const controlPath=join(fixture,'subagents-control.json');
const setControl=patch=>{const previous=JSON.parse(readFileSync(controlPath,'utf8'));writeFileSync(controlPath+'.next',JSON.stringify({...previous,...patch}),{mode:0o600});renameSync(controlPath+'.next',controlPath)};
mkdirSync(outputDir,{recursive:true});writeFileSync(join(outputDir,'progress.log'),'');
const progress=message=>{console.log(message);appendFileSync(join(outputDir,'progress.log'),message+'\n')};
const browser=await chromium.launch();let page;
try{
 const context=await browser.newContext({viewport:{width:390,height:844},isMobile:true,hasTouch:true,serviceWorkers:'block',extraHTTPHeaders:{Authorization:'Bearer e2e-private-token'}});
 await context.addInitScript(()=>localStorage.setItem('devx_authed','1'));
 page=await context.newPage();page.setDefaultTimeout(15000);
 const errors=[],posts=[];page.on('pageerror',error=>errors.push(error.message));
 page.on('request',request=>{if(request.method()==='POST'&&request.url().includes('/api/pi-chat/commands'))posts.push(request.postDataJSON())});
 const snapshot=async()=>{const response=await context.request.get(baseURL+'/api/pi-chat?name=pi-chat-e2e&window=0');expect(response.status()).toBe(200);return (await response.json()).snapshot};
 const items=async()=> (await snapshot())?.subagents?.items||[];
 const userCount=state=>state.messages.filter(message=>message.role==='user').length;
 const live=()=>expect.poll(async()=> (await snapshot())?.subagents?.state,{timeout:20000}).toBe('live');
 await page.goto(baseURL);await page.getByRole('button',{name:/^Pi chat live e2e/}).click();
 const composer=page.getByRole('combobox',{name:'Message Pi',exact:true});await expect(composer).toBeVisible();
 await expect.poll(async()=> (await snapshot()).subagents?.state,{timeout:20000}).toBe('unavailable');
 const before=await snapshot();setControl({mode:'live'});await live();
 expect(userCount(await snapshot())).toBe(userCount(before));expect(posts).toHaveLength(0);
 progress('SUBAGENTS: installed public RPC transitions unavailable to live without parent input');
 // Real Pi tool execution produces partial details. This is not a snapshot
 // mock: the provider requests a tool and Pi emits tool_execution_update.
 await composer.fill('SUBAGENT_E2E_FOREGROUND deterministic fixture');await page.getByRole('button',{name:'Send',exact:true}).click();
 await expect.poll(async()=> (await items()).find(item=>item.agent==='fixture-foreground')?.status).toBe('queued');
 const pending=(await items()).find(item=>item.agent==='fixture-foreground');
 await page.getByRole('button',{name:'Subagents',exact:true}).click();
 const drawer=page.getByRole('dialog',{name:'Subagent activity',exact:true});await expect(drawer).toBeVisible();
 const foreground=drawer.getByRole('article',{name:'Subagent fixture-foreground',exact:true});await expect(foreground).toContainText(/pending|queued/i);
 setControl({foregroundStage:'running'});
 await expect.poll(async()=> (await items()).find(item=>item.id===pending.id)?.status).toBe('running');
 await expect(foreground).toContainText('FOREGROUND_PROGRESS_running');
 await expect(drawer.locator('header')).toContainText('1 active');
 await page.getByRole('button',{name:'Close subagent activity',exact:true}).click();
 await expect(page.getByRole('button',{name:'Subagents',exact:true})).toContainText('1 active');
 await page.screenshot({path:join(outputDir,'foreground-summary-mobile.png')});
 await page.getByRole('button',{name:'Subagents',exact:true}).click();
 await foreground.getByLabel('Details for fixture-foreground',{exact:true}).click();
 await expect(foreground).toContainText('Inspect the isolated foreground fixture');
 await expect(foreground).toContainText('devx-faux/faux-child');
 await page.screenshot({path:join(outputDir,'foreground-running-mobile.png')});
 setControl({foregroundStage:'needs_input'});
 await expect.poll(async()=> (await items()).find(item=>item.id===pending.id)?.activity).toBe('needs_attention');
 expect((await items()).find(item=>item.id===pending.id).status).toBe('running');
 await expect(foreground).toContainText(/needs attention/i);
 setControl({foregroundStage:'completed'});
 await expect.poll(async()=> (await items()).find(item=>item.id===pending.id)?.status,{timeout:20000}).toBe('completed');
 await expect.poll(async()=> (await snapshot()).state).toBe('idle');
 await expect(foreground).toContainText('Completed');
 await page.screenshot({path:join(outputDir,'foreground-completed-mobile.png')});
 progress('SUBAGENTS: actual foreground tool partial progress queued/running/needs-attention/completed keeps stable child identity');
 // Public library builds the actual fleet+async snapshot from its live state.
 // Parent remains idle as background activity changes through terminal states.
 const backgroundJobs=[
  {id:'pending-bg',agent:'pending-reviewer',status:'queued',progress:'Awaiting an isolated review slot'},
  {id:'running-bg',agent:'running-reviewer',status:'running',progress:'Inspecting deterministic background changes'},
  {id:'input-bg',agent:'question-reviewer',status:'running',activity:'needs_attention',progress:'Needs a fixture decision'},
  {id:'complete-bg',agent:'completed-reviewer',status:'complete',progress:'Review complete'},
  {id:'failed-bg',agent:'failed-reviewer',status:'failed',progress:'Isolated fixture failure'},
  {id:'cancelled-bg',agent:'cancelled-reviewer',status:'stopped',progress:'Stopped in the fixture'},
  {id:'foreign-bg',agent:'FOREIGN_PARENT_SECRET',status:'running',owner:'foreign',progress:'Must never cross session ownership'},
 ];
 const idleBefore=await snapshot(),postsBefore=posts.length;
 setControl({jobs:backgroundJobs});
 for(const [agent,status] of [['pending-reviewer','queued'],['running-reviewer','running'],['question-reviewer','running'],['completed-reviewer','completed'],['failed-reviewer','failed'],['cancelled-reviewer','stopped']]){
  await expect.poll(async()=> (await items()).some(item=>item.agent===agent&&item.status===status),{timeout:20000}).toBe(true);
 }
 for(const job of backgroundJobs.filter(job=>job.owner!=='foreign'))expect((await items()).filter(item=>item.agent===job.agent)).toHaveLength(1);
 await expect.poll(async()=> (await snapshot()).subagents.active_count).toBe(3);
 expect((await items()).some(item=>item.agent==='FOREIGN_PARENT_SECRET')).toBe(false);
 expect((await items()).some(item=>item.agent==='question-reviewer'&&item.activity==='needs_attention')).toBe(true);
 expect(new Set((await items()).map(item=>item.id)).size).toBe((await items()).length);
 await expect(drawer.getByRole('article',{name:'Subagent running-reviewer',exact:true}).filter({hasText:'Inspecting deterministic background changes'}).first()).toContainText('Inspecting deterministic background changes');
 for(const width of [390,1280]){
  await page.setViewportSize({width,height:844});expect(await page.evaluate(()=>document.documentElement.scrollWidth>innerWidth)).toBe(false);
  await page.screenshot({path:join(outputDir,`background-${width}.png`)});
 }
 await page.setViewportSize({width:390,height:844});
 await page.getByRole('button',{name:'Close subagent activity',exact:true}).click();
 await expect(page.getByRole('button',{name:'Subagents',exact:true})).toBeFocused();
 await expect(page.getByRole('button',{name:'Subagents',exact:true})).toContainText('3 active');
 await page.screenshot({path:join(outputDir,'closed-summary-mobile.png')});
 await page.reload();await page.getByRole('button',{name:/^Pi chat live e2e/}).click();await live();
 await page.getByRole('button',{name:'Subagents',exact:true}).click();await expect(drawer).toBeVisible();
 await expect(drawer.getByRole('article',{name:'Subagent failed-reviewer',exact:true}).first()).toContainText(/failed/i);
 expect((await snapshot()).state).toBe('idle');expect(userCount(await snapshot())).toBe(userCount(idleBefore));expect(posts.length).toBe(postsBefore);
 progress('SUBAGENTS: real public RPC background queued/running/needs-attention/completed/failed/stopped updates and reload while parent idle; foreign parent excluded');
 setControl({jobs:backgroundJobs.map(job=>job.id==='running-bg'?{...job,status:'complete',progress:'Background finished after parent settled'}:job)});
 await expect.poll(async()=> (await items()).some(item=>item.agent==='running-reviewer'&&item.status==='completed')).toBe(true);
 setControl({mode:'drop-status'});
 await expect.poll(async()=> (await snapshot()).subagents?.state,{timeout:25000}).toBe('stale');
 await expect(drawer.getByText('Subagent status is delayed. Showing last known activity.',{exact:true})).toBeVisible();
 await page.screenshot({path:join(outputDir,'stale-mobile.png')});
 expect((await items()).some(item=>item.agent==='FOREIGN_PARENT_SECRET')).toBe(false);
 setControl({mode:'wrong-parent',jobs:[{id:'wrong-owner',agent:'WRONG_PARENT_SECRET',status:'running',owner:'foreign'}]});
 await expect.poll(async()=> (await snapshot()).subagents?.error,{timeout:20000}).toMatch(/different Pi session/i);
 expect((await snapshot()).subagents.state).not.toBe('live');
 expect((await items()).some(item=>item.agent==='WRONG_PARENT_SECRET')).toBe(false);
 progress('SUBAGENTS: status timeout marks stale; wrong-parent public ping rejected with no foreign rows');
 setControl({mode:'live',jobs:backgroundJobs});await live();
 await page.getByRole('button',{name:'Close subagent activity',exact:true}).click();
 await composer.fill('/new');await page.getByRole('button',{name:'Send',exact:true}).click();
 await expect.poll(async()=> {const state=await snapshot();return !!state?.session_id&&state.session_id!==idleBefore.session_id},{timeout:20000}).toBe(true);
 await expect(page.getByText('Started a new conversation',{exact:true})).toBeVisible();
 await live();
 expect((await items()).some(item=>/reviewer|fixture-foreground|PARENT_SECRET/.test(item.agent))).toBe(false);
 setControl({jobs:[...backgroundJobs,{id:'new-current',agent:'new-session-reviewer',status:'running',owner:'current',progress:'Only current parent work'}]});
 await expect.poll(async()=> (await items()).some(item=>item.agent==='new-session-reviewer')).toBe(true);
 expect((await items()).some(item=>item.agent==='running-reviewer'||/PARENT_SECRET/.test(item.agent))).toBe(false);
 await page.getByRole('button',{name:'Subagents',exact:true}).click();
 await expect(drawer.getByRole('article',{name:'Subagent new-session-reviewer',exact:true})).toBeVisible();
 await expect(drawer.getByRole('article',{name:'Subagent running-reviewer',exact:true})).toHaveCount(0);
 await page.screenshot({path:join(outputDir,'current-session-mobile.png')});
 const rpc=readFileSync(controlPath+'.rpc.jsonl','utf8').trim().split('\n').filter(Boolean).map(line=>JSON.parse(line));
 expect(rpc.length).toBeGreaterThan(0);expect(rpc.filter(row=>row.execute)).toEqual([]);
 expect(rpc.every(row=>['ping','status'].includes(row.method))).toBe(true);
 writeFileSync(join(outputDir,'rpc-methods.json'),JSON.stringify({methods:[...new Set(rpc.map(row=>row.method))],requests:rpc.length,parent_session:(await snapshot()).session_id},null,2));
 expect(errors).toEqual([]);
 progress('SUBAGENTS: stale/foreign-session fencing and real /new clear old ownership; only public ping/status, zero child/control RPC execution');
 await context.close();
}catch(error){if(page){await page.screenshot({path:join(outputDir,'failure.png')}).catch(()=>{});console.error((await page.locator('body').innerText()).slice(-7000))}throw error}
finally{await browser.close()}
