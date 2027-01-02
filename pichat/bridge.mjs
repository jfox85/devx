// Optional extension loaded by `devx pi`. One TUI owns the conversation;
// this is an authenticated local view/controller, never a second Pi writer.
import { createServer } from 'node:http';
import { AsyncLocalStorage } from 'node:async_hooks';
import { randomUUID, randomBytes, timingSafeEqual, createHash } from 'node:crypto';
import { mkdirSync, writeFileSync, renameSync, readFileSync, chmodSync, unlinkSync, statSync, realpathSync } from 'node:fs';
import { join, dirname, isAbsolute } from 'node:path';
import { createRequire } from 'node:module';
import { pathToFileURL } from 'node:url';
import { SubagentObserver } from './subagents.mjs';

const MAX_MESSAGE_TEXT = 64 * 1024;
const MAX_TOOL_TEXT = 8192;
const MAX_MESSAGES = 200;
const MAX_QUEUE_BYTES=8*1024*1024,MAX_QUEUE_TEXT=512*1024;
const textOf = content => typeof content === 'string' ? content : (content ?? []).map(p => p.type === 'text' ? p.text : p.type === 'image' ? '[Image]' : '').filter(Boolean).join('\n');
// Pi messages carry epoch milliseconds; session entries carry ISO timestamps.
// Never substitute the current clock for missing historical data.
function timestampOf(messageTimestamp, entryTimestamp) {
  if (typeof messageTimestamp === 'number' && Number.isFinite(messageTimestamp)) {
    const date = new Date(messageTimestamp);
    if (Number.isFinite(date.getTime())) return date.toISOString();
  }
  if (typeof entryTimestamp !== 'string' || !/^\d{4}-\d{2}-\d{2}T(?:[01]\d|2[0-3]):[0-5]\d:[0-5]\d(?:\.\d{1,9})?(?:Z|[+-]\d{2}:\d{2})$/.test(entryTimestamp)) return undefined;
  const [year, month, day] = entryTimestamp.slice(0,10).split('-').map(Number);
  const calendar = new Date(0);
  calendar.setUTCFullYear(year, month - 1, day);
  if (calendar.getUTCFullYear() !== year || calendar.getUTCMonth() !== month - 1 || calendar.getUTCDate() !== day) return undefined;
  const date = new Date(entryTimestamp);
  return Number.isFinite(date.getTime()) ? date.toISOString() : undefined;
}
function boundedText(text, limit) {
  const bytes = Buffer.from(text);
  if (bytes.length <= limit) return null;
  let end = limit;
  // Do not split a multi-byte code point when enforcing the UTF-8 byte cap.
  while (end > 0 && (bytes[end] & 0xc0) === 0x80) end--;
  return bytes.subarray(0,end).toString('utf8');
}
function atomic(path, value) {
  const temp = `${path}.${randomUUID()}.tmp`;
  writeFileSync(temp, JSON.stringify(value), {mode:0o600, flag:'wx'});
  try { renameSync(temp, path); } finally { try { unlinkSync(temp); } catch {} }
}

const QUOTA_ERROR=/quota|usage limit|session limit|RESOURCE_EXHAUSTED|rate.?limit|model_cooldown/i;
const DISPATCH_COMMAND='devx-chat-dispatch';
const COMMAND_NAME=/^[A-Za-z0-9:._-]{1,160}$/;
const THINKING_LEVELS=['off','minimal','low','medium','high','xhigh','max'];
function parseCommand(text) {
  if(typeof text!=='string'||Buffer.byteLength(text)>65536) return null;
  const match=/^\/([^\s]+)(?:\s+([\s\S]*))?$/.exec(text.trim());
  return match&&COMMAND_NAME.test(match[1])?{name:match[1],args:(match[2]??'').trim()}:null;
}
function commandDocumentation([name,description,argumentHint]) {
  return {name,description,source:'builtin',usage:`/${name}${argumentHint?' '+argumentHint:''}`,...(argumentHint?{argument_hint:argumentHint}:{})};
}
function boundMessage(m) {
  const text=boundedText(m.text,m.role==='tool'?MAX_TOOL_TEXT:MAX_MESSAGE_TEXT);
  return text===null?{...m}:{...m,text,truncated:true};
}
function fitMessages(object,limit=3*1024*1024) {
  const messages=object.messages;
  let bytes=Buffer.byteLength(JSON.stringify({...object,messages:[],truncated:true})),first=messages.length;
  for(let i=messages.length-1;i>=0;i--){const added=Buffer.byteLength(JSON.stringify(messages[i]))+(first<messages.length?1:0);if(bytes+added>limit)break;bytes+=added;first=i;}
  if(first>0){object.messages=messages.slice(first);object.truncated=true;}
}
function commandFingerprint(c) {
  const fields=[c.action,c.text??'',c.run_id??'',c.delivery??'',c.prompt_id??'',c.value??null,c.provider??'',c.model_id??'',c.level??'',c.queue_id??'',c.expected_version??null,c.acknowledge_unknown??false,(c.images??[]).map(i=>[i?.type,i?.mimeType,i?.data]),(c.attachments??[]).map(f=>[f?.name,f?.mimeType,f?.text])];
  return createHash('sha256').update(JSON.stringify(fields)).digest('hex');
}
function sendContent(c,model) {
  if(typeof c.text!=='string'||Buffer.byteLength(c.text)>65536)throw new Error('Message text must be at most 64 KiB');
  const images=c.images??[],attachments=c.attachments??[];
  if(!Array.isArray(images)||images.length>4||!Array.isArray(attachments)||attachments.length>4)throw new Error('At most 4 images and 4 text attachments are allowed');
  let totalImages=0,totalText=0;
  for(const image of images){
    if(!model?.input?.includes('image'))throw new Error('The selected model does not accept images');
    if(image?.type!=='image'||!['image/png','image/jpeg','image/gif','image/webp'].includes(image.mimeType)||typeof image.data!=='string'||image.data.length>1400000||image.data.length%4!==0||!/^[A-Za-z0-9+/]*={0,2}$/.test(image.data))throw new Error('Invalid raster image attachment');
    const bytes=Buffer.from(image.data,'base64');totalImages+=bytes.length;
    if(!bytes.length||bytes.length>1024*1024||totalImages>2*1024*1024||bytes.toString('base64')!==image.data)throw new Error('Image attachments exceed their size limit');
    const valid=image.mimeType==='image/png'?bytes.subarray(0,8).equals(Buffer.from([137,80,78,71,13,10,26,10])):image.mimeType==='image/jpeg'?bytes[0]===255&&bytes[1]===216&&bytes[2]===255:image.mimeType==='image/gif'?/^GIF8[79]a$/.test(bytes.subarray(0,6).toString()):bytes.subarray(0,4).toString()==='RIFF'&&bytes.subarray(8,12).toString()==='WEBP';
    if(!valid)throw new Error('Image bytes do not match their declared MIME type');
  }
  let text=c.text;
  for(const file of attachments){
    if(typeof file?.name!=='string'||!file.name||Buffer.byteLength(file.name)>128||/[\\/\x00-\x1f]/.test(file.name)||!['text/plain','text/markdown','application/json'].includes(file.mimeType)||typeof file.text!=='string'||Buffer.byteLength(file.text)>65536||Buffer.from(file.text).toString('utf8')!==file.text)throw new Error('Invalid named text attachment');
    totalText+=Buffer.byteLength(file.text);if(totalText>128*1024)throw new Error('Text attachments exceed 128 KiB');
    text+=`\n\n[User-provided attached file: ${file.name}; ${file.mimeType}]\n${file.text}\n[End attached file: ${file.name}]`;
  }
  if(!text.trim()&&!images.length)throw new Error('Add a message or attachment');
  return images.length?[{type:'text',text},...images]:text;
}

async function importFromPi(name) {
  try {
    const entry=process.argv[1];
    if(typeof entry!=='string'||!isAbsolute(entry))return;
    // Anchor public package resolution at the running CLI's real entry file,
    // never the worktree, an inferred node_modules path, or a shell command.
    const host=realpathSync(entry);if(!statSync(host).isFile())return;
    const resolved=createRequire(host).resolve(name,{conditions:new Set(['node','import','default'])});
    return await import(pathToFileURL(resolved).href);
  }catch{/* Older hosts or unavailable public exports omit what needs this. */}
}

const MESSAGE_IMAGE_LIMIT=2*1024*1024;
function previewRaster(part) {
  if(part?.type!=='image'||!['image/png','image/jpeg','image/gif','image/webp'].includes(part.mimeType)||typeof part.data!=='string'||!part.data.length||part.data.length>4*Math.ceil(MESSAGE_IMAGE_LIMIT/3)||part.data.length%4||!/^[A-Za-z0-9+/]*={0,2}$/.test(part.data))return null;
  const padding=part.data.endsWith('==')?2:part.data.endsWith('=')?1:0;
  if(part.data.length/4*3-padding>MESSAGE_IMAGE_LIMIT||Buffer.from(part.data.slice(-4),'base64').toString('base64')!==part.data.slice(-4))return null;
  const bytes=Buffer.from(part.data.slice(0,16),'base64');
  const valid=part.mimeType==='image/png'?bytes.subarray(0,8).equals(Buffer.from([137,80,78,71,13,10,26,10])):part.mimeType==='image/jpeg'?bytes[0]===255&&bytes[1]===216&&bytes[2]===255:part.mimeType==='image/gif'?/^GIF8[79]a$/.test(bytes.subarray(0,6).toString()):bytes.subarray(0,4).toString()==='RIFF'&&bytes.subarray(8,12).toString()==='WEBP';
  return valid?part:null;
}
function previewFailure(status,message){return Object.assign(new Error(message),{status});}

