// Fixed Linux-container stdio bridge. Credentials are read and used only here;
// the host receives public identity and bounded Pi responses, never the token.
import {constants,openSync,closeSync,fstatSync,lstatSync,readSync} from 'node:fs';
import {request as httpRequest} from 'node:http';
import {fileURLToPath} from 'node:url';
const ID=/^[A-Za-z0-9_-]{1,128}$/;
// Same opaque projected-message cursor contract as the web/native transports.
const HISTORY_CURSOR=/^[A-Za-z0-9_:|.\-]{1,256}$/;
const UUID=/^[0-9a-fA-F]{8}-[0-9a-fA-F]{4}-[0-9a-fA-F]{4}-[0-9a-fA-F]{4}-[0-9a-fA-F]{12}$/;
const SOCKET=/^\/tmp\/devx-pi-chat-[A-Za-z0-9_-]+\.sock$/;
const ROOT='/tmp/devx-pi-chat-registry';
export function validateContainerRequest(r){
 if(!r||!/^%\d+$/.test(r.pane_id??'')||typeof r.worktree!=='string'||!r.worktree.startsWith('/')||typeof r.session_instance!=='string'||typeof r.session_created_at!=='string'||!/^[a-f0-9]{64}$/.test(r.container_id??''))throw Error('Invalid container identity');
 if(r.operation==='discover')return;
 if(r.operation!=='request'||!ID.test(r.instance??'')||!ID.test(r.session_id??''))throw Error('Invalid operation');
 if(!['GET','POST'].includes(r.method)||typeof r.path!=='string'||!r.path.startsWith('/'))throw Error('Invalid route');
 const u=new URL(r.path,'http://pi-chat');if(u.origin!=='http://pi-chat'||u.hash)throw Error('Invalid route');
 let keys=[];
 if(r.method==='POST'){
  if(u.pathname!=='/commands'||u.search||typeof r.body!=='string'||Buffer.byteLength(r.body)>5*1024*1024)throw Error('Invalid command');
  JSON.parse(r.body);
 }else if(u.pathname==='/snapshot'||u.pathname==='/capabilities')keys=[];
 else if(u.pathname==='/history'){keys=['before','limit'];const limit=u.searchParams.get('limit');if(limit!==null&&(!/^\d+$/.test(limit)||Number(limit)<1||Number(limit)>100))throw Error('Invalid history limit');const before=u.searchParams.get('before');if(before!==null&&!HISTORY_CURSOR.test(before))throw Error('Invalid history cursor')}
 else if(u.pathname==='/image'){
  keys=['instance','session_id','history_generation','message_id','index'];
  if(u.searchParams.get('instance')!==r.instance||u.searchParams.get('session_id')!==r.session_id||!/^[A-Za-z0-9:._-]{1,256}$/.test(u.searchParams.get('message_id')??'')||!/^\d+$/.test(u.searchParams.get('history_generation')??'')||!Number.isSafeInteger(Number(u.searchParams.get('history_generation')))||! /^[0-7]$/.test(u.searchParams.get('index')??''))throw Error('Invalid image target');
 }
 else if(u.pathname==='/commands'){keys=['request_id'];if(!UUID.test(u.searchParams.get('request_id')??''))throw Error('Invalid receipt')}
 else if(u.pathname==='/tool-output'){
  keys=['id'];
  const ids=u.searchParams.getAll('id');
  if(!ids.length||ids.length>25||ids.some(id=>!HISTORY_CURSOR.test(id)))throw Error('Invalid tool output target');
 }
 else throw Error('Invalid route');
 for(const key of u.searchParams.keys())if(!keys.includes(key)||(u.pathname!=='/tool-output'&&u.searchParams.getAll(key).length!==1))throw Error('Invalid query');
}
export function readPrivateRegistry(root,pane){
 if(!/^%\d+$/.test(pane))throw Error('Invalid pane');
 const descriptors=[];let file;
 try{
  // /proc/self/fd gives openat-style traversal in the actual Linux container.
  // The non-Linux fallback exists only for host fixture tests.
  let current=root;
  const parts=root.split('/').filter(Boolean);let parent='/';
  for(const part of parts){
   current=process.platform==='linux'&&descriptors.length?`/proc/self/fd/${descriptors.at(-1)}/${part}`:parent+part;
   const fd=openSync(current,constants.O_RDONLY|constants.O_DIRECTORY|constants.O_NOFOLLOW);descriptors.push(fd);parent=parent+part+'/';
  }
  const path=process.platform==='linux'?`/proc/self/fd/${descriptors.at(-1)}/${pane.slice(1)}.json`:`${root}/${pane.slice(1)}.json`;
  file=openSync(path,constants.O_RDONLY|constants.O_NOFOLLOW|constants.O_NONBLOCK);
  const st=fstatSync(file);if(!st.isFile()||st.uid!==process.getuid()||(st.mode&0o077)!==0||st.size>16384)throw Error('Invalid registry');
  const bytes=Buffer.alloc(16385);const count=readSync(file,bytes,0,bytes.length,0);if(count>16384)throw Error('Registry grew beyond its limit');return JSON.parse(bytes.subarray(0,count).toString('utf8'));
 }finally{if(file!==undefined)closeSync(file);for(const fd of descriptors.reverse())closeSync(fd)}
}
export function publicIdentity(r){const out={};for(const key of ['protocol','instance','session_id','pane_id','pid','worktree','session_instance','session_created_at','container_id'])out[key]=r[key];return out}
async function call(r,meta,method,path,body){
 return new Promise((resolve,reject)=>{
  const req=httpRequest({socketPath:meta.socket,method,path,headers:{Authorization:`Bearer ${meta.token}`,'Content-Type':'application/json'}},res=>{
   let size=0;const chunks=[];res.on('data',chunk=>{size+=chunk.length;if(size>4*1024*1024)req.destroy(Error('Response too large'));else chunks.push(chunk)});res.on('end',()=>{try{resolve({status:res.statusCode,body:JSON.parse(Buffer.concat(chunks).toString('utf8'))})}catch{reject(Error('Invalid response'))}});res.on('error',reject)
  });req.setTimeout(2000,()=>req.destroy(Error('Pi request timed out')));req.on('error',reject);if(body)req.write(body);req.end();
 });
}
export async function proxyContainerRequest(r,{registryRoot=ROOT}={}){
 validateContainerRequest(r);const meta=readPrivateRegistry(registryRoot,r.pane_id);
 for(const key of ['pane_id','worktree','session_instance','container_id'])if(meta[key]!==r[key])throw Error('Container binding changed');
 if(new Date(meta.session_created_at).getTime()!==new Date(r.session_created_at).getTime()||!meta.session_created_at)throw Error('Session changed');
 if(meta.protocol!==1||!ID.test(meta.instance??'')||!ID.test(meta.session_id??'')||!SOCKET.test(meta.socket??'')||typeof meta.token!=='string'||meta.token.length<24||!Number.isInteger(meta.pid)||meta.pid<1)throw Error('Invalid registry identity');
 const socket=lstatSync(meta.socket);if(!socket.isSocket()||socket.uid!==process.getuid()||(socket.mode&0o022)!==0)throw Error('Invalid socket');
 try{process.kill(meta.pid,0)}catch{throw Error('Pi exited')}
 if(r.operation==='request'&&(meta.instance!==r.instance||meta.session_id!==r.session_id))throw Error('Pi launch changed');
 const snapshot=await call(r,meta,'GET','/snapshot');if(snapshot.status!==200||snapshot.body.instance!==meta.instance||snapshot.body.session_id!==meta.session_id)throw Error('Pi launch changed');
 if(r.operation==='discover')return{status:200,identity:publicIdentity(meta),body:snapshot.body};
 if(r.method==='GET'&&r.path==='/snapshot')return snapshot;
 return call(r,meta,r.method,r.path,r.body);
}
if(process.argv[1]===fileURLToPath(import.meta.url)){
 try{
  if(process.platform!=='linux')throw Error('Container proxy requires Linux');
  const chunks=[];let size=0;for await(const chunk of process.stdin){size+=chunk.length;if(size>6*1024*1024)throw Error('Request too large');chunks.push(chunk)}
  const result=await proxyContainerRequest(JSON.parse(Buffer.concat(chunks).toString('utf8')));process.stdout.write(JSON.stringify(result));
 }catch{process.stdout.write(JSON.stringify({status:409,body:{error:'Container Pi connection unavailable or changed'}}));process.exitCode=1}
}
