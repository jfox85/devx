import {test} from 'node:test';
import assert from 'node:assert/strict';
import {validateContainerRequest,publicIdentity,readPrivateRegistry} from './container-proxy.mjs';
import {chmodSync,mkdtempSync,writeFileSync,rmSync,realpathSync,symlinkSync} from 'node:fs';
import {tmpdir} from 'node:os';
import {join} from 'node:path';
const base={pane_id:'%1',worktree:'/host/work',session_instance:'session-one',session_created_at:'2026-11-27T00:00:00Z',container_id:'a'.repeat(64)};
test('proxy allows only fixed operations/routes and identity',()=>{
 for(const [method,path] of [['GET','/snapshot'],['GET','/capabilities'],['GET','/history?limit=10&before=entry_one'],['GET','/commands?request_id=11111111-1111-4111-8111-111111111111'],['POST','/commands']])assert.doesNotThrow(()=>validateContainerRequest({...base,operation:'request',instance:'launch',session_id:'pi-one',method,path,body:method==='POST'?'{}':undefined}));
 for(const change of [{path:'http://evil/snapshot'},{path:'/../../secret'},{path:'/snapshot?token=secret'},{method:'DELETE',path:'/snapshot'},{path:'/history?limit=1000'},{pane_id:'../../secret'}])assert.throws(()=>validateContainerRequest({...base,operation:'request',instance:'launch',session_id:'pi-one',method:'GET',path:'/snapshot',...change}));
});
test('identity never exposes socket credentials',()=>{const value=publicIdentity({...base,instance:'launch',session_id:'pi-one',protocol:1,pid:123,socket:'/tmp/private.sock',token:'secret'});assert.ok(!JSON.stringify(value).includes('secret'));assert.ok(!JSON.stringify(value).includes('sock'));assert.equal(value.pane_id,'%1')});
test('registry components must be private regular files, never symlinks',{skip:process.platform==='win32'?'Linux-container registry fixture requires POSIX ownership, permissions and symlinks':false},t=>{
 const dir=realpathSync(mkdtempSync(join(tmpdir(),'dx-container-proxy-')));t.after(()=>rmSync(dir,{recursive:true,force:true}));
 const registry={...base,instance:'launch',session_id:'pi-one',protocol:1,pid:process.pid,socket:'/tmp/devx-pi-chat-abc.sock',token:'x'.repeat(64)};
 writeFileSync(join(dir,'1.json'),JSON.stringify(registry),{mode:0o600});assert.equal(readPrivateRegistry(dir,'%1').instance,'launch');
 const nonPrivate=join(dir,'2.json');
 writeFileSync(nonPrivate,JSON.stringify(registry));
 // Set the fixture permissions explicitly because the process umask can remove read bits at creation.
 chmodSync(nonPrivate,0o644);
 assert.throws(()=>readPrivateRegistry(dir,'%2'));
 symlinkSync(join(dir,'1.json'),join(dir,'3.json'));assert.throws(()=>readPrivateRegistry(dir,'%3'));
 const alternate=join(dir,'linked');symlinkSync(dir,alternate);assert.throws(()=>readPrivateRegistry(alternate,'%1'));
});
test('image reads are limited to exact current identity and safe image metadata',()=>{
 const request={...base,operation:'request',instance:'launch',session_id:'pi-one',method:'GET',path:'/image?instance=launch&session_id=pi-one&history_generation=0&message_id=live%3A1&index=0'};assert.doesNotThrow(()=>validateContainerRequest(request));
 for(const path of [request.path+'&index=1',request.path+'&path=/etc/passwd',request.path.replace('index=0','index=8'),request.path.replace('instance=launch','instance=other'),request.path.replace('history_generation=0','history_generation=-1'),request.path.replace('message_id=live%3A1','message_id=../../secret')])assert.throws(()=>validateContainerRequest({...request,path}));
});
test('history permits encoded projected tool cursors without admitting query or path injection',()=>{
 const request={...base,operation:'request',instance:'launch',session_id:'pi-one',method:'GET'};
 for(const before of ['entry-a','tool:call_123','tool:call:provider-123','tool:call_123|fc_456.1'])assert.doesNotThrow(()=>validateContainerRequest({...request,path:'/history?limit=50&before='+encodeURIComponent(before)}));
 for(const before of ['../other','tool:../other','tool:call?limit=100','tool:call&limit=100','tool:call#fragment','tool:call%2Fother','tool:call\nother','x'.repeat(257)])assert.throws(()=>validateContainerRequest({...request,path:'/history?limit=50&before='+encodeURIComponent(before)}));
});
test('tool-output permits 1 to 25 repeated validated ids including pipe characters',()=>{
 const request={...base,operation:'request',instance:'launch',session_id:'pi-one',method:'GET'};
 assert.doesNotThrow(()=>validateContainerRequest({...request,path:'/tool-output?id=tool%3Acall_1&id='+encodeURIComponent('tool:call_123|fc_456.1')}));
 const maxIDs=Array.from({length:25},(_,i)=>'id=tool%3A'+i).join('&');
 assert.doesNotThrow(()=>validateContainerRequest({...request,path:'/tool-output?'+maxIDs}));
 assert.throws(()=>validateContainerRequest({...request,path:'/tool-output'}));
 assert.throws(()=>validateContainerRequest({...request,path:'/tool-output?'+maxIDs+'&id=tool%3A25'}));
 assert.throws(()=>validateContainerRequest({...request,path:'/tool-output?id='+encodeURIComponent('../secret')}));
 assert.throws(()=>validateContainerRequest({...request,path:'/tool-output?id=tool%3A1&extra=1'}));
});
