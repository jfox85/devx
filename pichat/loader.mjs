// A stable bootstrap owns the real Pi registrations. Runtime modules only
// register private delegates, so replacing Chat never reloads Pi extensions.
import { readFileSync, lstatSync } from 'node:fs';
import { join, resolve } from 'node:path';
import { pathToFileURL } from 'node:url';
import { createHash } from 'node:crypto';

const VERSION=/^[a-f0-9]{64}$/;
function trusted(path,directory=false) {
  const info=lstatSync(path);
  if(info.isSymbolicLink()||!(directory?info.isDirectory():info.isFile())||(info.mode&0o022)||
    (typeof process.getuid==='function'&&info.uid!==process.getuid()))throw new Error('Runtime files must be regular, owner-controlled files in a private directory');
  return info;
}
function manifest(directory) {
  trusted(directory,true);trusted(join(directory,'versions'),true);
  const current=join(directory,'current.json');
  if(trusted(current).size>4096)throw new Error('Runtime manifest is too large');
  const data=JSON.parse(readFileSync(current,'utf8'));
  if(data.protocol!==1||!VERSION.test(data.version??'')||data.file!==data.version+'.mjs')throw new Error('Invalid runtime manifest');
  const file=join(directory,'versions',data.file);
  if(trusted(file).size>16*1024*1024)throw new Error('Runtime module is too large');
  const bytes=readFileSync(file);
  if(createHash('sha256').update(bytes).digest('hex')!==data.version)throw new Error('Runtime module hash does not match its manifest');
  return {...data,file};
}

