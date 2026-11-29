// A real pi-subagents public RPC bridge over Pi's in-process event bus.
// Its read-only state is deterministic; no child process/provider is started.
import { readFileSync, writeFileSync, appendFileSync } from 'node:fs';
import { pathToFileURL } from 'node:url';
import { Type } from 'typebox';
const pause=(ms:number)=>new Promise(resolve=>setTimeout(resolve,ms));
export default async function(pi:any){
 const modulePath=process.env.DEVX_PI_SUBAGENTS_RPC_MODULE;
 const controlPath=process.env.DEVX_PI_SUBAGENTS_CONTROL;
 if(!modulePath||!controlPath)throw new Error('Subagent fixture requires private control and installed RPC module');
 const {registerSubagentRpcBridge}=await import(pathToFileURL(modulePath).href);
 const {handleSubagentControlNotice}=await import(new URL('./control-notices.js',pathToFileURL(modulePath)).href);
 const {formatSingleCompletion,formatGroupedCompletion}=await import(new URL('../runs/background/notify.js',pathToFileURL(modulePath)).href);
 let context:any=null,originalSession:string|undefined,control:any={};
 try{originalSession=JSON.parse(readFileSync(controlPath+'.owner.json','utf8')).session}catch{}
 const state:any={baseCwd:process.cwd(),currentSessionId:null,statusProjectionSessionId:null,asyncJobs:new Map(),fleetJobs:new Map(),foregroundControls:new Map(),lastForegroundControlId:null,activeAsyncCapacity:{used:0,limit:8}};
 const tracePath=controlPath+'.rpc.jsonl';
 function readControl(){try{return JSON.parse(readFileSync(controlPath,'utf8'))}catch{return {}}}
 function refresh(){
  control=readControl();if(!context)return;
  const current=context.sessionManager.getSessionFile()??context.sessionManager.getSessionId();
  const owner=control.mode==='wrong-parent'?'/isolated/foreign-parent-session.jsonl':current;
  state.currentSessionId=owner;state.statusProjectionSessionId=owner;
  state.asyncJobs.clear();state.fleetJobs.clear();
  for(const [index,item] of (control.jobs||[]).entries()){
   const sessionId=item.owner==='foreign'?'/isolated/foreign-parent-session.jsonl':item.owner==='current'?owner:originalSession;
   const time=Date.now();
   const job={asyncId:item.id||'fixture-job-'+index,asyncDir:'/nonexistent/isolated-subagent-fixture',sessionId,status:item.status||'running',mode:'single',agents:[item.agent||'fixture-reviewer'],startedAt:time-2000,updatedAt:time,activityState:item.activity||'working',currentTool:item.currentTool||'read',description:item.task||'Isolated fixture background task',steps:[{index:0,agent:item.agent||'fixture-reviewer',status:item.status||'running',model:'devx-faux/faux-child',startedAt:time-2000,lastActivityAt:time,activityState:item.activity||'working',currentTool:item.currentTool||'read',progressText:item.progress||'Reviewing isolated fixture files',progressUpdatedAt:time}]};
   state.asyncJobs.set(job.asyncId,job);
  }
 }
 const events={
  on(name:string,handler:any){return pi.events.on(name,(request:any)=>{
   if(name==='subagents:rpc:v1:request'){
    refresh();appendFileSync(tracePath,JSON.stringify({method:request?.method,requestId:request?.requestId,sessionId:context?.sessionManager.getSessionId()})+'\n');
    if(control.mode==='unavailable'||(control.mode==='drop-status'&&request.method==='status'))return;
   }
   return handler(request);
  })},
  emit(name:string,data:any){return pi.events.emit(name,data)},
 };
 const rpc=registerSubagentRpcBridge({events,getContext:()=>{
  if(!context)return null;
  if(control.mode==='wrong-parent')return {...context,sessionManager:new Proxy(context.sessionManager,{get(target,key){if(key==='getSessionId')return()=> 'different-parent-session';if(key==='getSessionFile')return()=> '/isolated/foreign-parent-session.jsonl';const value=Reflect.get(target,key);return typeof value==='function'?value.bind(target):value}})};
  return context;
 },state,execute:async(_id:string,params:any)=>{appendFileSync(tracePath,JSON.stringify({execute:params?.action})+'\n');throw new Error('Read-only fixture never executes child commands')}});
 pi.on('session_start',(_event:any,ctx:any)=>{context=ctx;originalSession??=ctx.sessionManager.getSessionFile()??ctx.sessionManager.getSessionId();writeFileSync(controlPath+'.owner.json',JSON.stringify({session:originalSession}),{mode:0o600});refresh();rpc.emitReady(ctx)});
 const timer=setInterval(()=>{const previous=JSON.stringify(control);refresh();if(JSON.stringify(control)!==previous){pi.events.emit('subagent:jobs-changed',{sessionId:context?.sessionManager.getSessionId()});rpc.emitReady()}},100);timer.unref?.();
 pi.on('session_shutdown',()=>{clearInterval(timer);rpc.dispose()});
 try{readFileSync(tracePath)}catch{writeFileSync(tracePath,'',{mode:0o600})}
 const controlEvent={type:'needs_attention',to:'needs_attention',ts:Date.now(),agent:'fixture-worker',index:0,runId:'7ad2868b-2356-4387-a537-b79c5a4f4271',message:'Bash command is still active in the isolated fixture',reason:'tool_open_threshold',currentTool:'bash',toolCallId:'fixture-bash-call',hasCommandController:true,currentToolDurationMs:240000,elapsedMs:300000,turns:4,tokens:1234,toolCount:7,workflowKey:'verify-fixture'};
 const visibleControlNotices=new Set();
 const fixtureProducer={sendMessage:(message:any)=>{writeFileSync(controlPath+'.notice.txt',String(message.content),{mode:0o600});return pi.sendMessage(message,{triggerTurn:false})}};
 pi.registerCommand('e2e-control-notice',{description:'Emit a real package control notice without a model turn',handler:()=>{
  handleSubagentControlNotice({pi:fixtureProducer,state,visibleControlNotices,details:{event:controlEvent,source:'async',childIntercomTarget:'fixture-control-target'}});
 }});
 pi.registerCommand('e2e-unknown-notice',{description:'Emit an unsupported notice type for plain-text fallback',handler:()=>{
  const raw=readFileSync(controlPath+'.notice.txt','utf8');
  pi.sendMessage({customType:'unrecognized_control_notice',content:raw,display:true,details:{event:controlEvent,source:'async',noticeText:raw}},{triggerTurn:false});
 }});
 pi.registerCommand('e2e-completion-notices',{description:'Emit actual package completion formats without model wakes',handler:()=>{
  const detail=(agent:string,status:string,index:number)=>({agent,status,source:'foreground',runId:'8c39cc5c-070e-4d2c-8b1a-'+String(index).padStart(12,'0'),taskInfo:' — inspect fixture output',resultPreview:agent+' fixture result preview.',durationMs:12500,asyncDir:'/private/isolated-fixture/async/'+agent,sessionLabel:'Session',sessionValue:'/private/isolated-fixture/'+agent+'.jsonl'});
  const cases:any[]=[
   {key:'completed',details:[detail('fixture-completed','completed',1)],display:true},
   {key:'failed',details:[detail('fixture-failed','failed',2)],display:true},
   {key:'review',details:[{...detail('fixture-review','completed',11),watchdogBlockers:[{agent:'fixture-auditor',summary:'A fixture review remains unresolved.',addressed:false,stalemate:false}]}],display:true},
   {key:'mixed',details:[detail('fixture-group-completed','completed',3),detail('fixture-group-failed','failed',4)],display:true},
   // Defensive future/partial states must never inherit the formatter's generic completed group heading.
   {key:'edges',details:[detail('fixture-stopped','stopped',5),detail('fixture-paused','paused',6),detail('fixture-partial','partial',7),detail('fixture-unknown','future_terminal_status',8)],display:true},
   {key:'hidden',details:[{...detail('fixture-hidden','completed',9),source:'async',resultPreview:'HIDDEN_COMPLETION_SENTINEL'}],display:false},
   {key:'unknown-type',details:[detail('fixture-unknown-type','completed',10)],display:true,customType:'unrecognized-subagent-notify'},
  ];
  const evidence=cases.map(test=>{
   const raw=test.details.length===1?formatSingleCompletion(test.details[0]):formatGroupedCompletion(test.details);
   // Match notifyRunDetails: resultPreview is content, never duplicated in public details.runs.
   const runs=test.details.map(({resultPreview,...run}:any)=>run);
   pi.sendMessage({customType:test.customType||'subagent-notify',content:raw,display:test.display,details:{runs}},{triggerTurn:false});
   return {key:test.key,raw,runs,display:test.display,customType:test.customType||'subagent-notify'};
  });
  writeFileSync(controlPath+'.completions.json',JSON.stringify(evidence),{mode:0o600});
 }});
 pi.registerCommand('e2e-table-output',{description:'Emit deterministic Markdown table and whitespace fixtures without a model turn',handler:()=>{
  const raw=[
   'Table fixture', '',
   '| Key | Command | Notes |','| :--- | :---: | ---: |','| **Bold task** | `git status` | left \\| right |','| Normal task | `go test` | done |','',
   '| Worker | Model | Long code | Result |','| --- | --- | --- | --- |','| fixture-worker | fixture-model | `'+ 'very_long_code_identifier_'.repeat(12) +'` | complete |','',
   '```text','| FENCED  | ONLY |','| ------- | ---- |','| keep  2 |  9   |','```','',
   '+--------------+--------+','| ASCII_LEFT   |    7   |','+--------------+--------+','| keep  spaces |   42   |','+--------------+--------+',
   '', 'Artifact link: [Full artifact](https://agentlibrary.croutonhq.com/#/p/prj_xt-szoeM56qMFJph/a/art_AKbzFSEGZErf9lzJ)',
  ].join('\n');
  writeFileSync(controlPath+'.tables.txt',raw,{mode:0o600});
  pi.sendMessage({customType:'fixture-markdown',content:raw,display:true},{triggerTurn:false});
 }});
 pi.registerTool({name:'subagent',label:'Fixture subagent',description:'Deterministic foreground child progress without launching a child provider.',parameters:Type.Object({task:Type.String()}),
  async execute(_id:string,params:any,signal:AbortSignal,onUpdate:any){
   const runId='foreground-fixture';let previous='';
   while(!signal.aborted){
    refresh();const stage=control.foregroundStage||'pending';
    const status=stage==='pending'?'pending':stage==='completed'?'completed':stage==='failed'?'failed':'running';
    const progress={index:0,agent:'fixture-foreground',task:params.task,status,progressText:'FOREGROUND_PROGRESS_'+stage,activityState:stage==='needs_input'?'needs_attention':'working',currentTool:'read',lastActivityAt:Date.now(),recentTools:[],recentOutput:[],toolCount:1,tokens:12};
    const result={index:0,agent:'fixture-foreground',task:params.task,exitCode:stage==='failed'?1:0,model:'devx-faux/faux-child',usage:{input:1,output:1,totalTokens:2},progress,...(stage==='failed'?{error:'Isolated child failure'}:{}),...(stage==='cancelled'?{stopped:true,exitCode:1}:{})};
    const details={mode:'single',runId,results:[result],progress:[progress]};
    if(stage!==previous){onUpdate?.({content:[{type:'text',text:'Foreground fixture '+stage}],details});previous=stage}
    if(['completed','failed','cancelled'].includes(stage))return {content:[{type:'text',text:'Foreground fixture finished '+stage}],details};
    await pause(100);
   }
   throw new Error('Foreground fixture stopped');
  },
 });
}
