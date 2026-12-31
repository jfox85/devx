import {test} from 'node:test'
import assert from 'node:assert/strict'
import {afterSend,afterClose,managedQueue,nextWaiting} from './sessionNavigation.js'

const row = (name, worker) => ({
  name: worker ? '~'+worker+'~'+name : name, display_name:name, worker, online:true,
  href:'#session='+worker+'~'+name, attention_flag:true, attention_kind:'question', attention_at:'2026-01-01T00:00:00Z',
})

test('late send cannot navigate, answered flag waits for a new timestamp',()=>{
  const rows=[row('one'),row('two')]
  assert.equal(afterSend(rows,{},'two','one'),null)
  const {next,answered}=afterSend(rows,{},'one','one')
  assert.equal(next.name,'two')
  assert.equal(nextWaiting(rows,answered,'two'),null)
  assert.equal(afterClose(rows,answered).name,'two')
  rows[0].attention_at='2026-01-01T00:00:01Z'
  assert.equal(nextWaiting(rows,answered,'two').name,'one')
})

test('identical names stay independent on different workers and unavailable destinations are skipped',()=>{
  const queue=managedQueue([row('foo','Boat'),row('foo','Mac'),{...row('a','VM'),online:false},{...row('b','VM'),href:'https://example.com'}])
  assert.equal(queue.length,2)
  assert.equal(afterSend(queue,{},queue[0].name,queue[0].name).next.display_name,'foo · Mac')
})