function noticeString(value,limit) {
  if(typeof value!=='string')return;
  const text=value.replace(/\x1b\[[0-?]*[ -/]*[@-~]/g,'').replace(/[\x00-\x08\x0b\x0c\x0e-\x1f\x7f]/g,'').trim();
  return text?(boundedText(text,limit)??text):undefined;
}
const noticeResultStatuses=new Set(['completed','failed','partial','stopped','paused','rejected','timed_out']);
function noticeResultStatus(run){return noticeString(run?.agent,128)&&noticeResultStatuses.has(run?.status)?run.status:'unknown';}
function singleResultPreview(message,run){
  if(typeof message.content!=='string'||typeof run?.agent!=='string'||run.agent.length>512||/[\r\n]/.test(run.agent)||!noticeResultStatuses.has(run.status)||![undefined,'foreground','async'].includes(run.source))return;
  const taskInfo=run.taskInfo??'';if(typeof taskInfo!=='string'||taskInfo.length>256||/[\r\n]/.test(taskInfo))return;
  const lines=message.content.slice(0,8192).split('\n');
  const kind=run.source==='foreground'?'Detached foreground task':'Background task';
  if(lines[0]!==`${kind} ${run.status}: **${run.agent}**${taskInfo}`)return;
  let start=2;
  if(run.workflowReceiptPath!==undefined){if(typeof run.workflowReceiptPath!=='string'||run.workflowReceiptPath.length>1024||lines[1]!==`Workflow receipt: ${run.workflowReceiptPath}`||lines[2]!=='')return;start=3;}
  else if(lines[1]!=='')return;
  if(run.scheduleOrigin!==undefined){const origin=run.scheduleOrigin;if(typeof origin?.id!=='string'||origin.id.length>256||(origin.name!==undefined&&typeof origin.name!=='string'))return;const label=origin.name??origin.id;if(label.length>256||/[\r\n]/.test(label+origin.id)||lines[start]!==`Scheduled run from **${label}** (schedule ${origin.id}).`||lines[start+1]!=='')return;start+=2;}
  const footer=/^(?:Workflow receipt:|Scheduled run from |Watchdog blockers:|Parallel handoff:|Workflow run:|Child runs:|Child outputs:|Reconciled detached child:|Retention-managed async directory:|Session(?: file| share error)?:|Parent action:)/;
  const paragraph=[];for(let i=start;i<lines.length&&i<start+24;i++){const line=lines[i];if(!line.trim()||footer.test(line))break;paragraph.push(line);}
  const preview=paragraph.join('\n');if(/^\s*(?:```|<\/?(?:think|analysis|reasoning)\b|#{1,6}\s+(?:thinking|analysis|reasoning)\b)/i.test(preview))return;
  return noticeString(preview,512);
}
function resultBlockers(run,agent){
  const source=Array.isArray(run?.watchdogBlockers)?run.watchdogBlockers:[],blockers=[];let issues=false;
  for(const blocker of source.slice(0,4)){const summary=noticeString(blocker?.summary,512);if(!summary){issues=true;continue;}const item={agent:noticeString(blocker.agent,128)||agent,summary};if(typeof blocker.addressed==='boolean')item.addressed=blocker.addressed;if(typeof blocker.stalemate==='boolean')item.stalemate=blocker.stalemate;if(item.addressed!==true||item.stalemate===true)issues=true;blockers.push(item);}
  const omitted=source.length-blockers.length;if(omitted)issues=true;
  return {blockers,omitted,issues};
}
function resultErrors(run){
  const errors=[];for(const child of (Array.isArray(run?.childOutputs)?run.childOutputs:[]).slice(0,8)){const error=noticeString(child?.error,300);if(error){const agent=noticeString(child.agent,128);errors.push(`Error${agent?' ('+agent+')':''}: ${error}`);}}
  return noticeString(errors.join('\n'),512);
}
function resultChildIssues(run){
  let issues=false,omitted=0,summary;
  for(const field of ['childOutputs','childRuns']){
    const rows=Array.isArray(run?.[field])?run[field]:[];omitted+=Math.max(0,rows.length-8);
    for(const child of rows.slice(0,8))if(child?.status!=='completed'){
      issues=true;
      if(!summary){const agent=noticeString(child?.agent,128)||'A child',status=noticeResultStatuses.has(child?.status)?child.status.replaceAll('_',' '):'outcome not confirmed';summary=noticeString(`${agent}: ${status}`,512);}
    }
  }
  return {issues:issues||omitted>0,omitted,summary};
}
function projectSubagentResults(message){
  const source=message.details?.runs;if(!Array.isArray(source)||!source.length)return;
  const statuses=new Set(source.slice(0,64).map(noticeResultStatus));
  const status=statuses.size>1?'mixed':source.length>64?'unknown':[...statuses][0];
  let anyIssues=false;
  // Inspect a bounded prefix for issue flags even when only the first rows fit.
  for(const run of source.slice(0,64)){if(resultBlockers(run,'Subagent').issues||resultErrors(run)||resultChildIssues(run).issues)anyIssues=true;}
  const runs=source.slice(0,8).map(run=>{
    const agent=noticeString(run?.agent,128)||'Unknown agent',row={agent,status:noticeResultStatus(run)};
    const blockers=resultBlockers(run,agent),error=resultErrors(run),children=resultChildIssues(run);let summary=error||children.summary;
    if(!summary&&source.length===1)summary=singleResultPreview(message,run);
    if(summary)row.summary=summary;
    if(Number.isSafeInteger(run?.durationMs)&&run.durationMs>=0)row.duration_ms=run.durationMs;
    const resume=noticeString(run?.resumeNotice,512);if(resume)row.resume_notice=resume;
    if(blockers.blockers.length)row.blockers=blockers.blockers;if(blockers.omitted)row.blockers_omitted=blockers.omitted;
    if(children.omitted)row.diagnostics_omitted=children.omitted;
    if(blockers.issues||error||children.issues)row.has_issues=true;
    return row;
  });
  return {kind:'results',agent:runs.length===1&&source.length===1?runs[0].agent:'Subagents',reason:'Subagent results',status,runs,...(source.length>runs.length?{omitted:source.length-runs.length}:{}),...(anyIssues?{has_issues:true}:{})};
}
function projectSubagentNotice(message) {
  if(message.role!=='custom'||message.display===false)return;
  if(message.customType==='subagent-notify')return projectSubagentResults(message);
  if(message.customType!=='subagent_control_notice')return;
  const event=message.details?.event;
  if(!event||!['needs_attention','active_long_running'].includes(event.type))return;
  const agent=noticeString(event.agent,128);if(!agent)return;
  const reasons={tool_open_threshold:'Long-running tool',tool_failures:'Tool failure notice',supervisor_request:'Supervisor input requested',idle:'No recent activity',time_threshold:'Elapsed time notice',turn_threshold:'Turn count notice',token_threshold:'Token usage notice',active_long_running:'Still working'};
  const signal=typeof event.reason==='string'&&Object.hasOwn(reasons,event.reason)?event.reason:event.type;
  const notice={kind:event.type==='needs_attention'?'attention':'activity',agent,reason:reasons[signal]??(event.type==='needs_attention'?'Subagent needs attention':'Still working'),signal};
  const summary=noticeString(event.message,512);if(summary)notice.summary=summary;
  if(typeof event.currentTool==='string'&&/^[A-Za-z0-9_.:-]{1,128}$/.test(event.currentTool))notice.current_tool=event.currentTool;
  if(typeof event.workflowKey==='string'&&/^[A-Za-z0-9_.:-]{1,64}$/.test(event.workflowKey))notice.step=event.workflowKey;
  for(const [field,key]of [['tool_duration_ms','currentToolDurationMs'],['elapsed_ms','elapsedMs'],['turns','turns'],['tokens','tokens'],['tool_count','toolCount']])if(Number.isSafeInteger(event[key])&&event[key]>=0)notice[field]=event[key];
  return notice;
}

export class ChatSession {
  constructor(pi, ctx, { instance, receiptPath, supportedThinkingLevels, agentVersion, readOnly=false, managedState=null, queueOwner='local' }) {
    this.origin=new AsyncLocalStorage();this.supportedThinkingLevels=supportedThinkingLevels;
    this.agentVersion=typeof agentVersion==='string'&&agentVersion.trim()&&agentVersion.length<=128&&!/[\x00-\x1f\x7f]/.test(agentVersion)?agentVersion:undefined;
    this.readOnly=readOnly;this.managedState=managedState;this.runtimeVersion=pi.__devxRuntimeVersion;this.runtimeUpdate=this.runtimeVersion?{state:'current',current_version:this.runtimeVersion}:null;
    this.pi=pi; this.ctx=ctx; this.instance=instance; this.sessionId=ctx.sessionManager.getSessionId();
    this._revision=1; this._waiters=new Set();
    this.receiptPath=receiptPath;this.queueOwner=queueOwner;this.queuePath=join(dirname(receiptPath),'owned-'+createHash('sha256').update(queueOwner+'\0'+this.sessionId).digest('hex').slice(0,32)+'.queue.json');this.settledReady=ctx.isIdle();this.followups=[];this.queuePaused=false;this.disposed=false;this.queueTimer=null; this.receipts={}; this.live=[];
    this.waiting=null; this.runId=null; this.pending=null; this.activity=null; this.seq=0; this.history=[];this.imageSources=new Map();
    this.commandRequests=new Map();this.question=null;this.questionWrappers=[];this.jobs=new Map();this.queue=[];this.controlPending=null;this.historyGeneration=0;
    this.syncHistory();if(!this.readOnly){this.restoreQueue();this.installQuestions(ctx);}
    this.subagentObserver=new SubagentObserver(pi,{getContext:()=>this.ctx,randomId:randomUUID,onChange:()=>{this.revision++;}});
    this.subagentObserver.hydrate(ctx.sessionManager.getBranch());this.subagentObserver.start(ctx);
  }
  get revision() { return this._revision; }
  set revision(value) { this._revision = value; this._notifyWaiters(); }
  _notifyWaiters() {
    if (!this._waiters?.size) return;
    const waiters = [...this._waiters];
    this._waiters.clear();
    for (const wake of waiters) wake();
  }
  closeWaiters() { this._notifyWaiters(); }
  waitForChange(since, timeoutMs, req) {
    if (this._revision !== since || this.disposed) return Promise.resolve();
    return new Promise((resolve) => {
      let settled = false;
      const done = () => {
        if (settled) return;
        settled = true;
        clearTimeout(timer);
        this._waiters.delete(done);
        req?.off?.('close', done);
        resolve();
      };
      const timer = setTimeout(done, timeoutMs);
      timer.unref?.();
      this._waiters.add(done);
      req?.once?.('close', done);
    });
  }
  updateState() {
    if(this.readOnly||process.env.DEVX_PI_AGENT_ID||process.env.DEVX_PI_CHAT_CONTAINER_ID)return {ready:false,reason:'Managed and container sessions require a manual bridge restart'};
    if(this.disposed||this.ctx.mode!=='tui'||this.ctx.sessionManager.getSessionId()!==this.sessionId)return {ready:false,reason:'Waiting for the current interactive Pi session'};
    if(!this.settledReady||this.queueAdmission||this.inputAdmissionPending)return {ready:false,reason:'Waiting for Pi to settle after input; finish a turn or reconnect the bridge if the input was handled without a turn'};
    if(!this.ctx.isIdle()||this.runId)return {ready:false,reason:'Waiting for Pi to finish its turn'};
    if(this.pending||this.controlPending||this.jobs.size)return {ready:false,reason:'Waiting for the current Chat request'};
    if(this.waiting||this.question)return {ready:false,reason:'Waiting for the current dialog'};
    if(this.queueStorageBlocked||this.followups.length||this.queue.length||this.ctx.hasPendingMessages())return {ready:false,reason:'Waiting for queued messages to be resolved'};
    if(this.ctx.hasUI&&this.ctx.ui.getEditorText()?.trim())return {ready:false,reason:'Waiting for the Terminal draft to be sent or cleared'};
    if(Object.values(this.receipts).some(entry=>entry.receipt.state==='unknown'))return {ready:false,reason:'A Chat request has an uncertain outcome; check Terminal before restarting the bridge'};
    return {ready:true};
  }
  setUpdateStatus(status) {if(JSON.stringify(this.runtimeUpdate)!==JSON.stringify(status)){this.runtimeUpdate={...status};this.revision++;}}
  queueDocument(items=this.followups) {return {protocol:1,instance:this.instance,session_id:this.sessionId,owner:this.queueOwner,paused:this.queuePaused,items};}
  persistQueue(items=this.followups,claim=false) {
    if(this.queueStorageBlocked)throw Error('The saved queue needs recovery before it can be changed. Check Terminal.');
    if(!claim){try{const doc=JSON.parse(readFileSync(this.queuePath,'utf8'));if(doc.instance!==this.instance)throw Error('Queue belongs to a newer Pi connection');}catch(error){if(error.code!=='ENOENT')throw error;}}
    if(items.length>50||items.reduce((n,item)=>n+Buffer.byteLength(item.text),0)>MAX_QUEUE_TEXT||Buffer.byteLength(JSON.stringify(this.queueDocument(items)))>MAX_QUEUE_BYTES)throw new Error('The follow-up queue is full (50 messages, 512 KiB of text, or 8 MiB with attachments)');
    atomic(this.queuePath,this.queueDocument(items));this.queueStatus(items);
  }
  restoreQueue() {
    let doc;
    try{if(statSync(this.queuePath).size>MAX_QUEUE_BYTES)throw Error('Queue file is too large');doc=JSON.parse(readFileSync(this.queuePath,'utf8'));}catch(error){if(error.code!=='ENOENT'){this.queueStorageBlocked=true;this.queueError='The saved queue could not be read. Nothing will be replayed.';this.queuePaused=true;}return;}
    if(doc.protocol!==1||doc.session_id!==this.sessionId||doc.owner!==this.queueOwner||!Array.isArray(doc.items)||doc.items.length>50){this.queueStorageBlocked=true;this.queueError='The saved queue identity is invalid. Nothing will be replayed.';this.queuePaused=true;return;}
    this.queuePaused=!!doc.paused;
    for(const item of doc.items){
      if(!item||typeof item.id!=='string'||!/^[a-zA-Z0-9_-]{8,80}$/.test(item.id)||!Number.isSafeInteger(item.version)||item.version<1||typeof item.text!=='string'||Buffer.byteLength(item.text)>65536||!item.command||item.command.request_id!==item.id||item.command.session_id!==this.sessionId||!['queued','dispatching','unknown'].includes(item.status)){this.queueStorageBlocked=true;this.queueError='A saved queue entry is invalid. Check Terminal before continuing.';this.queuePaused=true;continue;}
      try{sendContent({...item.command,text:item.text},{input:['text','image']});}catch{this.queueStorageBlocked=true;this.queueError='A saved attachment could not be read. Check Terminal before continuing.';this.queuePaused=true;continue;}
      this.followups.push({...item,status:doc.instance===this.instance&&item.status==='queued'?'queued':'unknown',...(doc.instance===this.instance&&item.status==='queued'?{}:{error:'A previous connection may have sent this message. Check Terminal before dismissing; it will not be retried.'})});
    }
    if(this.queueStorageBlocked)return;
    if(this.followups.some(item=>item.status==='unknown'))this.queuePaused=true;
    try{this.persistQueue(this.followups,true)}catch{this.followups=this.followups.map(item=>({...item,status:'unknown',error:'Queue recovery could not be recorded. Check Terminal before dismissing.'}));this.queuePaused=true;this.queueError='Queue recovery could not be saved. Nothing will be replayed.';}
    if(this.followups.length)this.watchQueue();
  }
  queueStatus(items=this.followups) {if(this.readOnly)return;try{this.ctx.ui?.setStatus?.('devx-chat-queue',items.length?`${items.length} follow-up${items.length===1?'':'s'} in DevX${this.queuePaused?' (paused)':''}`:undefined);}catch{}}
  watchQueue() {if(!this.queueTimer&&!this.disposed){this.queueTimer=setInterval(()=>this.drainQueue(),100);this.queueTimer.unref?.();}}
  confirmFollowup(id) {
    const item=this.followups.find(item=>item.id===id&&item.status==='dispatching');if(!item)return;
    this.followups=this.followups.filter(current=>current.id!==id);
    try{this.persistQueue()}catch{this.queueError='Pi admitted the message, but queue cleanup could not be saved. Recovered drafts will not be retried.';}
    if(this.pending?.request_id===id)this.pending=null;
    if(!this.runId&&!this.settledReady)this.queueAdmission={id,at:Date.now()};this.revision++;
  }
  drainQueue() {
    if(!this.readOnly&&!this.disposed&&this.queueAdmission&&Date.now()-this.queueAdmission.at>2000&&!this.runId&&this.ctx.isIdle()&&!this.ctx.hasPendingMessages()){
      this.queueAdmission=null;
      if(this.followups.length){this.queuePaused=true;this.settledReady=true;this.queueError='Pi admitted the previous follow-up without starting a turn. Resume the remaining queue when ready.';try{this.persistQueue()}catch{}this.revision++;}
    }
    if(this.readOnly||this.disposed||this.queueStorageBlocked||!this.settledReady||this.queuePaused||!this.followups.length||this.runId||this.pending||this.controlPending||this.waiting||this.question||!this.ctx.isIdle()||this.ctx.hasPendingMessages()||(this.ctx.hasUI&&this.ctx.ui.getEditorText()?.trim())||this.ctx.sessionManager.getSessionId()!==this.sessionId)return;
    const item=this.followups[0];if(item.status!=='queued')return;
    let content;try{content=sendContent({...item.command,text:item.text},this.ctx.model);}catch(error){item.status='unknown';item.version++;item.error=String(error.message);this.queuePaused=true;try{this.persistQueue()}catch{}this.revision++;return;}
    item.status='dispatching';item.version++;
    try{this.persistQueue()}catch{item.status='queued';item.version--;this.queuePaused=true;this.queueError='Could not save queue dispatch. Nothing was sent. Resume the queue after storage is available.';this.queueStatus();this.revision++;return;}
    this.pending={request_id:item.id,sent_at:Date.now(),queued_id:item.id};this.settledReady=false;this.revision++;
    try{this.origin.run(item.id,()=>this.pi.sendUserMessage(content));}catch{item.status='unknown';item.error='Delivery is uncertain. Check Terminal before dismissing.';this.queuePaused=true;this.pending=null;try{this.persistQueue()}catch{}this.revision++;}
  }
  syncHistory() {
    this.imagePriorSources=this.imageSources;this.imageSources=new Map();
    this.history = this.ctx.sessionManager.getBranch().flatMap(entry => {
      const timestamp=timestampOf(undefined,entry.timestamp);
      if(entry.type==='custom'&&entry.customType==='devx-command-result'&&typeof entry.data?.text==='string'&&typeof entry.data?.request_id==='string')return [{id:entry.id,role:'assistant',notice:true,text:noticeString(entry.data.text,8192)||'',...(timestamp?{timestamp}:{})}];
      if (entry.type === 'message') return [this.message(entry.message, entry.id, entry.timestamp)];
      if (entry.type === 'custom_message' && entry.display) return [this.message({role:'custom',content:entry.content,customType:entry.customType,details:entry.details,display:entry.display},entry.id,entry.timestamp)];
      if (entry.type === 'compaction' || entry.type === 'branch_summary') return [{id:entry.id,role:'assistant',...(timestamp ? {timestamp} : {}),text:`[${entry.type === 'compaction' ? 'Context compacted' : 'Branch summary'}]\n${entry.summary ?? ''}`}];
      return [];
    }).filter(Boolean);
    this.imagePriorSources=null;this.live=[];
    this.historyLeaf=this.ctx.sessionManager.getLeafId?.()??this.ctx.sessionManager.getBranch().at(-1)?.id??null;
  }
  message(m, id, entryTimestamp) {
    if (!m || !['user','assistant','toolResult','custom'].includes(m.role) || (m.role==='custom' && m.display===false)) return null;
    const tool=m.role==='toolResult',subagentNotice=projectSubagentNotice(m);
    const timestamp=timestampOf(m.timestamp,entryTimestamp);
    let text=textOf(m.content) || (m.errorMessage ? m.errorMessage : '');
    const images=[],sources=new Map();
    if(m.role==='user'&&Array.isArray(m.content)){
      let index=-1;
      text=m.content.map(part=>{if(part?.type==='text')return typeof part.text==='string'?part.text:'';if(part?.type!=='image')return '';index++;const image=index<8?previewRaster(part):null;if(!image)return '[Image]';images.push({index,mime_type:image.mimeType});sources.set(index,{type:'image',mimeType:image.mimeType,data:image.data});return '';}).filter(Boolean).join('\n');
    }
    if(m.role==='user'&&id){const previous=this.imageSources.get(id)??this.imagePriorSources?.get(id);if(previous&&(previous.size!==sources.size||[...previous].some(([index,image])=>image.data!==sources.get(index)?.data||image.mimeType!==sources.get(index)?.mimeType)))this.historyGeneration++;if(sources.size)this.imageSources.set(id,sources);else this.imageSources.delete(id);}

    // A failed reply can hold partial text, which hides why it failed. Send the
    // provider's own error separately. notice marks text the model did not write.
    const errorMessage=m.stopReason==='error'?noticeString(m.errorMessage,2048):undefined;
    return {id:tool ? `tool:${m.toolCallId}` : id,role:tool?'tool':m.role==='custom'?'assistant':m.role,text,...(m.role==='custom'?{notice:true}:{}),...(subagentNotice?{subagent_notice:subagentNotice}:{}),...(images.length?{images}:{}),...(timestamp ? {timestamp} : {}),...(tool ? {name:m.toolName ?? 'Tool',error:!!m.isError} : {}),...(m.stopReason==='error'?{error:true}:{}),...(errorMessage?{error_message:errorMessage}:{}),...(m.stopReason==='aborted'?{text:text+'\n[Stopped]'}:{})};
  }
  image(query) {
    this.snapshot();
    if(query.instance!==this.instance||query.session_id!==this.sessionId||this.ctx.sessionManager.getSessionId()!==this.sessionId||query.history_generation!==this.historyGeneration)throw previewFailure(409,'Pi conversation or history changed');
    if(typeof query.message_id!=='string'||!/^[A-Za-z0-9:._-]{1,256}$/.test(query.message_id)||!Number.isInteger(query.index)||query.index<0||query.index>7)throw previewFailure(400,'Invalid image target');
    const entry=this.ctx.sessionManager.getBranch().find(entry=>entry.type==='message'&&entry.id===query.message_id&&entry.message?.role==='user');
    let part;
    if(entry)part=this.imageSources.get(query.message_id)?.get(query.index);
    else if(this.live.some(message=>message.id===query.message_id&&message.role==='user'))part=this.imageSources.get(query.message_id)?.get(query.index);
    const image=previewRaster(part);if(!image)throw previewFailure(404,'Image is unavailable');
    return {instance:this.instance,session_id:this.sessionId,history_generation:this.historyGeneration,message_id:query.message_id,index:query.index,mime_type:image.mimeType,data:image.data};
  }
  snapshot() {
    // Some Pi versions persist extension-command output without forwarding
    // message events. Refresh an idle branch when its actual leaf advances.
    if(this.ctx.isIdle()&&!this.runId&&!this.pending&&!this.controlPending&&!this.question){
      const leaf=this.ctx.sessionManager.getLeafId?.()??this.ctx.sessionManager.getBranch().at(-1)?.id??null;
      if(leaf!==this.historyLeaf){this.syncHistory();this.revision++;}
    }
    // sendUserMessage is fire-and-forget; an extension may handle input
    // without starting a run. Do not keep admission locked forever or retry it.
    if(this.pending && !this.runId && this.ctx.isIdle() && Date.now()-this.pending.sent_at>2000) {
      const id=this.pending.request_id;
      if(this.receipts[id])this.receipts[id].receipt.error='Pi did not confirm a turn. Check Terminal before sending again.';
      const queued=this.followups.find(item=>item.id===id&&item.status==='dispatching');if(queued){queued.status='unknown';queued.version++;queued.error='Pi did not confirm delivery. Check Terminal before dismissing.';this.queuePaused=true;try{this.persistQueue()}catch{}}
      try {this.persist()} catch {}
      this.pending=null;this.revision++;
    }
    const job=this.controlPending?this.jobs.get(this.controlPending):null;
    if(job&&!job.dispatched&&Date.now()-job.sent_at>2000){const id=this.controlPending;this.complete(id,'unknown','Pi did not confirm the native command. Check Terminal before retrying.');this.jobs.delete(id);this.controlPending=null;}
    const messages=[...this.history,...this.live].slice(-MAX_MESSAGES).map(boundMessage);
    const truncated=this.history.length+this.live.length>MAX_MESSAGES||messages.some(m=>m.truncated);
    // An accepted command can still be working, and Pi looks idle until
    // compaction really starts.
    const commandRunning=this.receipt(this.controlPending)?.state==='accepted';
    const snapshot = {instance:this.instance,session_id:this.sessionId,revision:this.revision,state:this.waiting?'waiting':this.runId||this.pending||commandRunning||!this.ctx.isIdle()?'running':'idle',run_id:this.runId,model:this.ctx.model ? `${this.ctx.model.provider}/${this.ctx.model.id}` : '',messages,...(this.waiting?{waiting:{...this.waiting}}:{}),...(truncated?{truncated:true}:{})};
    if(snapshot.state==='running')snapshot.activity=this.live.some(m=>m.role==='tool'&&m.streaming)?'working':this.activity||'working';
    snapshot.capabilities={commands:true,questions:this.questionWrappers.some(wrapper=>wrapper.kind!=='notify'),queue:!commandRunning,models:!!this.pi.setModel,thinking:!!this.pi.setThinkingLevel,history:true,images:true,text_attachments:true,queue_edit:true,runtime_updates:false};
    if(this.readOnly){snapshot.read_only=true;snapshot.capabilities={commands:false,questions:false,queue:false,models:false,thinking:false,history:true,images:false,text_attachments:false,queue_edit:false};if(this.managedState)snapshot.managed={agent_id:this.managedState.agent_id,lease:this.managedState.lease};}
    snapshot.queued_followups=this.followups.map(({id,version,text,status,error,command})=>({id,version,text,status,...(error?{error}:{}),image_count:command.images?.length??0,text_attachment_count:command.attachments?.length??0}));snapshot.queue_paused=this.queuePaused;if(this.queuePaused&&this.quotaPaused)snapshot.queue_paused_by='quota';snapshot.native_pending=!!this.ctx.hasPendingMessages();if(this.queueError)snapshot.queue_error=this.queueError;
    if(this.runtimeVersion&&!this.readOnly&&!process.env.DEVX_PI_AGENT_ID&&!process.env.DEVX_PI_CHAT_CONTAINER_ID){snapshot.capabilities.runtime_updates=true;snapshot.bridge_update=this.runtimeUpdate;}
    else if(!this.readOnly)snapshot.bridge_update={state:'manual',reason:process.env.DEVX_PI_CHAT_CONTAINER_ID?'Container sessions require a manual bridge restart':'Automatic updates need a new launcher connection'};
    snapshot.thinking_level=this.pi.getThinkingLevel?.()??this.ctx.thinkingLevel??'off';
    snapshot.queue=this.queue.map(q=>({...q}));snapshot.capabilities.subagents=true;snapshot.capabilities.image_previews=true;snapshot.subagents=this.subagentObserver?.snapshot()??{available:false,state:'unavailable',items:[],active_count:0,omitted:0};
    snapshot.history_generation=this.historyGeneration;
    const persisted=new Set(this.history.map(m=>m.id));
    // Reserve the longest possible cursor spelling before fitting the suffix;
    // adding pagination metadata afterwards must not drop a visible message.
    const cursors=messages.filter(m=>persisted.has(m.id));
    if(cursors.length)snapshot.history_cursor=cursors.reduce((a,b)=>Buffer.byteLength(a.id)>Buffer.byteLength(b.id)?a:b).id;
    snapshot.history_has_more=false;
    fitMessages(snapshot);
    const oldest=snapshot.messages.find(m=>persisted.has(m.id));
    if(oldest)snapshot.history_cursor=oldest.id;else delete snapshot.history_cursor;
    snapshot.history_has_more=oldest?this.history.findIndex(m=>m.id===oldest.id)>0:this.history.length>0;
    return snapshot;
  }
  event(name,e,ctx) {
    this.ctx=ctx;this.subagentObserver?.observe(name,e);
    if(name==='input'){this.inputAdmissionPending=true;this.settledReady=false;}
    if(name==='input'&&!this.readOnly&&e.source==='extension'){
      if(e.streamingBehavior===undefined)this.confirmFollowup(this.origin.getStore());
      const id=this.origin.getStore(),queued=this.queue.find(q=>q.request_id===id&&q.delivery===e.streamingBehavior);
      // Correlated input admission is Pi's acknowledgement of an explicit
      // queue request. Its eventual turn may run outside this async context.
      if(queued&&this.receipts[id]?.receipt.state==='unknown'){queued.status='accepted';this.complete(id,'accepted');}
    }
    if(name==='session_tree'||name==='session_compact'){this.historyGeneration++;this.quotaPaused=false;if(this.followups.length&&!this.readOnly){this.queuePaused=true;this.queueError='The conversation branch or context changed. Review and resume the queued follow-ups when ready.';try{this.persistQueue()}catch{this.queueError+=' The pause could not be saved.';}}}
    if(name==='agent_start') {this.quotaPaused=false;/* past a held queue: the owner's to resume */this.queueAdmission=null;this.settledReady=false;this.syncHistory();this.runId=randomUUID();this.activity='working';}
    if(['session_tree','session_compact','turn_end','agent_settled'].includes(name)) this.syncHistory();
    if(name==='agent_settled') {
      this.inputAdmissionPending=false;this.queueAdmission=null;this.settledReady=true;
      const unconfirmed=this.followups.find(item=>item.id===this.pending?.queued_id&&item.status==='dispatching');if(unconfirmed){unconfirmed.status='unknown';unconfirmed.version++;unconfirmed.error='Pi settled without confirming delivery. Check Terminal before dismissing.';this.queuePaused=true;try{this.persistQueue()}catch{this.queueError='Queue uncertainty could not be saved.';}}
      // Do not spend waiting messages on a used-up quota. DevX resumes this
      // queue once the quota is back.
      const failed=this.history.findLast(m=>!m.notice);
      if(!this.readOnly&&!e.aborted&&!this.queuePaused&&this.followups.length&&QUOTA_ERROR.test(failed?.error_message??'')){this.queuePaused=true;this.quotaPaused=true;try{this.persistQueue()}catch{this.queueError='Queue pause could not be saved. The queue remains paused in this connection.';}}
      if(e.aborted&&this.followups.length){this.queuePaused=true;this.quotaPaused=false;try{this.persistQueue()}catch{this.queueError='Queue pause could not be saved. The queue remains paused in this connection.';}}
      this.runId=null;this.pending=null;this.activity=null;
      this.queue=this.queue.filter(q=>q.status!=='accepted').map(q=>{if(q.status==='queued'){q.status='unknown';const entry=this.receipts[q.request_id];if(entry?.receipt.state==='unknown')entry.receipt.error='Pi settled without a correlated receipt. Check the transcript before sending again.';}return q;});
      try{this.persist()}catch{}
    }
    if(name==='turn_end'||name==='message_end') this.activity='working';
    if(name==='message_update') {
      const type=e.assistantMessageEvent?.type;
      if(type==='thinking_start'||type==='thinking_delta') this.activity='thinking';
      else if(type==='text_start'||type==='text_delta') this.activity='writing';
      else if(type==='thinking_end'||type==='text_end'||type?.startsWith('toolcall_')) this.activity='working';
    }
    if(name==='ui_prompt_start') this.waiting=this.question?.prompt??{kind:e.kind,title:e.title ?? 'Pi needs input in Terminal'};
    if(name==='ui_prompt_end') this.waiting=this.question?.prompt??null;
    if(name==='message_start') {
      // Correlate across async input handlers using request context, not
      // prompt equality (extensions may transform or handle user input).
      const requestId=this.origin.getStore();
      if(e.message.role==='user')this.confirmFollowup(requestId);
      if(e.message.role==='user' && requestId && this.receipts[requestId]) {
        this.receipts[requestId].receipt={request_id:requestId,state:'accepted'};
        try {this.persist()} catch { /* Live confirmation is valid; disk remains conservatively unknown. */ }
        if(this.pending?.request_id===requestId) this.pending=null;
        const queued=this.queue.find(q=>q.request_id===requestId);if(queued)queued.status='accepted';
      }
      const m=this.message(e.message,`live:${++this.seq}`);
      if(m) {
        m.streaming=e.message.role==='assistant';
        const existing=this.live.find(x=>x.id===m.id);
        if(existing) Object.assign(existing,m); else this.live.push(m);
      }
    }
    if(name==='message_update'||name==='message_end') {
      const m=this.message(e.message,'');
      const target=[...this.live].reverse().find(x=>x.role===m?.role && (m?.role!=='tool'||x.id===m.id));
      if(m&&target){const updated=this.message(e.message,target.id);if(!updated.images)delete target.images;if(!updated.subagent_notice)delete target.subagent_notice;Object.assign(target,updated,{id:target.id,...(target.timestamp ? {timestamp:target.timestamp} : {}),streaming:name==='message_update'});}
    }
    if(name.startsWith('tool_execution_')) {
      this.activity='working';
      const id=`tool:${e.toolCallId}`;
      let m=this.live.find(x=>x.id===id);
      if(!m){m={id,role:'tool',name:e.toolName,text:'',streaming:true};this.live.push(m)}
      m.text=name==='tool_execution_start'?JSON.stringify(e.args??{},null,2):textOf((e.result??e.partialResult)?.content);
      m.streaming=name!=='tool_execution_end';m.error=!!e.isError;
    }
    this.revision++;
  }
  commands() {
    // These describe the adapter's supported behavior. Pi's public
    // getCommands() exposes extension/prompt/skill descriptions, but not
    // RegisteredCommand.getArgumentCompletions; never guess those callbacks.
    const native=[
      ['help','Show commands available in Chat and Terminal'],
      ['model','Choose a Pi model, or select one by provider/model','[provider/model]'],
      ['thinking','Choose the reasoning level supported by the current model','[level]'],
      ['compact','Compact conversation context, optionally with instructions','[instructions]'],
      ['name','Set the conversation name, or open the name prompt','[name]'],
      ['session','Show the current Pi session ID and conversation name'],
      ['new','Start a new conversation'],
    ];
    const terminal=[
      ['settings','Open Pi settings'],
      ['scoped-models','Choose which models are available for model cycling'],
      ['export','Export the conversation as HTML or JSONL'],
      ['import','Import a JSONL conversation'],
      ['share','Share the conversation through a Radius artifact or GitHub gist'],
      ['bug','Report a bug to the Pi developers','[description]'],
      ['copy','Copy the last agent message to the clipboard'],
      ['changelog','Show Pi release notes'],
      ['hotkeys','Show all keyboard shortcuts'],
      ['fork','Fork the conversation from a previous user message'],
      ['clone','Duplicate the current conversation at its current position'],
      ['tree','Browse the conversation tree and switch branches'],
      ['trust','Save the project trust decision for future sessions'],
      ['login','Configure provider authentication','[provider]'],
      ['logout','Remove provider authentication'],
      ['reload','Reload extensions, skills, prompts, themes, keybindings, and context files'],
      ['debug','Inspect Pi diagnostic information'],
      ['resume','Resume another conversation'],
      ['quit','Quit Pi'],
    ];
    const builtins=[...native.map(row=>({...commandDocumentation(row),native:true})),...terminal.map(row=>({...commandDocumentation(row),native:false}))];
    const names=new Set(builtins.map(c=>c.name));
    for(const command of this.pi.getCommands?.()??[]) {
      if(!command||!COMMAND_NAME.test(command.name??'')||command.name===DISPATCH_COMMAND||names.has(command.name)) continue;
      names.add(command.name);builtins.push({name:command.name,description:String(command.description??'').slice(0,600),source:['extension','prompt','skill'].includes(command.source)?command.source:'extension',native:true,...(command.name==='mcp'?{usage:'/mcp reconnect [server]',argument_hint:'reconnect [server]'}:{})});
    }
    return builtins;
  }
  // Pi keeps the model settings it started with. Read them again when a picker
  // asks, as Pi's own model picker does; a slow refresh finishes later. DevX
  // gives the whole request two seconds.
  async refreshModels() {
    const registry=this.ctx.modelRegistry;
    if(this.readOnly||typeof registry?.refresh!=='function')return;
    let timer;
    try{await Promise.race([registry.refresh({allowNetwork:false}),new Promise(resolve=>{timer=setTimeout(resolve,1000);})]);}
    catch{/* The models Pi already has still work. */}
    finally{clearTimeout(timer);}
  }
  // The session holds on to the model object it was given, so after a refresh
  // the registry's copy is the one with the current settings.
  freshModel(model) {return model&&this.ctx.modelRegistry?.find?.(model.provider,model.id)||model;}
  thinkingLevels(model) {
    if(model&&this.supportedThinkingLevels)return this.supportedThinkingLevels(model);
    return model?.reasoning?THINKING_LEVELS:['off'];
  }
  capabilities() {
    const commands=this.commands(), models=(this.ctx.modelRegistry?.getAvailable?.()??[]).map(model=>({provider:String(model.provider),id:String(model.id),name:String(model.name??model.id).slice(0,256),supports_images:!!model.input?.includes('image'),...(this.supportedThinkingLevels?{thinking_levels:this.thinkingLevels(model)}:{})}));
    const result={instance:this.instance,session_id:this.sessionId,...(this.agentVersion?{agent_version:this.agentVersion}:{}),commands:[],models:[],thinking_levels:this.thinkingLevels(this.freshModel(this.ctx.model))};
    let bytes=Buffer.byteLength(JSON.stringify(result))+128;
    for(const key of ['commands','models']) {
      const items=key==='commands'?commands:models;
      for(const item of items.slice(0,1000)) {
        const added=Buffer.byteLength(JSON.stringify(item))+1;
        if(bytes+added>1024*1024){result[`${key}_truncated`]=true;break;}
        bytes+=added;result[key].push(item);
      }
      if(result[key].length<items.length) result[`${key}_truncated`]=true;
    }
    return result;
  }
  historyPage({before,limit=50}={}) {
    if(!Number.isInteger(limit)||limit<1||limit>100) throw new Error('History limit must be 1–100');
    const cursor=before??this.snapshot().history_cursor;
    const end=cursor===undefined?this.history.length:this.history.findIndex(m=>m.id===cursor);
    if(end<0) throw new Error('History cursor is no longer on the active branch');
    const start=Math.max(0,end-limit);
    const result={instance:this.instance,session_id:this.sessionId,revision:this.revision,history_generation:this.historyGeneration,messages:this.history.slice(start,end).map(boundMessage),has_more:start>0};
    // A small reserve accounts for the final pagination cursor's JSON spelling.
    fitMessages(result,3*1024*1024-512);
    if(result.messages.length) result.before=result.messages[0].id;
    result.has_more=start>0||result.messages.length<end-start;
    return result;
  }
  toolOutputs(ids) {
    const wanted=new Set(ids);
    const outputs={};
    for(const m of [...this.history,...this.live]){
      if(m.role!=='tool'||!wanted.has(m.id))continue;
      const bounded=boundMessage(m);
      outputs[m.id]={text:bounded.text,...(bounded.truncated?{truncated:true}:{}),...(bounded.streaming?{streaming:true}:{})};
    }
    return {instance:this.instance,session_id:this.sessionId,history_generation:this.historyGeneration,outputs};
  }
  installQuestions(ctx) {
    const ui=ctx.ui;
    // Pi's built-in MCP extension reports results through notify(), not chat
    // messages. Mirror only notifications causally owned by a Chat command;
    // Terminal and background notifications keep their existing behavior.
    if(typeof ui?.notify==='function'&&!this.questionWrappers.some(w=>w.ui===ui&&w.kind==='notify')) {
      const original=ui.notify;
      const wrapper=(message,type)=>{
        const id=this.origin.getStore(),entry=id&&this.receipts[id];
        if(!this.disposed&&entry&&this.ctx.sessionManager.getSessionId()===this.sessionId&&(this.commandRequests.get(id)??0)>Date.now()&&typeof message==='string') {
          const text=noticeString(message,8192);
          if(text){
            // Warnings may precede the final reconnect result. Stop attribution
            // after the first informational/error result or the deadline.
            if(type!=='warning')this.commandRequests.delete(id);
            if(type==='error'&&entry.receipt.state==='unknown')this.complete(id,'rejected',text);
            const content=`${type==='error'?'Error':type==='warning'?'Notice':'Command result'}: ${text}`;
            try{
              if(typeof this.pi.appendEntry!=='function')throw new Error('Custom entries unavailable');
              this.pi.appendEntry('devx-command-result',{text:content,request_id:id});
            }catch{if(entry.receipt.state==='unknown')this.complete(id,'unknown','Command output could not be shown in Chat. Check Terminal before retrying.');}
            this.revision++;
          }
        }
        return original.call(ui,message,type);
      };
      ui.notify=wrapper;this.questionWrappers.push({ui,kind:'notify',original,wrapper});
    }
    for(const kind of ['confirm','select','input']) {
      if(typeof ui?.[kind]!=='function'||this.questionWrappers.some(w=>w.ui===ui&&w.kind===kind)) continue;
      const original=ui[kind];
      const wrapper=(...args)=>{
        // Preserve the TUI's own arbitration for nested/concurrent dialogs.
        if(this.question) return original.apply(ui,args);
        const controller=new AbortController(),options=args[2]??{};
        const prompt={id:randomUUID(),kind,title:String(args[0]??'').slice(0,1024)};
        if(kind==='confirm') prompt.message=String(args[1]??'').slice(0,8192);
        if(kind==='select') {
          if(!Array.isArray(args[1])||args[1].length>100||args[1].some(x=>typeof x!=='string'||Buffer.byteLength(x)>2048)) return original.apply(ui,args);
          prompt.options=[...args[1]];
        }
        if(kind==='input') prompt.placeholder=String(args[1]??'').slice(0,1024);
        return new Promise((resolve,reject)=>{
          const cancelValue=kind==='confirm'?false:undefined;
          const question={prompt,settled:false};
          const finish=(value,error)=>{
            if(question.settled)return;
            question.settled=true;options.signal?.removeEventListener('abort',cancel);
            if(this.question===question){this.question=null;this.waiting=null;this.revision++;}
            // Resolve the user's actual answer before aborting the other view.
            if(error)reject(error);else resolve(value);
            controller.abort();
          };
          const cancel=()=>finish(cancelValue);
          question.answer=value=>finish(value===null?cancelValue:value);
          this.question=question;this.waiting=prompt;this.revision++;
          if(options.signal?.aborted){cancel();return;}
          options.signal?.addEventListener('abort',cancel,{once:true});
          Promise.resolve().then(()=>original.call(ui,args[0],args[1],{...options,signal:controller.signal})).then(value=>finish(value),error=>finish(undefined,error));
        });
      };
      ui[kind]=wrapper;this.questionWrappers.push({ui,kind,original,wrapper});
    }
  }
  dispose() {
    this.subagentObserver?.dispose();
    this.disposed=true;this.closeWaiters();this.commandRequests.clear();if(this.queueTimer)clearInterval(this.queueTimer);this.queueTimer=null;if(!this.readOnly){try{this.ctx.ui?.setStatus?.('devx-chat-queue',undefined)}catch{}}
    this.question?.answer(null);
    for(const {ui,kind,original,wrapper} of this.questionWrappers) if(ui[kind]===wrapper)ui[kind]=original;
    this.questionWrappers=[];
  }
  complete(id,state,error,result) {
    const entry=this.receipts[id];if(!entry)return;
    if(result?.text){const text=boundedText(String(result.text),65500);if(text!==null)result={text:text+'\n[Result shortened]'};}
    entry.receipt={request_id:id,state,...(error?{error}:{}),...(result?{result}: {})};
    try{this.persist()}catch{/* A live result is still valid; disk remains conservative. */}
    this.revision++;
  }
  acceptSubmitted(id) {
    // An unknown receipt with an error already says to check Terminal; keep it.
    const receipt=this.receipt(id);
    if(receipt?.state==='unknown'&&!receipt.error)this.complete(id,'accepted');
  }
  async dispatch(id,commandCtx) {
    const job=this.jobs.get(id);
    if(!job||job.dispatched) return;
    job.dispatched=true;
    try {
      await this.execute(job.command,commandCtx);
      // What execute() left open, such as a model picked in settings, has now
      // really finished.
      this.acceptSubmitted(id);
    } catch(error) {this.commandFailed(id,error);}
    finally {this.jobs.delete(id);if(this.controlPending===id)this.controlPending=null;this.revision++;}
  }
  commandFailed(id,error) {
    const text=String(error?.message??error).slice(0,1000);
    if(this.receipt(id)?.state!=='accepted'){this.complete(id,'rejected',text);return;}
    // The browser already heard that the command was sent and stopped asking.
    // Show the failure in the conversation instead of rewriting the receipt.
    try{this.pi.appendEntry('devx-command-result',{text:`Error: ${text}`,request_id:id});}catch{/* Nothing else reaches the browser now. */}
  }
  // The POST reply is read as soon as this first awaits. Call acceptSubmitted()
  // before waiting on a question or slow work, or Chat reports a lost message.
  // Likewise return commandFailed() for bad input: a throw settles too late.
  async execute(c,ctx) {
    let command=c.action==='command'?parseCommand(c.text):null;
    if(command?.name==='help') {this.complete(c.request_id,'accepted',undefined,{text:this.commands().map(x=>`/${x.name}${x.native?'':' (Terminal)'} — ${x.description}`).join('\n')});return;}
    if(command?.name==='session') {this.complete(c.request_id,'accepted',undefined,{text:`Pi session: ${this.sessionId}${this.pi.getSessionName?.()?`\nName: ${this.pi.getSessionName()}`:''}`});return;}
    if(command?.name==='name') {
      if(!command.args)this.acceptSubmitted(c.request_id);
      const name=command.args||await ctx.ui.input('Session name','Name');
      if(name!==undefined){if(Buffer.byteLength(name)>256)return this.commandFailed(c.request_id,'Session name is too long');this.pi.setSessionName(name);}
      this.acceptSubmitted(c.request_id);
      return;
    }
    if(command?.name==='compact') {
      const done=new Promise((resolve,reject)=>ctx.compact({...(command.args?{customInstructions:command.args}:{}),onComplete:resolve,onError:reject}));
      this.acceptSubmitted(c.request_id);
      await done;
      return;
    }
    if(command?.name==='new') {if(typeof ctx.newSession!=='function')throw new Error('Native command context is unavailable');await ctx.newSession();return;}
    if(c.action==='set_model'||command?.name==='model') {
      const available=ctx.modelRegistry?.getAvailable?.()??[];
      let model;
      if(c.action==='set_model')model=available.find(x=>x.provider===c.provider&&x.id===c.model_id);
      else if(command.args) {const matches=available.filter(x=>`${x.provider}/${x.id}`===command.args||x.id===command.args);if(matches.length===1)model=matches[0];}
      else {this.acceptSubmitted(c.request_id);const labels=available.slice(0,100).map(x=>`${x.provider}/${x.id}`);const selected=await ctx.ui.select('Choose Pi model',labels);if(selected===undefined)return;model=available.find(x=>`${x.provider}/${x.id}`===selected);}
      if(!model)return this.commandFailed(c.request_id,'Choose an available, unambiguous Pi model');
      // Settings waits for the real outcome before it changes anything else.
      if(command)this.acceptSubmitted(c.request_id);
      if(!await this.pi.setModel(model))throw new Error('Model authentication is unavailable');
      return;
    }
    if(c.action==='set_thinking'||command?.name==='thinking') {
      const current=ctx.model??this.ctx.model,fresh=this.freshModel(current),levels=this.thinkingLevels(fresh);
      if(command&&!command.args)this.acceptSubmitted(c.request_id);
      const level=c.action==='set_thinking'?c.level:command.args||await ctx.ui.select('Thinking level',levels);
      if(level===undefined)return;
      if(!THINKING_LEVELS.includes(level))return this.commandFailed(c.request_id,'Invalid thinking level');
      // Pi would quietly use another level instead.
      if(this.supportedThinkingLevels&&!levels.includes(level))return this.commandFailed(c.request_id,`This model supports these effort levels: ${levels.join(', ')}`);
      if(command)this.acceptSubmitted(c.request_id);
      // Pi limits the level to what the session's own copy of the model has.
      if(fresh!==current&&this.thinkingLevels(current).join()!==levels.join()&&!await this.pi.setModel(fresh))throw new Error('Model authentication is unavailable');
      this.pi.setThinkingLevel(level);return;
    }
    if(command) {
      if(command.name==='mcp'&&!/^reconnect(?:\s+[^\s]+)?$/.test(command.args))throw new Error('This MCP action requires Terminal. Use /mcp reconnect [server] in Chat.');
      const known=this.commands().find(x=>x.name===command.name);
      if(!known?.native)throw new Error('This command requires Terminal');
      // Expansion dispatches registered commands/skills/templates in Pi's own
      // input pipeline. Unrecognized builtins never reach this point.
      this.origin.run(c.request_id,()=>this.pi.sendUserMessage(c.text,{expandPromptTemplates:true}));
      // The public API is fire-and-forget. Acceptance confirms submission,
      // never successful completion; later notifications retain their outcome.
      // Accept before returning so the original POST already says so. There is
      // no result text: the command's own output and questions appear in Chat.
      this.acceptSubmitted(c.request_id);
      return;
    }
    throw new Error('Unsupported native Pi operation');
  }
  persist() { atomic(this.receiptPath,this.receipts); }
  receipt(id) {const item=this.followups.find(item=>item.id===id);return item?{request_id:id,state:'accepted'}:this.receipts[id]?.receipt; }
  command(c) {
    const reject=error=>({request_id:c?.request_id??'',state:'rejected',error});
    if(this.readOnly)return reject('This managed Pi chat is read only. Use its normal agent controls to take control.');
    if(!c||c.instance!==this.instance||c.session_id!==this.sessionId)return reject('Pi connection changed. Reconnect before sending.');
    if(!/^[a-zA-Z0-9_-]{8,80}$/.test(c.request_id??''))return reject('Invalid request id');
    let fingerprint;
    try{fingerprint=commandFingerprint(c)}catch{return reject('Invalid command attachments');}
    const owned=this.followups.find(item=>item.id===c.request_id);
    if(owned)return c.action==='send'&&fingerprint===(owned.fingerprint??commandFingerprint(owned.command))?{request_id:c.request_id,state:'accepted'}:reject('Request id already belongs to a queued message');
    const previous=this.receipts[c.request_id];
    if(previous)return previous.fingerprint===fingerprint?this.receipt(c.request_id):reject('Request id was already used for a different command');
    if(Object.keys(this.receipts).length>=2000)return reject('Command journal is full. Resume Pi to start a fresh connection.');
    // DevX sends this by itself, for the conversation as it last saw it.
    if(c.after_message!==undefined){this.snapshot();if([...this.history,...this.live].findLast(m=>!m.notice)?.id!==c.after_message||(c.action==='send'&&this.followups.length))return reject('The conversation has moved on. Nothing was sent.');}
    let content;
    const idle=()=>!this.waiting&&!this.pending&&!this.runId&&!this.controlPending&&this.ctx.isIdle()&&!this.ctx.hasPendingMessages()&&!(this.ctx.hasUI&&this.ctx.ui.getEditorText()?.trim());
    try {
      if(c.action==='send') {
        if(c.delivery!==undefined&&!['steer','followUp'].includes(c.delivery))return reject('Invalid delivery mode');
        content=sendContent(c,this.ctx.model);
        if(c.text.trimStart().startsWith('/'))return reject('Use the command action for slash commands');
        if(c.delivery){if(this.controlPending&&!this.waiting)return reject('Pi is still running the last command. Send this when it finishes.');if(this.waiting||this.controlPending||this.pending||(this.ctx.hasUI&&this.ctx.ui.getEditorText()?.trim()))return reject('Pi is waiting for input or admission');}
        else if(!idle())return reject('Pi is busy or has unsent terminal input. Use Terminal or wait until idle.');
      } else if(['queue_update','queue_remove','queue_resume'].includes(c.action)) {
        if(c.action==='queue_resume'){if(c.after_message!==undefined&&(!idle()||!this.quotaPaused||this.queueError))return reject('The queue is not waiting for a quota, or Pi is busy or has unsent terminal input. Nothing was sent.');if(!this.queuePaused||this.followups.some(item=>item.status!=='queued'))return reject('Resolve uncertain messages before resuming the queue');}
        else {const item=this.followups.find(item=>item.id===c.queue_id);if(!item||!Number.isSafeInteger(c.expected_version)||item.version!==c.expected_version)return reject('The queued message changed or has already left the queue. Refresh before editing.');
          if(item.status!=='queued'&&!(c.action==='queue_remove'&&item.status==='unknown'&&c.acknowledge_unknown===true))return reject('That message may already have been sent. Check Terminal before dismissing.');
          if(c.action==='queue_update'){if(typeof c.text!=='string'||Buffer.byteLength(c.text)>65536||c.text.trimStart().startsWith('/'))return reject('Queued follow-ups must be messages, not slash commands');sendContent({...item.command,text:c.text},this.ctx.model);}}
      } else if(c.action==='stop') {
        if(!c.run_id||c.run_id!==this.runId)return reject('That run has already ended.');
      } else if(c.action==='answer') {
        const q=this.question;
        if(!q||q.prompt.id!==c.prompt_id||q.settled)return reject('That question has already ended');
        if(q.prompt.kind==='confirm'&&typeof c.value!=='boolean')return reject('Choose yes or no');
        if(q.prompt.kind==='select'&&c.value!==null&&!q.prompt.options.includes(c.value))return reject('Choose a listed option');
        if(q.prompt.kind==='input'&&c.value!==null&&(typeof c.value!=='string'||Buffer.byteLength(c.value)>65536))return reject('Input must be at most 64 KiB');
      } else if(['command','set_model','set_thinking'].includes(c.action)) {
        if(!idle())return reject('Wait until Pi is idle and its editor is empty');
        if(c.action==='command'){const parsed=parseCommand(c.text);if(parsed?.name==='mcp'&&!/^reconnect(?:\s+[^\s]+)?$/.test(parsed.args))return reject('Use /mcp reconnect [server] in Chat. The MCP manager, authentication and other actions require Terminal.');if(this.followups.length&&['new','compact'].includes(parsed?.name))return reject('Send or remove the queued follow-ups before starting a new conversation or compacting.');if(!parsed||!this.commands().some(x=>x.name===parsed.name&&x.native))return reject('This slash command requires Terminal or is unknown');}
        if(c.action==='set_model'&&!(this.ctx.modelRegistry?.getAvailable?.()??[]).some(x=>x.provider===c.provider&&x.id===c.model_id))return reject('Choose an available Pi model');
        if(c.action==='set_thinking'&&!THINKING_LEVELS.includes(c.level))return reject('Invalid thinking level');
      } else return reject('Unsupported command');
    }catch(error){return reject(String(error?.message??error));}
    const receipt={request_id:c.request_id,state:'unknown'};this.receipts[c.request_id]={fingerprint,receipt};
    try{this.persist()}catch{delete this.receipts[c.request_id];return reject('Could not record command; nothing was sent.');}
    try {
      if(c.action==='send'){
        if(c.delivery==='followUp'&&(!this.ctx.isIdle()||this.runId||this.ctx.hasPendingMessages())){
          const item={id:c.request_id,fingerprint,version:1,text:c.text,status:'queued',command:{...c},created_at:new Date().toISOString()};
          try{this.persistQueue([...this.followups,item])}catch(error){this.complete(c.request_id,'rejected',String(error.message));return this.receipt(c.request_id);}
          this.settledReady=false;this.followups.push(item);this.watchQueue();this.complete(c.request_id,'accepted');return this.receipt(c.request_id);
        }
        if(c.delivery&&(!this.ctx.isIdle()||this.runId)){if(this.queue.length>=50)return this.complete(c.request_id,'rejected','At most 50 queued web messages are allowed'),this.receipt(c.request_id);this.queue.push({request_id:c.request_id,delivery:c.delivery,text:c.text.slice(0,500),status:'queued'});}
        else {this.pending={...c,sent_at:Date.now()};this.settledReady=false;}
        this.origin.run(c.request_id,()=>this.pi.sendUserMessage(content,c.delivery?{deliverAs:c.delivery}:undefined));
      } else if(['queue_update','queue_remove','queue_resume'].includes(c.action)){
        const before=this.followups,paused=this.queuePaused,quotaPaused=this.quotaPaused;let next=before;
        if(c.action==='queue_resume')this.queuePaused=this.quotaPaused=false;
        else if(c.action==='queue_remove'){next=before.filter(item=>item.id!==c.queue_id);if(!next.length)this.queuePaused=this.quotaPaused=false;}
        else next=before.map(item=>item.id===c.queue_id?{...item,text:c.text,command:{...item.command,text:c.text},version:item.version+1}:item);
        try{this.persistQueue(next)}catch(error){this.queuePaused=paused;this.quotaPaused=quotaPaused;this.complete(c.request_id,'rejected',String(error.message));return this.receipt(c.request_id);}
        this.followups=next;this.queueError=null;this.complete(c.request_id,'accepted');this.watchQueue();if(c.action==='queue_resume')this.drainQueue();
      } else if(c.action==='stop'){this.quotaPaused=false;if(this.followups.length){this.queuePaused=true;try{this.persistQueue()}catch{this.queueError='Queue pause could not be saved. It remains paused in this connection.';}}this.ctx.abort();receipt.state='accepted';this.persist();}
      else if(c.action==='answer'){this.question.answer(c.value);receipt.state='accepted';this.persist();}
      else {
        if(c.action==='command'){
          const now=Date.now();
          for(const [id,expires] of this.commandRequests)if(expires<=now)this.commandRequests.delete(id);
          // Every tracked command owns a journal entry, so the 2,000-entry
          // admission limit bounds this map without evicting live requests.
          this.commandRequests.set(c.request_id,now+120000);
        }
        this.controlPending=c.request_id;this.jobs.set(c.request_id,{command:c,dispatched:false,sent_at:Date.now()});
        this.origin.run(c.request_id,()=>this.pi.sendUserMessage(`/${DISPATCH_COMMAND} ${c.request_id}`,{expandPromptTemplates:true}));
      }
    }catch{receipt.error='Pi command outcome is uncertain. Check Terminal before sending again.';try{this.persist()}catch{}}
    this.revision++;return this.receipt(c.request_id);
  }
}

export default async function(pi) {
  const dir=process.env.DEVX_PI_CHAT_DIR;
  const pane=process.env.TMUX_PANE;
  const managedAgent=process.env.DEVX_PI_AGENT_ID;
  const readOnly=!!managedAgent&&process.env.DEVX_PI_CHAT_READ_ONLY==='1';
  if(!dir||!/^%\d+$/.test(pane??'')||(managedAgent&&!readOnly)) return;
  const readManaged=ctx=>new Promise(resolve=>{
    let settled=false;
    const timer=setTimeout(()=>{if(!settled){settled=true;resolve(null);}},1000);
    const request={agent_id:managedAgent,launch_nonce:process.env.DEVX_PI_LAUNCH_NONCE,pane_id:pane,pi_session_id:ctx.sessionManager.getSessionId(),respond:state=>{
      if(settled)return;settled=true;clearTimeout(timer);
      resolve(state?.ok&&state.protocol===1&&state.read_only===true&&state.agent_id===managedAgent&&state.launch_nonce===request.launch_nonce&&state.pane_id===pane&&state.pi_session_id===request.pi_session_id?state:null);
    }};
    try{pi.events?.emit('devx:managed:read-state',request);}catch{clearTimeout(timer);settled=true;resolve(null);}
  });
  const [ai,agent]=await Promise.all([importFromPi('@earendil-works/pi-ai'),importFromPi('@earendil-works/pi-coding-agent')]);
  const supportedThinkingLevels=typeof ai?.getSupportedThinkingLevels==='function'?ai.getSupportedThinkingLevels:undefined;
  const agentVersion=agent?.VERSION;
  let server, chat, socket, registry, generation=0, runtimeStatus=pi.__devxRuntimeVersion?{state:'current',current_version:pi.__devxRuntimeVersion}:null;
  pi.registerCommand(DISPATCH_COMMAND,{description:'Internal DevX native command dispatcher',handler:async(id,ctx)=>{if(chat)await chat.dispatch(id.trim(),ctx);}});
  const cleanup=async()=>{
    generation++;
    chat?.dispose();
    if(server){server.closeAllConnections?.();await new Promise(resolve=>server.close(resolve));server=null}
    if(socket){try{unlinkSync(socket)}catch{}socket=null}
    if(registry){try{const old=JSON.parse(readFileSync(registry,'utf8'));if(old.instance===chat?.instance)unlinkSync(registry)}catch{}}
  };
  const start=async(ctx)=>{
    await cleanup();
    if(ctx.mode!=='tui') return;
    const managedState=readOnly?await readManaged(ctx):null;
    if(readOnly&&!managedState)return;
    mkdirSync(dir,{recursive:true,mode:0o700});
    const instance=randomUUID(),token=randomBytes(32).toString('hex');
    socket=`/tmp/devx-pi-chat-${randomBytes(16).toString('hex')}.sock`;
    registry=join(dir,`${pane.slice(1)}.json`);
    chat=new ChatSession(pi,ctx,{instance,receiptPath:join(dir,`${instance}.requests.json`),supportedThinkingLevels,agentVersion,readOnly,managedState,queueOwner:pane});
    if(runtimeStatus)chat.setUpdateStatus(runtimeStatus);
    const current=generation;
    server=createServer(async(req,res)=>{
      const auth=Buffer.from(req.headers.authorization??'');const expected=Buffer.from(`Bearer ${token}`);
      const reply=(status,data)=>{res.writeHead(status,{'Content-Type':'application/json','Cache-Control':'no-store'});res.end(JSON.stringify(data))};
      if(auth.length!==expected.length||!timingSafeEqual(auth,expected)) return reply(401,{error:'Unauthorized'});
      if(current!==generation) return reply(409,{error:'Connection changed'});
      const activeChat=chat;
      if(activeChat.readOnly){const state=await readManaged(activeChat.ctx);if(!state)return reply(409,{error:'Managed Pi identity changed'});activeChat.managedState=state;}
      if(current!==generation||chat!==activeChat)return reply(409,{error:'Connection changed'});
      const url=new URL(req.url,'http://localhost');
      if(req.method==='GET'&&url.pathname==='/snapshot'){try{return reply(200,activeChat.snapshot())}catch{return reply(409,{error:'Pi session changed'})}}
      if(req.method==='GET'&&url.pathname==='/wait'){
        const sinceRaw=url.searchParams.get('since'),timeoutRaw=url.searchParams.get('timeout');
        if(!/^\d+$/.test(sinceRaw??'')||(timeoutRaw!==null&&!/^\d+$/.test(timeoutRaw)))return reply(400,{error:'Invalid wait query'});
        const since=Number(sinceRaw);
        const timeoutMs=timeoutRaw===null?10000:Math.max(100,Math.min(15000,Number(timeoutRaw)));
        let snap;try{snap=activeChat.snapshot()}catch{return reply(409,{error:'Pi session changed'})}
        if(snap.revision!==since)return reply(200,snap);
        await activeChat.waitForChange(since,timeoutMs,req);
        if(current!==generation||chat!==activeChat)return reply(409,{error:'Connection changed'});
        if(req.destroyed||res.writableEnded)return;
        if(activeChat.readOnly){const state=await readManaged(activeChat.ctx);if(!state)return reply(409,{error:'Managed Pi identity changed'});activeChat.managedState=state;if(current!==generation||chat!==activeChat)return reply(409,{error:'Connection changed'});}
        try{snap=activeChat.snapshot()}catch{return reply(409,{error:'Pi session changed'})}
        if(snap.revision===since){res.writeHead(204,{'Cache-Control':'no-store'});res.end();return;}
        return reply(200,snap);
      }
      if(req.method==='GET'&&url.pathname==='/capabilities'){await activeChat.refreshModels();if(current!==generation||chat!==activeChat)return reply(409,{error:'Pi session changed'});try{return reply(200,activeChat.capabilities())}catch{return reply(409,{error:'Pi session changed'})}}
      if(req.method==='GET'&&url.pathname==='/image'){const keys=['instance','session_id','history_generation','message_id','index'];if(keys.some(key=>url.searchParams.getAll(key).length!==1)||[...url.searchParams.keys()].some(key=>!keys.includes(key))||!/^\d+$/.test(url.searchParams.get('history_generation'))||! /^[0-7]$/.test(url.searchParams.get('index')))return reply(400,{error:'Invalid image target'});try{return reply(200,activeChat.image({instance:url.searchParams.get('instance'),session_id:url.searchParams.get('session_id'),history_generation:Number(url.searchParams.get('history_generation')),message_id:url.searchParams.get('message_id'),index:Number(url.searchParams.get('index'))}));}catch(error){return reply(error.status??409,{error:error.message})}}
      if(req.method==='GET'&&url.pathname==='/history'){try{return reply(200,activeChat.historyPage({before:url.searchParams.get('before')??undefined,limit:url.searchParams.has('limit')?Number(url.searchParams.get('limit')):50}))}catch(error){return reply(409,{error:String(error.message)})}}
      if(req.method==='GET'&&url.pathname==='/tool-output'){
        const ids=url.searchParams.getAll('id');
        if(!ids.length||ids.length>25)return reply(400,{error:'Provide 1 to 25 id values'});
        try{return reply(200,activeChat.toolOutputs(ids))}catch(error){return reply(409,{error:String(error.message)})}
      }
      if(req.method==='GET'&&url.pathname==='/commands') {
        const receipt=activeChat.receipt(url.searchParams.get('request_id'));
        return reply(receipt?200:404,receipt??{error:'Request not recorded; do not automatically resend'});
      }
      if(req.method==='POST'&&url.pathname==='/commands') {
        try {
          const chunks=[];let size=0;
          for await(const chunk of req){size+=chunk.length;if(size>5*1024*1024)return reply(413,{error:'Command too large'});chunks.push(chunk)}
          if(current!==generation||chat!==activeChat)return reply(409,{error:'Pi session changed'});
          const receipt=activeChat.command(JSON.parse(Buffer.concat(chunks).toString('utf8')));
          return reply(200,receipt);
        }catch{return reply(400,{error:'Invalid command'})}
      }
      reply(404,{error:'Not found'});
    });
    server.requestTimeout=20000;server.headersTimeout=3000;
    await new Promise((resolve,reject)=>{server.once('error',reject);server.listen(socket,resolve)});
    chmodSync(socket,0o600);
    atomic(registry,{protocol:1,instance,session_id:chat.sessionId,pane_id:pane,pid:process.pid,socket,token,worktree:process.env.DEVX_PI_CHAT_WORKTREE,session_instance:process.env.DEVX_PI_CHAT_SESSION_INSTANCE??'',session_created_at:process.env.DEVX_PI_CHAT_SESSION_CREATED_AT??'',container_id:process.env.DEVX_PI_CHAT_CONTAINER_ID??'',...(readOnly?{read_only:true,managed_agent_id:managedAgent}:{})});
  };
  pi.on('session_start',(_event,ctx)=>start(ctx));
  for(const name of ['input','agent_start','agent_settled','message_start','message_update','message_end','turn_end','tool_execution_start','tool_execution_update','tool_execution_end','model_select','thinking_level_select','session_info_changed','session_tree','session_compact','ui_prompt_start','ui_prompt_end']) {
    pi.on(name,(e,ctx)=>{if(chat)chat.event(name,e,ctx)});
  }
  pi.on('session_shutdown',cleanup);
  return {start,shutdown:cleanup,updateState:()=>chat?.updateState()??{ready:false,reason:'Waiting for the Pi Chat session'},setUpdateStatus:status=>{runtimeStatus={...status};chat?.setUpdateStatus(status);}};
}