export default async function loadBridge(pi,{directory,pollIntervalMs=2000}={}) {
  if(typeof directory!=='string'||!directory)throw new Error('A trusted runtime directory is required');
  directory=resolve(directory);
  let active,latestContext,timer,updating=false,polling=false,stopped=false,inFlight=0,buffer=[];
  let status={state:'current',current_version:''};
  const subscriptions=new Map(),commands=new Set(),failed=new Set();
  const automatic=!process.env.DEVX_PI_AGENT_ID&&!process.env.DEVX_PI_CHAT_CONTAINER_ID;
  function report(next) {status={current_version:active?.version??'',...next};active?.lifecycle.setUpdateStatus(status);}
  async function deliver(stage,name,event,ctx) {
    let result;
    for(const handler of [...(stage?.events.get(name)??[])]) {const value=await handler(event,ctx);if(value!==undefined)result=value;}
    return result;
  }
  function subscribe(name) {
    if(subscriptions.has(name))return;
    const unsubscribe=pi.on(name,async(event,ctx)=>{
      if(ctx)latestContext=ctx;
      if(name==='session_shutdown'){stopped=true;clearInterval(timer);}
      if(updating){buffer.push({name,event,ctx});return;}
      inFlight++;
      try{return await deliver(active,name,event,ctx);}finally{inFlight--;}
    });
    subscriptions.set(name,unsubscribe);
  }
  function activate(stage) {
    active=stage;
    for(const name of stage.events.keys())subscribe(name);
    for(const [name,options]of stage.commands)if(!commands.has(name)){
      commands.add(name);pi.registerCommand(name,{...options,handler:async(...args)=>{
        if(updating||stopped)return;
        if(args[1])latestContext=args[1];
        inFlight++;try{return await active?.commands.get(name)?.handler(...args);}finally{inFlight--;}
      }});
    }
  }
  async function prepare(candidate) {
    const module=await import(pathToFileURL(candidate.file).href);
    if(typeof module.default!=='function')throw new Error('Runtime has no bridge factory');
    const stage={version:candidate.version,file:candidate.file,factory:module.default,events:new Map(),commands:new Map()};
    const facade=new Proxy(pi,{get(target,key){
      if(key==='__devxRuntimeVersion')return stage.version;
      if(key==='on')return(name,handler)=>{const handlers=stage.events.get(name)??[];handlers.push(handler);stage.events.set(name,handlers);return()=>{const index=handlers.indexOf(handler);if(index>=0)handlers.splice(index,1);};};
      if(key==='registerCommand')return(name,options)=>stage.commands.set(name,options);
      const value=Reflect.get(target,key);
      if(typeof value!=='function')return value;
      return(...args)=>{if(!String(key).startsWith('get')&&(active!==stage||updating))throw new Error('A staged runtime cannot mutate Pi before activation');return value.apply(target,args);};
    }});
    stage.facade=facade;stage.lifecycle=await stage.factory(facade);
    if(!stage.lifecycle||['updateState','setUpdateStatus','shutdown','start'].some(key=>typeof stage.lifecycle[key]!=='function'))throw new Error('Runtime does not support safe bridge updates');
    return stage;
  }
  function gate() {
    if(!automatic)return {ready:false,reason:'Managed and container sessions require a manual bridge restart'};
    if(!latestContext||latestContext.mode!=='tui')return {ready:false,reason:'Waiting for an interactive Pi session'};
    if(inFlight)return {ready:false,reason:'Waiting for the current Pi event'};
    return active.lifecycle.updateState();
  }
  async function performPoll() {
    if(stopped||updating)return false;
    let candidate;
    try{candidate=manifest(directory);}catch(error){report({state:'error',reason:String(error.message)});return false;}
    if(candidate.version===active?.version){report({state:'current'});return false;}
    if(failed.has(candidate.version)){report({state:'error',available_version:candidate.version,reason:'This runtime failed to activate; waiting for a newer version'});return false;}
    if(!active){const initial=await prepare(candidate);activate(initial);report({state:'current'});return true;}
    const readiness=gate();
    if(!readiness.ready){report({state:'waiting',available_version:candidate.version,reason:readiness.reason});return false;}
    let next;
    try{next=await prepare(candidate);}catch(error){failed.add(candidate.version);report({state:'error',available_version:candidate.version,reason:String(error.message)});return false;}
    // Importing is asynchronous; a turn or editor change may have begun.
    const publication=manifest(directory);
    if(publication.version!==candidate.version){await next.lifecycle.shutdown();report({state:'waiting',available_version:publication.version,reason:'A newer runtime was published during preparation'});return false;}
    const finalReadiness=gate();
    if(!finalReadiness.ready){await next.lifecycle.shutdown();report({state:'waiting',available_version:candidate.version,reason:finalReadiness.reason});return false;}
    const previous=active,sessionId=latestContext.sessionManager?.getSessionId?.();
    updating=true;buffer=[];report({state:'updating',available_version:candidate.version});
    try {
      await previous.lifecycle.shutdown();
      if(stopped)throw new Error('Pi is shutting down');
      activate(next);await next.lifecycle.start(latestContext);
      if(latestContext.sessionManager?.getSessionId?.()!==sessionId)throw new Error('Pi conversation changed during the update');
      report({state:'current'});
    } catch(error) {
      failed.add(candidate.version);
      try{await next.lifecycle.shutdown();}catch{}
      if(!stopped){
        // Recreate the previous factory: its disposed sockets/dialog wrappers
        // cannot safely be reused, while its content-addressed code is pinned.
        const fallback=await prepare({version:previous.version,file:previous.file});
        activate(fallback);await fallback.lifecycle.start(latestContext);
        report({state:'error',available_version:candidate.version,reason:String(error.message)});
      }
    } finally {
      const queued=buffer;buffer=[];updating=false;
      for(const item of queued)await deliver(active,item.name,item.event,item.ctx);
    }
    return active?.version===candidate.version;
  }
  async function pollOnce() {
    if(polling||stopped)return false;
    polling=true;try{return await performPoll();}finally{polling=false;}
  }
  // Keep the exact pinned file for rollback, rather than reading current.json.
  const initial=manifest(directory),first=await prepare(initial);first.file=initial.file;activate(first);report({state:'current'});
  timer=setInterval(()=>pollOnce().catch(error=>report({state:'error',reason:String(error.message)})),pollIntervalMs);timer.unref?.();
  return {pollOnce,get status(){return status;},async shutdown(){stopped=true;clearInterval(timer);await active?.lifecycle.shutdown();active=null;for(const unsubscribe of subscriptions.values())if(typeof unsubscribe==='function')unsubscribe();subscriptions.clear();}};
}
