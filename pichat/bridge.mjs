// Optional extension loaded by `devx pi`. One TUI owns the conversation;
// this is an authenticated local view/controller, never a second Pi writer.
import { createServer } from 'node:http';
import { AsyncLocalStorage } from 'node:async_hooks';
import { randomUUID, randomBytes, timingSafeEqual, createHash } from 'node:crypto';
import { mkdirSync, writeFileSync, renameSync, readFileSync, chmodSync, unlinkSync } from 'node:fs';
import { join } from 'node:path';

const MAX_MESSAGE_TEXT = 64 * 1024;
const MAX_TOOL_TEXT = 8192;
const MAX_MESSAGES = 200;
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

export class ChatSession {
  constructor(pi, ctx, { instance, receiptPath }) {
    this.origin=new AsyncLocalStorage();
    this.pi=pi; this.ctx=ctx; this.instance=instance; this.sessionId=ctx.sessionManager.getSessionId();
    this.receiptPath=receiptPath; this.receipts={}; this.revision=1; this.live=[];
    this.waiting=null; this.runId=null; this.pending=null; this.activity=null; this.seq=0; this.history=[];
    this.syncHistory();
  }
  syncHistory() {
    this.history = this.ctx.sessionManager.getBranch().flatMap(entry => {
      const timestamp=timestampOf(undefined,entry.timestamp);
      if (entry.type === 'message') return [this.message(entry.message, entry.id, entry.timestamp)];
      if (entry.type === 'custom_message' && entry.display) return [this.message({role:'custom',content:entry.content},entry.id,entry.timestamp)];
      if (entry.type === 'compaction' || entry.type === 'branch_summary') return [{id:entry.id,role:'assistant',...(timestamp ? {timestamp} : {}),text:`[${entry.type === 'compaction' ? 'Context compacted' : 'Branch summary'}]\n${entry.summary ?? ''}`}];
      return [];
    }).filter(Boolean);
    this.live=[];
  }
  message(m, id, entryTimestamp) {
    if (!m || !['user','assistant','toolResult','custom'].includes(m.role) || (m.role==='custom' && m.display===false)) return null;
    const tool=m.role==='toolResult';
    const timestamp=timestampOf(m.timestamp,entryTimestamp);
    const text=textOf(m.content) || (m.errorMessage ? m.errorMessage : '');
    return {id:tool ? `tool:${m.toolCallId}` : id,role:tool?'tool':m.role==='custom'?'assistant':m.role,text,...(timestamp ? {timestamp} : {}),...(tool ? {name:m.toolName ?? 'Tool',error:!!m.isError} : {}),...(m.stopReason==='error'?{error:true}:{}),...(m.stopReason==='aborted'?{text:text+'\n[Stopped]'}:{})};
  }
  snapshot() {
    // sendUserMessage is fire-and-forget; an extension may handle input
    // without starting a run. Do not keep admission locked forever or retry it.
    if(this.pending && !this.runId && this.ctx.isIdle() && Date.now()-this.pending.sent_at>2000) {
      const id=this.pending.request_id;
      this.receipts[id].receipt.error='Pi did not confirm a turn. Check Terminal before sending again.';
      try {this.persist()} catch {}
      this.pending=null;this.revision++;
    }
    let truncated=this.history.length+this.live.length>MAX_MESSAGES;
    const messages=[...this.history,...this.live].slice(-MAX_MESSAGES).map(m=>{
      const text=boundedText(m.text,m.role==='tool'?MAX_TOOL_TEXT:MAX_MESSAGE_TEXT);
      if(text!==null){truncated=true;return {...m,text,truncated:true}}
      return {...m};
    });
    const snapshot = {instance:this.instance,session_id:this.sessionId,revision:this.revision,state:this.waiting?'waiting':this.runId||this.pending||!this.ctx.isIdle()?'running':'idle',run_id:this.runId,model:this.ctx.model ? `${this.ctx.model.provider}/${this.ctx.model.id}` : '',messages,...(this.waiting?{waiting:{...this.waiting}}:{}),...(truncated?{truncated:true}:{})};
    // Activity is metadata only. Thinking content never enters the transcript.
    if(snapshot.state==='running') snapshot.activity=this.live.some(m=>m.role==='tool'&&m.streaming)?'working':this.activity||'working';
    // Budget the wire representation once per retained message. Serializing the
    // shrinking whole transcript repeatedly makes large-history refreshes
    // quadratic, even though the browser only needs the newest fitting suffix.
    const limit=3*1024*1024;
    let bytes=Buffer.byteLength(JSON.stringify({...snapshot,messages:[],truncated:true}));
    let first=messages.length;
    for(let i=messages.length-1;i>=0;i--) {
      const added=Buffer.byteLength(JSON.stringify(messages[i]))+(first<messages.length?1:0);
      if(bytes+added>limit) break;
      bytes+=added;first=i;
    }
    if(first>0) {snapshot.messages=messages.slice(first);snapshot.truncated=true;}
    return snapshot;
  }
  event(name,e,ctx) {
    this.ctx=ctx;
    if(name==='agent_start') {this.syncHistory();this.runId=randomUUID();this.activity='working';}
    if(['session_tree','session_compact','turn_end','agent_settled'].includes(name)) this.syncHistory();
    if(name==='agent_settled') {this.runId=null;this.pending=null;this.activity=null;}
    if(name==='turn_end'||name==='message_end') this.activity='working';
    if(name==='message_update') {
      const type=e.assistantMessageEvent?.type;
      if(type==='thinking_start'||type==='thinking_delta') this.activity='thinking';
      else if(type==='text_start'||type==='text_delta') this.activity='writing';
      else if(type==='thinking_end'||type==='text_end'||type?.startsWith('toolcall_')) this.activity='working';
    }
    if(name==='ui_prompt_start') this.waiting={kind:e.kind,title:e.title ?? 'Pi needs input in Terminal'};
    if(name==='ui_prompt_end') this.waiting=null;
    if(name==='message_start') {
      // Correlate across async input handlers using request context, not
      // prompt equality (extensions may transform or handle user input).
      const requestId=this.origin.getStore();
      if(e.message.role==='user' && requestId && this.receipts[requestId]) {
        this.receipts[requestId].receipt={request_id:requestId,state:'accepted'};
        try {this.persist()} catch { /* Live confirmation is valid; disk remains conservatively unknown. */ }
        if(this.pending?.request_id===requestId) this.pending=null;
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
      if(m&&target) Object.assign(target,m,{id:target.id,...(target.timestamp ? {timestamp:target.timestamp} : {}),streaming:name==='message_update'});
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
  persist() { atomic(this.receiptPath,this.receipts); }
  receipt(id) { return this.receipts[id]?.receipt; }
  command(c) {
    const reject=error=>({request_id:c?.request_id ?? '',state:'rejected',error});
    if(!c||c.instance!==this.instance||c.session_id!==this.sessionId) return reject('Pi connection changed. Reconnect before sending.');
    if(!/^[a-zA-Z0-9_-]{8,80}$/.test(c.request_id??'')) return reject('Invalid request id');
    const fingerprint=createHash('sha256').update(JSON.stringify([c.action,c.text??'',c.run_id??''])).digest('hex');
    const previous=this.receipts[c.request_id];
    if(previous) return previous.fingerprint===fingerprint ? previous.receipt : reject('Request id was already used for a different command');
    if(Object.keys(this.receipts).length>=2000) return reject('Command journal is full. Resume Pi to start a fresh connection.');
    if(c.action==='send') {
      if(typeof c.text!=='string'||!c.text.trim()||Buffer.byteLength(c.text)>65536) return reject('Message must contain 1–65536 bytes');
      if(c.text.trimStart().startsWith('/')) return reject('Use Terminal for Pi slash commands.');
      if(this.waiting||this.pending||this.runId||!this.ctx.isIdle()||this.ctx.hasPendingMessages()||(this.ctx.hasUI&&this.ctx.ui.getEditorText()?.trim())) return reject('Pi is busy or has unsent terminal input. Use Terminal or wait until idle.');
    } else if(c.action==='stop') {
      if(!c.run_id||c.run_id!==this.runId) return reject('That run has already ended.');
    } else return reject('Unsupported command');
    const receipt={request_id:c.request_id,state:'unknown'};
    this.receipts[c.request_id]={fingerprint,receipt};
    // Record uncertainty before any side effect. A crash can never lead a
    // reconnecting browser to retry an unrecorded request automatically.
    try {this.persist()} catch {delete this.receipts[c.request_id];return reject('Could not record command; nothing was sent.')}
    try {
      if(c.action==='send') {this.pending={...c,sent_at:Date.now()};this.origin.run(c.request_id,()=>this.pi.sendUserMessage(c.text));}
      else {this.ctx.abort();receipt.state='accepted';this.persist()}
    } catch {
      // A thrown callback can have acted already: outcome remains unknown.
      receipt.error='Pi command outcome is uncertain. Check Terminal before sending again.';
      try{this.persist()}catch{}
    }
    this.revision++;
    return this.receipts[c.request_id].receipt;
  }
}

export default function(pi) {
  const dir=process.env.DEVX_PI_CHAT_DIR;
  const pane=process.env.TMUX_PANE;
  if(!dir||!/^%\d+$/.test(pane??'')||process.env.DEVX_PI_AGENT_ID) return;
  let server, chat, socket, registry, generation=0;
  const cleanup=async()=>{
    generation++;
    if(server){server.closeAllConnections?.();await new Promise(resolve=>server.close(resolve));server=null}
    if(socket){try{unlinkSync(socket)}catch{}socket=null}
    if(registry){try{const old=JSON.parse(readFileSync(registry,'utf8'));if(old.instance===chat?.instance)unlinkSync(registry)}catch{}}
  };
  pi.on('session_start',async(_e,ctx)=>{
    await cleanup();
    if(ctx.mode!=='tui') return;
    mkdirSync(dir,{recursive:true,mode:0o700});
    const instance=randomUUID(),token=randomBytes(32).toString('hex');
    socket=`/tmp/devx-pi-chat-${randomBytes(16).toString('hex')}.sock`;
    registry=join(dir,`${pane.slice(1)}.json`);
    chat=new ChatSession(pi,ctx,{instance,receiptPath:join(dir,`${instance}.requests.json`)});
    const current=generation;
    server=createServer(async(req,res)=>{
      const auth=Buffer.from(req.headers.authorization??'');const expected=Buffer.from(`Bearer ${token}`);
      const reply=(status,data)=>{res.writeHead(status,{'Content-Type':'application/json','Cache-Control':'no-store'});res.end(JSON.stringify(data))};
      if(auth.length!==expected.length||!timingSafeEqual(auth,expected)) return reply(401,{error:'Unauthorized'});
      if(current!==generation) return reply(409,{error:'Connection changed'});
      const url=new URL(req.url,'http://localhost');
      if(req.method==='GET'&&url.pathname==='/snapshot') return reply(200,chat.snapshot());
      if(req.method==='GET'&&url.pathname==='/commands') {
        const receipt=chat.receipt(url.searchParams.get('request_id'));
        return reply(receipt?200:404,receipt??{error:'Request not recorded; do not automatically resend'});
      }
      if(req.method==='POST'&&url.pathname==='/commands') {
        try {
          const chunks=[];let size=0;
          for await(const chunk of req){size+=chunk.length;if(size>400*1024)return reply(413,{error:'Command too large'});chunks.push(chunk)}
          const receipt=chat.command(JSON.parse(Buffer.concat(chunks).toString('utf8')));
          return reply(200,receipt);
        }catch{return reply(400,{error:'Invalid command'})}
      }
      reply(404,{error:'Not found'});
    });
    server.requestTimeout=3000;server.headersTimeout=3000;
    await new Promise((resolve,reject)=>{server.once('error',reject);server.listen(socket,resolve)});
    chmodSync(socket,0o600);
    atomic(registry,{protocol:1,instance,session_id:chat.sessionId,pane_id:pane,pid:process.pid,socket,token,worktree:process.env.DEVX_PI_CHAT_WORKTREE,session_instance:process.env.DEVX_PI_CHAT_SESSION_INSTANCE??'',session_created_at:process.env.DEVX_PI_CHAT_SESSION_CREATED_AT??''});
  });
  for(const name of ['agent_start','agent_settled','message_start','message_update','message_end','turn_end','tool_execution_start','tool_execution_update','tool_execution_end','model_select','session_tree','session_compact','ui_prompt_start','ui_prompt_end']) {
    pi.on(name,(e,ctx)=>{if(chat)chat.event(name,e,ctx)});
  }
  pi.on('session_shutdown',cleanup);
}
