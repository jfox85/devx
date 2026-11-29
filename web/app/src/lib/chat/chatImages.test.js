import {it,expect,vi} from 'vitest'
import {createMessageImageCache,imageKey} from './chatImages.js'
const owner={instance:'one',session_id:'session',history_generation:0}
const png='iVBORw0KGgoAAAANSUhEUgAAAAEAAAABCAYAAAAfFcSJAAAADUlEQVQIHWP4z8DwHwAFgAI/ScLbtAAAAABJRU5ErkJggg=='
function setup(fetchImage,options={}){let current={...owner},view={};const revoke=vi.fn();const cache=createMessageImageCache({getOwner:()=>current,fetchImage,onChange:value=>view=value,createURL:()=> 'blob:private-image',revokeURL:revoke,...options});return{cache,revoke,view:()=>view,setOwner:next=>current=next}}
const payload=(message_id='user',index=0)=>({...owner,message_id,index,mime_type:'image/png',data:png})
it('deduplicates authenticated image reads, creates local URLs, and revokes on reset',async()=>{
 const fetch=vi.fn(async()=>payload()),f=setup(fetch);await Promise.all([f.cache.load('user',0),f.cache.load('user',0)]);expect(fetch).toHaveBeenCalledTimes(1);expect(f.view()[imageKey('user',0)].url).toBe('blob:private-image');f.cache.reset();expect(f.revoke).toHaveBeenCalledWith('blob:private-image');expect(f.view()).toEqual({})
})
it('rejects stale owners and late image results after branch changes',async()=>{
 let release;const f=setup(()=>new Promise(resolve=>release=resolve));const job=f.cache.load('user',0);f.setOwner({...owner,history_generation:1});f.cache.reset();release(payload());await job;expect(f.view()).toEqual({});expect(f.revoke).not.toHaveBeenCalled()
})
it.each([{...payload(),session_id:'other'},{...payload(),message_id:'wrong'},{...payload(),mime_type:'image/svg+xml'},{...payload(),data:'https://private/secret'},{...payload(),data:'A'.repeat(3*1024*1024)}])('rejects wrong identity, unsupported media and oversized data',async body=>{
 const f=setup(async()=>body);await f.cache.load('user',0);expect(f.view()[imageKey('user',0)].status).toBe('error');expect(f.view()[imageKey('user',0)].url).toBeUndefined()
})
it('allows explicit retries and bounds cached bytes while protecting the open image',async()=>{
 let fail=true;const f=setup(async(o,id,index)=>{if(fail)throw Error('offline');return payload(id,index)},{maxBytes:80});await f.cache.load('first',0);expect(f.view()[imageKey('first',0)].status).toBe('error');fail=false;await f.cache.load('first',0,true);f.cache.pin(imageKey('first',0));await f.cache.load('second',0);expect(f.view()[imageKey('first',0)].status).toBe('ready');expect(f.view()[imageKey('second',0)]).toBeUndefined();f.cache.destroy();expect(f.revoke).toHaveBeenCalled()
})
it('never reuses a ready URL for a new owner even if the caller omits reset',async()=>{
 let current={...owner},calls=0;const f=setup(async(o,id,index)=>{calls++;return {...payload(id,index),...o}});await f.cache.load('same-id',0);f.setOwner({...owner,instance:'new'});await f.cache.load('same-id',0);expect(calls).toBe(2);expect(f.revoke).toHaveBeenCalledTimes(1);f.cache.destroy()
})
it('timeout cannot be replaced by a late response that ignored cancellation',async()=>{
 vi.useFakeTimers();try{let release;const f=setup(()=>new Promise(resolve=>release=resolve));const pending=f.cache.load('user',0);await vi.advanceTimersByTimeAsync(10000);await pending;expect(f.view()[imageKey('user',0)].status).toBe('error');release(payload());await Promise.resolve();expect(f.view()[imageKey('user',0)].status).toBe('error');f.cache.destroy()}finally{vi.useRealTimers()}
})
it('ignores late decode errors from an old image URL after owner replacement',async()=>{
 let count=0;const f=setup(async(o,id,index)=>({...payload(id,index),...o}),{createURL:()=> 'blob:image-'+(++count)});await f.cache.load('user',0);f.setOwner({...owner,instance:'replacement'});await f.cache.load('user',0);f.cache.fail(imageKey('user',0),'blob:image-1');expect(f.view()[imageKey('user',0)].url).toBe('blob:image-2');f.cache.destroy()
})
