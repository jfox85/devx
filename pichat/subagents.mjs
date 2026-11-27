// Read-only public pi-subagents projections. No package imports, filesystem
// discovery, child transcript reads, model calls, or control methods.
const saActive=new Set(['running','queued']);
const saModes=new Set(['single','parallel','chain','workflow']);
function saText(value,max=256){return typeof value==='string'?value.replace(/\x1b\[[0-?]*[ -/]*[@-~]/g,'').replace(/[\x00-\x08\x0b\x0c\x0e-\x1f\x7f]/g,'').slice(0,max):undefined;}
function saStatus(value){return ({pending:'queued',queued:'queued',running:'running',complete:'completed',completed:'completed',failed:'failed',partial:'partial',paused:'paused',stopped:'stopped',rejected:'rejected',detached:'unknown'})[value]??'unknown';}
function saDate(value){if(typeof value!=='number'||!Number.isFinite(value)||value<=0)return undefined;const date=new Date(value);return Number.isFinite(date.getTime())?date.toISOString():undefined;}
function saCount(value){return Number.isSafeInteger(value)&&value>=0?Math.min(value,1000000):0;}
function saTrim(map,max=128){while(map.size>max)map.delete(map.keys().next().value);}

export class SubagentObserver {
  constructor(pi,{getContext,onChange=()=>{},randomId,timeoutMs=1000,coalesceMs=250}={}){
    this.pi=pi;this.getContext=getContext;this.onChange=onChange;this.randomId=randomId;
    this.timeoutMs=timeoutMs;this.coalesceMs=coalesceMs;this.disposed=false;this.generation=0;
    this.subscriptions=new Map();this.pending=new Map();this.foreground=new Map();this.history=new Map();this.notices=new Map();this.tools=new Map();this.toolRuns=new Map();this.ids=new Map();this.nextId=0;
    this.rpcRows=[];this.fleetRows=[];this.fleetCount=null;this.publicOmitted=0;this.rpcState='unavailable';this.rpcAvailable=false;this.lastRead=0;
    this.lastSnapshot='';
  }
  valid(generation=this.generation){return !this.disposed&&generation===this.generation&&this.getContext?.()?.sessionManager?.getSessionId?.()===this.sessionId;}
  id(key){if(!this.ids.has(key)){this.ids.set(key,`subagent-${++this.nextId}`);saTrim(this.ids,512);}return this.ids.get(key);}
  row(key,raw,source,status){
    const agent=saText(raw.agent,128)||'Subagent';
    return {key,dto:{id:this.id(key),agent,status:saStatus(status),source,
      ...(saText(raw.task??raw.goal,1024)?{task:saText(raw.task??raw.goal,1024)}:{}),
      ...(saText(raw.activityState??raw.activity?.state,64)?{activity:saText(raw.activityState??raw.activity?.state,64)}:{}),
      ...(saText(raw.currentTool??raw.activity?.currentTool,128)?{current_tool:saText(raw.currentTool??raw.activity?.currentTool,128)}:{}),
      ...(saText(raw.progressText,512)?{progress:saText(raw.progressText,512)}:{}),
      ...(saText(raw.model,128)?{model:saText(raw.model,128)}:{}),
      ...(saDate(raw.startedAt)?{started_at:saDate(raw.startedAt)}:{}),
      ...(saDate(raw.updatedAt??raw.progressUpdatedAt??raw.lastActivityAt??raw.activity?.lastActivityAt)?{updated_at:saDate(raw.updatedAt??raw.progressUpdatedAt??raw.lastActivityAt??raw.activity?.lastActivityAt)}:{})}};
  }
  snapshot(){
    if(this.sessionId&&this.getContext?.()?.sessionManager?.getSessionId?.()!==this.sessionId)return {available:false,state:'unavailable',items:[],active_count:0,omitted:0,error:'Pi conversation changed; reconnect to read subagent status'};
    const notices=[...this.notices.values()];
    const terminal=new Map(notices.filter(row=>!saActive.has(row.dto.status)&&row.dto.status!=='unknown').map(row=>[row.ownerRun,row]));
    const rpcRows=this.rpcRows.filter(row=>!(row.ownerKind==='subagent'&&saActive.has(row.dto.status)&&terminal.has(row.ownerRun)));
    const visibleNotices=notices.filter(notice=>!rpcRows.some(row=>row.ownerRun===notice.ownerRun&&!saActive.has(row.dto.status)&&row.dto.status!=='unknown'));
    const map=new Map([...this.history,...visibleNotices.map(row=>[row.key,row]),...this.foreground]);
    for(const row of rpcRows)map.set(row.key,row);
    let rows=[...map.values()],known=rows.filter(row=>saActive.has(row.dto.status)).length;
    if(!known&&this.fleetRows.length){for(const row of this.fleetRows)map.set(row.key,row);rows=[...map.values()];known=rows.filter(row=>saActive.has(row.dto.status)).length;}
    rows.sort((a,b)=>Number(saActive.has(b.dto.status))-Number(saActive.has(a.dto.status)));
    const foregroundActive=[...this.foreground.values()].filter(row=>saActive.has(row.dto.status)).length;
    const count=this.rpcAvailable&&this.fleetCount!==null?Math.max(this.fleetCount,foregroundActive):known;
    const omitted=Math.max(this.publicOmitted,this.fleetCount===null?0:Math.max(0,this.fleetCount-known))+Math.max(0,rows.length-64);
    const available=this.rpcAvailable||rows.length>0;
    const state=this.rpcState==='stale'?'stale':this.rpcAvailable||[...this.foreground.values()].some(row=>saActive.has(row.dto.status))?'live':'unavailable';
    return {available,state,items:rows.slice(0,64).map(row=>({...row.dto})),active_count:count,omitted,...(this.error?{error:this.error}:{})};
  }
  changed(){if(this.batching)return;const snapshot=this.snapshot(),encoded=JSON.stringify(snapshot);if(encoded!==this.lastSnapshot){this.lastSnapshot=encoded;this.onChange(snapshot);}}
  start(ctx){
    this.sessionId=ctx.sessionManager.getSessionId();
    const events=this.pi.events;
    if(typeof events?.on!=='function'||typeof events?.emit!=='function'||typeof this.randomId!=='function'){this.error='Live subagent status is unavailable in this Pi connection';this.changed();return;}
    this.hasRpc=true;
    this.subscriptions.set('ready',events.on('subagents:rpc:v1:ready',data=>{if(data?.version===1&&data.session?.sessionId===this.sessionId)this.schedule();}));
    this.refresh();
  }
  subscribe(events){
    for(const key of ['jobsChanged','asyncStarted','childStatus','asyncComplete','processTerminal']){
      const name=events?.[key];if(typeof name!=='string'||!/^subagent:[a-zA-Z0-9:_-]{1,100}$/.test(name)||this.subscriptions.has(name))continue;
      this.subscriptions.set(name,this.pi.events.on(name,()=>this.schedule()));
    }
  }
  rpc(method){
    if(!['ping','status'].includes(method))return Promise.reject(new Error('Only read-only subagent RPC is allowed'));
    const generation=this.generation,requestId=this.randomId();
    return new Promise((resolve,reject)=>{
      let unsubscribe;
      const finish=(error,data)=>{clearTimeout(timer);if(typeof unsubscribe==='function')unsubscribe();this.pending.delete(requestId);if(error)reject(error);else resolve(data);};
      const timer=setTimeout(()=>finish(new Error('Subagent status timed out')),this.timeoutMs);timer.unref?.();
      this.pending.set(requestId,()=>finish(new Error('Observer closed')));
      unsubscribe=this.pi.events.on(`subagents:rpc:v1:reply:${requestId}`,reply=>{
        if(!this.valid(generation)||reply?.version!==1||reply.requestId!==requestId||(reply.method!==undefined&&reply.method!==method))return;
        finish(reply.success===true?null:new Error('Subagent status is temporarily unavailable'),reply.data);
      });
      try{this.pi.events.emit('subagents:rpc:v1:request',{version:1,requestId,method,params:{},source:{extension:'devx-chat'}});}catch{finish(new Error('Subagent status is temporarily unavailable'));}
    });
  }
  schedule(){
    if(!this.hasRpc||!this.valid())return;this.dirty=true;
    if(this.inFlight||this.timer)return;
    this.timer=setTimeout(()=>{this.timer=null;this.refresh();},Math.max(0,this.coalesceMs-(Date.now()-this.lastRead)));this.timer.unref?.();
  }
  async refresh(){
    if(!this.hasRpc||!this.valid())return;if(this.inFlight){this.dirty=true;return;}
    this.inFlight=true;this.dirty=false;this.lastRead=Date.now();const generation=this.generation;
    try{
      const ping=await this.rpc('ping');
      if(!this.valid(generation))return;
      if(ping?.version!==1||ping.session?.sessionId!==this.sessionId)throw new Error('Subagent status belongs to a different Pi session');
      const fleet=ping.capabilities?.fleetStatus?.version===1,async=ping.capabilities?.asyncStatusSnapshot?.version===1;
      if(!fleet&&!async)throw new Error('This subagent extension does not expose structured live status');
      this.subscribe(ping.events);
      const data=await this.rpc('status');if(!this.valid(generation))return;
      this.applyStatus(data,{fleet,async});this.rpcAvailable=true;this.rpcState='live';this.error=undefined;this.changed();
    }catch(error){if(this.valid(generation)){this.rpcState=this.rpcAvailable?'stale':'unavailable';this.error=saText(error.message,180)||'Subagent status is unavailable';this.changed();}}
    finally{this.inFlight=false;if(this.dirty&&this.valid())this.schedule();}
  }
  applyStatus(data,capabilities){
    let supported=false;const next={rpcRows:[],fleetRows:[],fleetCount:null,publicOmitted:0};
    if(capabilities.fleet&&data?.fleet?.version===1&&Array.isArray(data.fleet.entries)&&Number.isSafeInteger(data.fleet.totalActive)&&data.fleet.totalActive>=0&&Number.isSafeInteger(data.fleet.omitted)&&data.fleet.omitted>=0){
      supported=true;next.fleetCount=saCount(data.fleet.totalActive);next.publicOmitted=saCount(data.fleet.omitted);
      next.fleetRows=data.fleet.entries.slice(0,64).filter(row=>typeof row?.key==='string'&&row.key.length<=256).map(row=>this.row('fleet:'+row.key,row,'fleet','running'));
    }
    if(capabilities.async&&data?.asyncSnapshot?.version===1&&data.asyncSnapshot.kind==='pi-subagents.async-status-snapshot'&&Array.isArray(data.asyncSnapshot.runs)){
      supported=true;const rows=[];let visited=0;
      const walk=(node,parent,depth)=>{
        if(++visited>256||depth>6||!node||typeof node.id!=='string'||node.id.length>256)return;
        const children=Array.isArray(node.children)?node.children.slice(0,64):[];
        const owner=['subagent','workflow'].includes(node.kind)?{id:node.id,kind:node.kind}:parent;
        if((node.kind==='step'||node.kind==='subagent'&&!children.some(child=>child?.kind==='step'))||(node.kind==='workflow'&&!children.some(child=>child?.kind!=='host-step'))){
          rows.push({...this.row(`async:${owner?.id??node.id}:${node.id}`,{...node,agent:node.agent||(node.kind==='workflow'?'Workflow':node.label),task:node.label},'async',node.state),ownerRun:owner?.id,ownerKind:owner?.kind});
        }
        for(const child of children)walk(child,owner,depth+1);
      };
      for(const run of data.asyncSnapshot.runs.slice(0,64))walk(run,null,0);
      next.rpcRows=rows.slice(0,128);next.publicOmitted=Math.max(next.publicOmitted,saCount(data.asyncSnapshot.omitted?.runs)+saCount(data.asyncSnapshot.omitted?.children));
    }
    if(!supported)throw new Error('Structured subagent status is unavailable');
    Object.assign(this,next);
  }
  details(details,toolCallId,terminal,source='foreground',target=this.foreground){
    if(!details||details.mode==='management')return;
    const run=saText(details.runId,256)||this.toolRuns.get(toolCallId)||saText(toolCallId,256);if(!run)return;if(toolCallId){this.toolRuns.set(toolCallId,run);saTrim(this.toolRuns);}
    const progress=new Map((Array.isArray(details.progress)?details.progress:[]).slice(0,64).filter(row=>Number.isSafeInteger(row?.index)).map(row=>[row.index,row]));
    const results=Array.isArray(details.results)?details.results.slice(0,64):[];
    const rows=new Map(progress);for(const result of results)if(Number.isSafeInteger(result?.index))rows.set(result.index,{...result,...progress.get(result.index)});
    const seen=new Set();
    for(const [index,row]of rows){
      let status=row.status;
      if(terminal&&saModes.has(details.mode)&&typeof row.exitCode==='number')status=row.stopped?'stopped':row.interrupted?'paused':row.detached?'unknown':row.exitCode===0?'completed':'failed';
      const key=`foreground:${run}:${index}`;seen.add(key);target.set(key,{...this.row(key,row,source,status),ownerRun:run});
    }
    for(const [key,old]of target)if(old.ownerRun===run&&!seen.has(key))target.set(key,{...old,dto:{...old.dto,status:'unknown',activity:undefined,current_tool:undefined,progress:undefined}});
    saTrim(target);this.changed();
  }
  notification(message,target=this.notices){
    if(message?.customType!=='subagent-notify'||!Array.isArray(message.details?.runs))return;
    for(const run of message.details.runs.slice(0,64))if(typeof run?.runId==='string'&&run.runId.length<=256){
      const key=`notice:${run.runId}`;target.set(key,{...this.row(key,run,'history',run.status),ownerRun:run.runId});
    }
    saTrim(target);this.changed();
  }
  hydrate(entries){
    this.batching=true;this.history.clear();this.notices.clear();this.foreground.clear();
    for(const entry of (Array.isArray(entries)?entries:[]).slice(-500)){
      const message=entry?.message??entry;
      if(message?.role==='toolResult'&&message.toolName==='subagent')this.details(message.details,message.toolCallId,true,'history',this.history);
      this.notification(message);
    }
    for(const [key,row]of this.history)if(!saActive.has(row.dto.status))this.foreground.delete(key);
    this.batching=false;this.changed();
  }
  observe(name,event){
    if(!this.valid())return;
    if(name==='tool_execution_start'&&event.toolName==='subagent'){this.tools.set(event.toolCallId,event.args??{});saTrim(this.tools);}
    if(['tool_execution_update','tool_execution_end'].includes(name)&&(event.toolName==='subagent'||this.tools.has(event.toolCallId))){
      this.details((event.partialResult??event.result)?.details,event.toolCallId,name==='tool_execution_end');
      if(name==='tool_execution_end')this.tools.delete(event.toolCallId);this.schedule();
    }
    if(name==='message_end'){this.notification(event.message);if(event.message?.role==='toolResult'&&event.message.toolName==='subagent')this.details(event.message.details,event.message.toolCallId,true);}
    if(name==='agent_settled'){for(const [key,row]of this.foreground)if(saActive.has(row.dto.status))this.foreground.set(key,{...row,dto:{...row.dto,status:'unknown',activity:undefined,current_tool:undefined,progress:undefined}});this.changed();}
    if(['session_tree','session_compact'].includes(name))this.hydrate(this.getContext()?.sessionManager?.getBranch?.());
  }
  dispose(){this.disposed=true;this.generation++;clearTimeout(this.timer);for(const cancel of [...this.pending.values()])cancel();for(const unsubscribe of this.subscriptions.values())if(typeof unsubscribe==='function')unsubscribe();this.subscriptions.clear();}
}
